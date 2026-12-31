package main

import (
	"compress/gzip"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// gzipHandler compresses text responses when the client supports it. The
// origin sits in Hangzhou behind a distant CDN edge; shipping the 439 KiB SPA
// bundle uncompressed dominates first load on a 3 Mbps link. Images and other
// already-compressed payloads are passed through untouched.
func gzipHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !compressiblePath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method == http.MethodHead || r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

func acceptsGzip(header string) bool {
	for entry := range strings.SplitSeq(header, ",") {
		coding, params, _ := strings.Cut(entry, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		if params == "" {
			return true
		}
		k, v, ok := strings.Cut(params, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
			weight, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return err == nil && weight > 0 && weight <= 1
		}
	}
	return false
}

func compressiblePath(p string) bool {
	if strings.HasPrefix(p, "/textures/") || strings.HasPrefix(p, "/preview/") ||
		strings.HasPrefix(p, "/avatar/") || strings.HasPrefix(p, "/texture-render/") ||
		strings.HasPrefix(p, "/healthz") {
		return false
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".woff", ".woff2", ".zip", ".gz":
		return false
	}
	return true
}

type gzipWriter struct {
	http.ResponseWriter
	zw     *gzip.Writer
	status int
	wrote  bool
	gzip   bool
}

func (w *gzipWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = code
	// Do not label empty/redirect responses as gzip: 304 has no body and a
	// 204 must not carry Content-Encoding.
	if code >= 200 && code < 300 && code != http.StatusNoContent && code != http.StatusPartialContent && w.Header().Get("Content-Encoding") == "" && !strings.HasPrefix(w.Header().Get("Content-Type"), "image/png") {
		w.gzip = true
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Del("Content-Length")
		if !strings.HasPrefix(w.Header().Get("ETag"), "W/") {
			w.Header().Del("ETag")
		}
		w.zw = gzip.NewWriter(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *gzipWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip && w.zw != nil {
		return w.zw.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *gzipWriter) Flush() {
	if w.zw != nil {
		_ = w.zw.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *gzipWriter) Close() error {
	if w.zw != nil {
		return w.zw.Close()
	}
	return nil
}
