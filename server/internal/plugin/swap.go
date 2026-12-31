package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

// The ZIP hash is the administrator's consent and SQL identity. TreeSHA
// binds it to the actual extracted bytes (including bundle.json), independent
// of compression, timestamps and a possible enclosing directory in the ZIP.
type bundleOrigin struct {
	Name, Version, Source, Trust, Signer, Checksum string
	TreeSHA                                        string
	Blocked                                        bool // preserve a damaged tree during repair, never execute it
}

func treeSHA(dir string) (string, error) {
	hash, _, err := inspectTree(dir, "")
	return hash, err
}

// Capture the entrypoint in the same pass that verifies the tree. Opening
// the path again after a SQL read could execute a different manual edit.
func inspectTree(dir, entrypoint string) (string, []byte, error) {
	h := sha256.New()
	var total int64
	var script []byte
	files := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		files++
		if !d.Type().IsRegular() || files > maxZipEntries {
			return ErrDigestMismatch
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		content := sha256.New()
		var dest io.Writer = content
		limit := int64(maxZipEntryBytes)
		var source bytes.Buffer
		if path == entrypoint {
			dest = io.MultiWriter(content, &source)
			limit = maxScriptBytes
		}
		n, err := io.Copy(dest, io.LimitReader(f, limit+1))
		if err != nil {
			return err
		}
		total += n
		if n > limit || total > maxZipTotalBytes {
			return ErrDigestMismatch
		}
		if path == entrypoint {
			script = source.Bytes()
			if script == nil {
				script = []byte{}
			}
		}
		fmt.Fprintf(h, "%s\x00%x\n", filepath.ToSlash(rel), content.Sum(nil))
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	if entrypoint != "" && script == nil {
		return "", nil, ErrDigestMismatch
	}
	return hex.EncodeToString(h.Sum(nil)), script, nil
}

func (o bundleOrigin) verify(name, version, dir string) error {
	if o.Blocked || o.Version != version {
		return ErrDigestMismatch
	}
	return o.checkTree(name, dir)
}

func (o bundleOrigin) checkTree(name, dir string) error {
	if o.Name != name || o.TreeSHA == "" {
		return ErrDigestMismatch
	}
	hash, err := treeSHA(dir)
	if err != nil {
		return err
	}
	if hash != o.TreeSHA {
		return ErrDigestMismatch
	}
	return nil
}

func (o bundleOrigin) matches(p PluginMetaRecord) bool {
	return p.Name == o.Name && p.Version == o.Version && p.Source == o.Source && p.Checksum == o.Checksum && p.Trust == o.Trust && p.Signer == o.Signer
}

func (m *Manager) swapPath(kind, name string) string {
	return filepath.Join(m.stateDir(), kind, name+".json")
}

func readRecord(path string, record any) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	// A broken journal must not block discovery on a pipe, or follow a
	// link to an unrelated file. Intent records contain only two origins.
	if !st.Mode().IsRegular() {
		return ErrDigestMismatch
	}
	if _, intent := record.(*swapIntent); intent && st.Size() > maxManifestBytes {
		return ErrDigestMismatch
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, record)
}

// Persist a complete record before renaming any plugin directory. The
// directory sync makes the rename durable on systems that support it.
func writeRecord(path string, record any) error {
	dir := filepath.Dir(path)
	if err := ensureDir(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = finishFile(f, json.NewEncoder(f).Encode(record)); err != nil {
		return err
	}
	return moveDurably(f.Name(), path)
}

func (m *Manager) managedOrigin(name string, meta PluginMetaRecord) (bundleOrigin, error) {
	var o bundleOrigin
	if err := readRecord(m.swapPath("origins", name), &o); err != nil || !o.matches(meta) {
		return bundleOrigin{}, ErrDigestMismatch
	}
	return o, nil
}

// MySQL can reorder objects and rewrite numbers in raw config/form schemas.
func manifestFields(m Manifest) (map[string]any, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil {
		return nil, err
	}
	canonicalNumbers(fields)
	return fields, nil
}

// Keep a signed coefficient and a decimal exponent. Only the exponent itself
// needs arithmetic, so even 1e1000000000 never allocates a billion digits.
// UseNumber has already checked the JSON number grammar.
func canonicalNumbers(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			v[key] = canonicalNumbers(child)
		}
	case []any:
		for i, child := range v {
			v[i] = canonicalNumbers(child)
		}
	case json.Number:
		n := v.String()
		var exponent big.Int
		if i := strings.IndexAny(n, "eE"); i >= 0 {
			exponent.SetString(n[i+1:], 10)
			n = n[:i]
		}
		n, negative := strings.CutPrefix(n, "-")
		whole, fraction, _ := strings.Cut(n, ".")
		digits := strings.TrimLeft(whole+fraction, "0")
		if digits == "" {
			return json.Number("0")
		}
		coefficient := strings.TrimRight(digits, "0")
		exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(coefficient)-len(fraction))))
		if negative {
			coefficient = "-" + coefficient
		}
		return json.Number(coefficient + "e" + exponent.String())
	}
	return value
}

