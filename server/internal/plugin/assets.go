package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxAssetBytes = 8 << 20

// maxInjectBytes bounds rewriting an HTML document. Plugin pages are small; the
// ceiling exists so a giant file cannot be buffered because someone asked for a
// theme, and beyond it the file is served untouched (the bridge still themes it
// late, which is what happened before this existed).
const maxInjectBytes = 1 << 20

// ThemeHead returns the markup the host wants inside a plugin document's
// <head> — normally the active theme's <link>. nil, or an empty result, means
// "no theme": the plugin's own defaults are then the site's appearance and the
// file must not be touched.
type ThemeHead func(ctx context.Context) string

// pluginThemeMap maps the site's theme tokens onto the plugin contract's
// variables. It lands after the plugin's own `:root` block, which is the whole
// point: at equal specificity the later declaration wins, so the first paint is
// themed instead of waiting for the `ready` → `init` round trip. The fallbacks
// are the contract's defaults and are pinned against the host's own copy by
// TestPluginThemeMapMatchesTheHostBridge.
const pluginThemeMap = `<style id="skin-plugin-theme">:root{` +
	`--plugin-bg:var(--bg,#101825);` +
	`--plugin-panel:var(--panel,#16202e);` +
	`--plugin-border:var(--border,rgba(169,138,95,.24));` +
	`--plugin-text:var(--text,#e9edf1);` +
	`--plugin-muted:var(--muted,#a8b4c3);` +
	`--plugin-accent:var(--accent,#b0453a);` +
	`--plugin-link:var(--jade,#67b7a0);` +
	`--plugin-danger:var(--danger,#d9564c);` +
	`--plugin-ok:var(--ok,#6fbf7d);` +
	`}</style>` + "\n"

// Find the ASCII head delimiters in the original bytes. Inserting in the
// reserved tail avoids a second copy or a lowercased document per response.
func injectHead(doc []byte, frag string) []byte {
	at := -1
	for i := 0; i < len(doc); i++ {
		if doc[i] != '<' {
			continue
		}
		if i+7 <= len(doc) && bytes.EqualFold(doc[i:i+7], []byte("</head>")) {
			at = i
		} else if at < 0 && i+5 <= len(doc) && bytes.EqualFold(doc[i:i+5], []byte("<head")) {
			end := bytes.IndexByte(doc[i:], '>')
			if end < 0 {
				// No closing tag can follow either.
				return doc
			}
			at = i + end + 1
		}
	}
	if at < 0 {
		return doc
	}
	out := doc[:len(doc)+len(frag)]
	copy(out[at+len(frag):], doc[at:])
	copy(out[at:], frag)
	return out
}

// AssetHandler serves /plugin-assets/<name>/<path> for enabled plugins with a
// declared ui.assets root. It rejects traversal, symlinks, directories, and
// oversized files; only regular files inside the declared root are reachable.
// HTML documents additionally receive the active theme in <head> (see ThemeHead).
func (m *Manager) AssetHandler(theme ThemeHead) http.Handler {
	return m.assetHandler(theme, &sharedAssets)
}

func (m *Manager) assetHandler(theme ThemeHead, pool *assetPool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/plugin-assets/")
		name, rel, _ := strings.Cut(rest, "/")
		if name == "" || rel == "" {
			http.NotFound(w, r)
			return
		}
		inst, st := m.assetFile(r.Context(), name, rel, nil, nil, nil)
		if st == nil {
			http.NotFound(w, r)
			return
		}
		ctype := mime.TypeByExtension(filepath.Ext(rel))
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Plugin UI pages are HTML on the site origin. Inside the panel they sit in
		// a sandboxed iframe; reached directly they would run with the viewer's
		// cookies, so the same flags travel with the response.
		isHTML := strings.HasPrefix(ctype, "text/html")
		if isHTML {
			w.Header().Set("Sandbox", "allow-scripts allow-forms")
		}
		// Plugin assets are mutable (a plugin upgrade replaces the directory)
		// and are not content-hashed; always revalidate instead of a 1h stale
		// window. Iframe URLs also carry ?v=<plugin version>. Revalidating is
		// also what makes a theme switch take effect on the next load.
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		frag, themed := themeFragment(theme, r, st.Size(), isHTML)
		mod := st.ModTime()
		key := assetKey{inst, rel, mod.UnixNano(), st.Size(), sha256.Sum256([]byte(frag))}
		w.Header().Set("ETag", fmt.Sprintf(`W/"%x-%x-%x-%x"`, inst.loadedAt.UnixNano(), key.modified, key.size, key.theme))
		if themed {
			mod = time.Time{} // theme changes need ETag revalidation
		}
		if assetHeadersOnly(w, r, mod, st.Size(), themed) {
			return
		}
		snap := pool.acquire(r.Context(), key, frag, func(dst []byte) bool {
			_, current := m.assetFile(r.Context(), name, rel, inst, st, dst)
			return current != nil
		})
		if snap == nil {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Del("ETag")
			http.Error(w, "asset unavailable", http.StatusServiceUnavailable)
			return
		}
		defer pool.release(key, snap)
		http.ServeContent(w, r, filepath.Base(rel), mod, bytes.NewReader(snap.data))
	})
}