// Restoration skips the usual metadata write. Require the exact generation
// that wrote the row before executing any of its code, including top-level JS.
func verifyRestore(meta PluginMetaRecord, inst *instance, enabled bool) error {
	name := inst.info.Name
	want := "disabled"
	if enabled {
		want = "enabled"
	}
	origin := bundleOrigin{Name: name, Version: inst.info.Version, Source: inst.source,
		Trust: inst.trust, Signer: inst.signer, Checksum: inst.checksum}
	var snapshot storedManifest
	if !origin.matches(meta) || meta.State != want ||
		json.Unmarshal(meta.Manifest, &snapshot) != nil || snapshot.Name != name ||
		snapshot.Version != meta.Version || snapshot.TreeSHA == "" || snapshot.TreeSHA != inst.treeSHA ||
		enabled && snapshot.GuardPolicies == nil {
		return ErrDigestMismatch
	}
	// The manifest was parsed before the directory walk. Bind that parsed
	// entrypoint and permission set to the same persisted generation too.
	declared, err := manifestFields(inst.info.Manifest)
	if err != nil {
		return err
	}
	committed, err := manifestFields(snapshot.Manifest)
	if err != nil || !reflect.DeepEqual(declared, committed) {
		return ErrDigestMismatch
	}
	inst.guardPolicies = snapshot.GuardPolicies
	return nil
}

var errSwapUncertain = errors.New("plugin activation outcome unknown; recovery required")

// Keep the previous public values next to the backup only. Embedding the
// original fields keeps receipts from earlier installations readable.
type rollbackReceipt struct {
	bundleOrigin
	Public        json.RawMessage `json:"public,omitempty"`
	GuardPolicies map[string]bool `json:"guardPolicies"`
}

// Previous records a physical tree, not whether a plugin is enabled. A
// missing tree can still have a previously activated policy to protect.
type swapIntent struct {
	Incoming       bundleOrigin
	Previous       *bundleOrigin
	PreviousGuards map[string]bool `json:"previousGuards"`
	Rollback       bool
	Tracked        bool // ID also names a row updated inside the activation transaction
	Marker         bool // platform stores without the SQL installation ledger
	Staged         bool // previous tree and public receipt await promotion
	ID             string
}

func (m *Manager) pendingIntent(name string) (swapIntent, error) {
	var j swapIntent
	if err := readRecord(m.swapPath("pending", name), &j); err != nil {
		return j, err
	}
	id, err := hex.DecodeString(j.ID)
	if err != nil || len(id) != 16 || j.Incoming.Name != name || j.Incoming.Blocked || j.Incoming.TreeSHA == "" {
		return j, ErrDigestMismatch
	}
	if j.Staged && (j.Rollback || j.Previous == nil || j.Previous.Name != name || j.Previous.TreeSHA == "") {
		return j, ErrDigestMismatch
	}
	return j, nil
}

func (m *Manager) outgoingPath(j swapIntent) string {
	if j.Rollback || (j.Previous != nil && j.Previous.Blocked && j.Previous.TreeSHA == "") {
		return filepath.Join(m.stateDir(), "quarantine", "trash", j.ID)
	}
	if j.Staged {
		return filepath.Join(m.stateDir(), "pending", j.Incoming.Name, "tree")
	}
	return filepath.Join(m.stateDir(), "rollback", j.Incoming.Name)
}

// The old rollback point remains untouched until both SQL and the new
// origin are durable. Each rename can be replayed independently after a crash.
func (m *Manager) promoteRollback(j swapIntent) error {
	name := j.Incoming.Name
	staged := m.outgoingPath(j)
	backup := filepath.Join(m.stateDir(), "rollback", name)
	if _, err := os.Lstat(staged); err == nil {
		if err := j.Previous.checkPrevious(name, staged); err != nil {
			return err
		}
		// Keep the displaced pair under this journal until its successor
		// has landed and passed verification. Every step is replayable.
		displaced := filepath.Join(filepath.Dir(staged), "previous")
		for _, suffix := range []string{"", ".json"} {
			if err := moveIfPresent(backup+suffix, displaced+suffix); err != nil {
				return err
			}
		}
		if err := moveDurably(staged, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if err := j.Previous.checkPrevious(name, backup); err != nil {
		return err
	}
	if err := moveIfPresent(staged+".json", backup+".json"); err != nil {
		return err
	}
	// The previous attempt may have renamed the receipt but failed to
	// sync it. Repeat the barrier even when both sources have vanished.
	if err := syncDir(filepath.Dir(backup)); err != nil {
		return err
	}
	var receipt rollbackReceipt
	if err := readRecord(backup+".json", &receipt); err != nil {
		return err
	}
	if receipt.bundleOrigin != *j.Previous {
		return ErrDigestMismatch
	}
	return nil
}

func (m *Manager) clearPending(j swapIntent) error {
	name := j.Incoming.Name
	if j.Staged {
		if err := os.RemoveAll(filepath.Join(m.stateDir(), "pending", name)); err != nil {
			return err
		}
	}
	if err := syncDir(filepath.Dir(m.swapPath("pending", name))); err != nil {
		return err
	}
	return removeRecord(m.swapPath("pending", name))
}

func (m *Manager) finishSwap(j swapIntent) error {
	name := j.Incoming.Name
	if err := writeRecord(m.swapPath("origins", name), j.Incoming); err != nil {
		return err
	}
	if j.Staged {
		if err := m.promoteRollback(j); err != nil {
			return err
		}
	} else if j.Rollback {
		if err := removeRecord(m.swapPath("rollback", name)); err != nil {
			return err
		}
	}
	return m.clearPending(j)
}

// A later change may retry publication cleanup without restarting. A
// failed or indeterminate swap still needs full recovery before mutation.
func (m *Manager) checkPending(ctx context.Context, name string) error {
	if !nameRe.MatchString(name) {
		return ErrPluginNotFound
	}
	j, err := m.pendingIntent(name)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return errors.Join(errSwapUncertain, err)
	}
	m.mu.RLock()
	inst := m.instances[name]
	published := inst != nil && !inst.loadFailed && inst.info.Version == j.Incoming.Version && inst.checksum == j.Incoming.Checksum
	m.mu.RUnlock()
	if !published {
		return errSwapUncertain
	}
	committed, err := m.swapCommitted(ctx, j)
	if err != nil || !committed {
		return errors.Join(errSwapUncertain, err)
	}
	if err := j.Incoming.verify(name, j.Incoming.Version, filepath.Join(m.pluginDir(), name)); err != nil {
		return err
	}
	if err := m.finishSwap(j); err != nil {
		return err
	}
	m.mu.Lock()
	inst.cleanupPending = false
	m.mu.Unlock()
	return nil
}

func (m *Manager) recoverSwaps(ctx context.Context) (map[string]error, error) {
	entries, err := os.ReadDir(filepath.Join(m.stateDir(), "pending"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	blocked := make(map[string]error)
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !nameRe.MatchString(name) {
			continue
		}
		done, err := m.beginChange(ctx, name)
		if err != nil {
			return nil, err
		}
		if err := m.recoverSwap(ctx, name); err != nil {
			// Publish errors only for enabled or installed names. A stray
			// journal remains available for inspection and checkPending.
			blocked[name] = fmt.Errorf("recover plugin: %w", err)
			slog.Warn("plugin: recovery failed", "plugin", name, "error", err)
		}
		done()
	}
	return blocked, nil
}

func activationKey(name string) string { return "plugin_activation:" + name }

func (m *Manager) swapCommitted(ctx context.Context, j swapIntent) (bool, error) {
	if j.Tracked {
		st := m.installTxStore()
		if st == nil {
			return false, ErrPluginNoStore
		}
		state, err := st.InstallTxState(ctx, j.ID)
		if err != nil {
			return false, err
		}
		switch state {
		case "loaded", "disabled":
			meta, ok, err := m.platformStore().GetPluginMeta(ctx, j.Incoming.Name)
			if err != nil {
				return false, err
			}
			if !ok || !j.Incoming.matches(meta) {
				return false, errSwapUncertain
			}
			return true, nil
		case "verifying", "failed":
			return false, nil
		default:
			return false, errSwapUncertain
		}
	}
	if j.Marker {
		st := m.platformStore()
		if st == nil {
			return false, ErrPluginNoStore
		}
		id, ok, err := st.GetOption(ctx, activationKey(j.Incoming.Name))
		return ok && id == j.ID, err
	}
	// Legacy journals and hosts without the SQL installation ledger.
	if st := m.platformStore(); st != nil {
		meta, ok, err := st.GetPluginMeta(ctx, j.Incoming.Name)
		return ok && j.Incoming.matches(meta), err
	}
	var current bundleOrigin
	err := readRecord(m.swapPath("origins", j.Incoming.Name), &current)
	if os.IsNotExist(err) {
		return false, nil
	}
	return current == j.Incoming, err
}

// An unreadable tree has no executable identity. Recovery may move it back
// to its original path, but must never open a file inside or execute it.
func (o bundleOrigin) checkPrevious(name, path string) error {
	if o.Name == name && o.Blocked && o.TreeSHA == "" {
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return ErrDigestMismatch
		}
		return nil
	}
	return o.checkTree(name, path)
}

// SQL is the commit point. Until then restore the previous tree, even for
// a same-version replacement. Recovery is idempotent across both renames.
func (m *Manager) recoverSwap(ctx context.Context, name string) error {
	j, err := m.pendingIntent(name)
	if err != nil {
		return err
	}
	target := filepath.Join(m.pluginDir(), name)
	old := m.outgoingPath(j)
	previousInPlace := false
	if j.Previous != nil {
		if _, err := os.Lstat(old); os.IsNotExist(err) {
			previousInPlace = true
		} else if err != nil {
			return err
		}
	}
	_, targetErr := os.Lstat(target)
	if targetErr != nil && !os.IsNotExist(targetErr) {
		return targetErr
	}
	// A tracked commit is authoritative even if a directory has since
	// disappeared. For legacy journals, never infer a commit from identical
	// metadata before either rename, including after a non-purging uninstall.
	if j.Tracked || j.Marker || (!previousInPlace && targetErr == nil) {
		committed, err := m.swapCommitted(ctx, j)
		if err != nil {
			return errors.Join(errSwapUncertain, err)
		}
		if committed {
			if err := j.Incoming.verify(name, j.Incoming.Version, target); err != nil {
				return err
			}
			return m.finishSwap(j)
		}
	}
	if previousInPlace {
		if err := syncDir(filepath.Dir(target)); err != nil {
			return err
		}
		if err := j.Previous.checkPrevious(name, target); err != nil {
			return err
		}
		return m.clearPending(j)
	}
	if j.Previous != nil {
		if err := j.Previous.checkPrevious(name, old); err != nil {
			return err
		}
	}
	if targetErr == nil {
		dest := filepath.Join(m.stateDir(), "quarantine", j.ID)
		if j.Rollback {
			if err := j.Incoming.verify(name, j.Incoming.Version, target); err != nil {
				return err
			}
			dest = filepath.Join(m.stateDir(), "rollback", name)
		}
		if err := moveDurably(target, dest); err != nil {
			return err
		}
	}
	if j.Previous != nil {
		if err := moveDurably(old, target); err != nil {
			return err
		}
	}
	return m.clearPending(j)
}

func (m *Manager) swap(ctx context.Context, source string, j swapIntent, enabled bool, snapshot []byte) error {
	j.Marker = !j.Tracked && m.platformStore() != nil
	incoming := j.Incoming
	name := incoming.Name
	info, err := loadManifest(source, name)
	if err != nil {
		return err
	}
	if _, err := m.schemaVersion(ctx, info); err != nil {
		return err
	}
	release, err := m.reserveInstance(name)
	if err != nil {
		return err
	}
	defer release()
	target := filepath.Join(m.pluginDir(), name)
	pending := m.swapPath("pending", name)
	if err := m.checkPending(ctx, name); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err == nil {
		if !fi.IsDir() {
			return ErrDigestMismatch
		}
		previous, err := m.currentOrigin(ctx, name)
		if err != nil {
			if incoming.Trust != TrustVerified || j.Rollback || !errors.Is(err, ErrDigestMismatch) {
				return err
			}
			previous = bundleOrigin{Name: name, Blocked: true}
		}
		j.Previous = &previous
	} else if !os.IsNotExist(err) {
		return err
	}
	var receipt rollbackReceipt
	// A replacement can remove the last public copy of a legacy secret,
	// even if the incoming schema no longer declares it. Complete any
	// outstanding import before creating a sanitized rollback receipt.
	adopt := info.Config
	if snapshot != nil {
		// Rollback will read its public receipt instead of the SQL row.
		// It cannot adopt an otherwise unclassified configuration.
		adopt = nil
	}
	if err := m.flushLegacyConfig(ctx, name, adopt); err != nil {
		return err
	}
	if enabled {
		j.PreviousGuards = m.currentPolicies(name)
	}
	if j.Previous != nil && !j.Rollback && j.Previous.TreeSHA != "" {
		j.Staged = true
		receipt.bundleOrigin = *j.Previous
		receipt.GuardPolicies = j.PreviousGuards
		if !j.Previous.Blocked {
			receipt.Public, snapshot, err = m.upgradeConfig(ctx, info)
			if err != nil {
				return err
			}
		}
	}
	old := m.outgoingPath(j)
	if err := ensureDir(filepath.Dir(old), 0700); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeRecord(pending, j); err != nil {
		return err
	}
	if j.Staged {
		if err := writeRecord(old+".json", receipt); err != nil {
			return errors.Join(err, m.clearPending(j))
		}
	}
	// A rename can succeed before syncing its parents fails. Remember
	// what moved so we never delete a still-needed journal on that path.
	var movedOld, movedNew bool
	restoreTrees := func() error {
		if movedNew {
			if err := moveDurably(target, source); err != nil {
				return err
			}
		}
		if movedOld {
			if err := moveDurably(old, target); err != nil {
				return err
			}
		}
		return nil
	}
	publish := func() error {
		if j.Previous != nil {
			if err := os.Rename(target, old); err != nil {
				return err
			}
			movedOld = true
			if err := syncRename(target, old); err != nil {
				return err
			}
		}
		if err := os.Rename(source, target); err != nil {
			return err
		}
		movedNew = true
		return syncRename(source, target)
	}
	if err := publish(); err != nil {
		if restore := restoreTrees(); restore != nil {
			return errors.Join(err, restore)
		}
		return errors.Join(err, m.clearPending(j))
	}
	m.stopRuntime(name, true)
	load := func(origin bundleOrigin, restore bool) error {
		if origin.Blocked {
			return ErrDigestMismatch
		}
		work, cancel := m.workContext(ctx, 30*time.Second)
		defer cancel()
		a := activation{start: enabled, restore: restore, audit: true}
		if !restore {
			a.swap = &j
			a.snapshot = snapshot
		} else if m.platformStore() == nil {
			if on, err := m.readEnabledOption(work, name); err != nil {
				return err
			} else if on != enabled {
				return errors.New("plugin enablement changed before restoration")
			}
		}
		inst, err := m.loadOne(work, name, &origin)
		if err != nil {
			return err
		}
		if err := m.activate(work, inst, a); err != nil {
			return err
		}
		m.replaceInstance(name, inst)
		return nil
	}
	if err := load(incoming, false); err != nil {
		if errors.Is(err, errSwapUncertain) {
			m.publishFailure(name, err, enabled)
			return err
		}
		failure := fmt.Errorf("plugin activation failed: %w", err)
		if err := restoreTrees(); err != nil {
			failure = errors.Join(failure, err)
			m.publishFailure(name, failure, enabled)
			return failure
		}
		if j.Previous != nil {
			if restoreErr := load(*j.Previous, true); restoreErr == nil {
				return errors.Join(failure, m.clearPending(j))
			} else {
				failure = errors.Join(failure, restoreErr)
			}
		}
		if enabled || j.Previous != nil {
			m.publishFailure(name, failure, enabled)
		}
		return errors.Join(failure, m.clearPending(j))
	}
	// SQL and the published runtime are already authoritative. A receipt
	// failure is retryable cleanup, never a failed activation.
	if err := m.finishSwap(j); err != nil {
		if retry := m.finishSwap(j); retry != nil {
			slog.Warn("plugin: committed, cleanup pending", "plugin", name, "error", retry)
			m.mu.Lock()
			m.instances[name].cleanupPending = true
			m.mu.Unlock()
		}
	}
	return nil
}