// Let net/http apply the full conditional precedence and ETag grammar before
// reserving memory. A metadata-only HEAD ignores ranges and never calls Read.
type assetProbe struct {
	http.ResponseWriter
	status int
}

func (p *assetProbe) WriteHeader(status int) { p.status = status }

func assetHeadersOnly(w http.ResponseWriter, r *http.Request, mod time.Time, size int64, themed bool) bool {
	if r.Method != http.MethodHead && r.Header.Get("If-None-Match") == "" && r.Header.Get("If-Modified-Since") == "" &&
		r.Header.Get("If-Match") == "" && r.Header.Get("If-Unmodified-Since") == "" {
		return false
	}
	head := r.Clone(r.Context())
	head.Method = http.MethodHead
	head.Header.Del("Range")
	p := &assetProbe{ResponseWriter: w}
	http.ServeContent(p, head, "", mod, io.NewSectionReader(nil, 0, size))
	// Whether a document has an injection point is unknown without a read.
	if themed || r.Method != http.MethodHead {
		w.Header().Del("Content-Length")
	}
	if p.status == http.StatusOK && r.Method != http.MethodHead {
		return false
	}
	w.WriteHeader(p.status)
	return true
}

// Admission and beginChange share the registry lock. A writer waits only
// for bounded disk reads of its own generation. All Windows handles close
// before it renames the directory, independent of client and theme latency.
func (m *Manager) assetFile(ctx context.Context, name, rel string, expected *instance, prior fs.FileInfo, dst []byte) (*instance, fs.FileInfo) {
	var inst *instance
	for {
		m.mu.Lock()
		if change := m.changing[name]; change != nil {
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, nil
			case <-change:
				continue
			}
		}
		inst = m.instances[name]
		if inst == nil || !inst.enabled || inst.info.UI == nil || inst.info.UI.Assets == "" || expected != nil && inst != expected {
			m.mu.Unlock()
			return nil, nil
		}
		if m.assetReaders == nil {
			m.assetReaders = make(map[string]*sync.WaitGroup)
		}
		readers := m.assetReaders[name]
		if readers == nil {
			readers = new(sync.WaitGroup)
			m.assetReaders[name] = readers
		}
		readers.Add(1)
		m.mu.Unlock()
		defer readers.Done()
		break
	}
	assets := strings.TrimSuffix(inst.info.UI.Assets, "/")
	if !fs.ValidPath(rel) || !fs.ValidPath(assets) || assets == "." ||
		strings.ContainsAny(rel, "\\:") || strings.ContainsAny(assets, "\\:") ||
		strings.ContainsFunc(rel, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, nil
	}
	dir, err := os.OpenRoot(inst.info.Dir)
	if err != nil {
		return nil, nil
	}
	defer dir.Close()
	base, err := dir.OpenRoot(filepath.FromSlash(assets))
	if err != nil {
		return nil, nil
	}
	defer base.Close()
	path := filepath.FromSlash(rel)
	lst, err := base.Lstat(path)
	if err != nil || !lst.Mode().IsRegular() || lst.Size() > maxAssetBytes {
		return nil, nil
	}
	if prior == nil {
		return inst, lst
	}
	f, err := base.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(lst, st) || !os.SameFile(prior, st) || !st.Mode().IsRegular() ||
		st.Size() != prior.Size() || !st.ModTime().Equal(prior.ModTime()) {
		return nil, nil
	}
	if _, err := io.ReadFull(f, dst); err != nil {
		return nil, nil
	}
	return inst, st
}

// themeFragment decides whether this response gets the head injection. Keeping
// the four conditions in one place is what makes "no rewrite" auditable: not a
// document, no injector wired, no theme active, or too big to buffer.
func themeFragment(theme ThemeHead, r *http.Request, size int64, isHTML bool) (string, bool) {
	if theme == nil || !isHTML || size > maxInjectBytes {
		return "", false
	}
	head := strings.TrimSpace(theme(r.Context()))
	if head == "" {
		return "", false
	}
	return head + pluginThemeMap, true
}
