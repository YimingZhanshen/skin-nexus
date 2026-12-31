package plugin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"skin-nexus/server/internal/signedpkg"
)

var (
	ErrInstallBlocked  = errors.New("plugin install blocked by plan")
	ErrConsentRequired = errors.New("plugin install requires capability consent")
	ErrNoRollback      = errors.New("no rollback version available")
	// ErrUnverifiedPlugin means the bundle is unsigned, signed by an unknown
	// key, or has an invalid signature. Local uploads may retry with
	// AcceptUnverified; the market path never does.
	ErrUnverifiedPlugin = errors.New("plugin bundle is not signed by a trusted key")
	ErrDigestMismatch   = errors.New("plugin bundle changed since inspection")
)

// InstallOptions carries the caller's trust decision.
type InstallOptions struct {
	Consent          bool
	Source           string // market | upload | manual
	AcceptUnverified bool
	ExpectedZipSHA   string // optional: binds confirmation to inspected bytes
}

type DataPurger interface {
	DeletePluginData(ctx context.Context, plugin string) error
}

type InstallResult struct {
	Plan       *InstallPlan      `json:"plan,omitempty"`
	State      string            `json:"state"`
	Source     string            `json:"source,omitempty"`
	Inspection *BundleInspection `json:"inspection,omitempty"`
}

func (m *Manager) stateDir() string {
	if m.cfg.StateDir != "" {
		return m.cfg.StateDir
	}
	return filepath.Join(m.pluginDir(), ".state")
}

func (m *Manager) ensureInstallDirs() error {
	for _, d := range []string{"staging", "rollback", "quarantine", "cache"} {
		if err := ensureDir(filepath.Join(m.stateDir(), d), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func txID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// InstallBytes writes bytes to a temporary file and installs it. Market
// downloads already verified the transport SHA-256; InspectBundle re-checks
// the signature here.
func (m *Manager) InstallBytes(ctx context.Context, data []byte, opts InstallOptions) (*InstallResult, error) {
	path, release, err := m.stageBytes(data)
	if err != nil {
		return nil, err
	}
	defer release()
	return m.InstallBundle(ctx, path, opts)
}

// InstallBundle inspects trust, stages the bundle and journals the live
// directory switch. New installs stay disabled. Upgrades keep their previous
// enabled state.
func (m *Manager) InstallBundle(ctx context.Context, zipPath string, opts InstallOptions) (result *InstallResult, retErr error) {
	if err := m.ensureInstallDirs(); err != nil {
		return nil, err
	}
	insp, err := m.InspectBundle(zipPath)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedZipSHA != "" && opts.ExpectedZipSHA != insp.ZipSHA {
		return &InstallResult{Inspection: insp, State: "stale", Source: opts.Source}, ErrDigestMismatch
	}
	if insp.Status != TrustVerified && !opts.AcceptUnverified {
		return &InstallResult{Inspection: insp, State: "unverified", Source: opts.Source}, ErrUnverifiedPlugin
	}
	finish, err := m.beginChange(ctx, insp.Name)
	if err != nil {
		return nil, err
	}
	defer finish()
	source := opts.Source
	if source == "" {
		source = "manual"
	}
	txid := txID()
	if txStore := m.installTxStore(); txStore != nil {
		kind, from := "install", ""
		if cur := m.statusOf(insp.Name); cur != nil {
			kind, from = "upgrade", cur.Version
		}
		if err := txStore.CreateInstallTx(ctx, InstallTxRecord{
			ID: txid, Plugin: insp.Name, Kind: kind, FromVersion: from, ToVersion: insp.Version,
			Source: source, State: "verifying", ActorUID: ActorFromContext(ctx),
		}); err != nil {
			return nil, err
		}
		defer func() {
			// The activation itself records success. Never overwrite its
			// decision after a lost COMMIT reply or an interrupted cleanup.
			if retErr == nil || errors.Is(retErr, errSwapUncertain) {
				return
			}
			state := "failed"
			if result != nil && result.State != "" {
				state = result.State
			}
			commit, cancel := m.workContext(ctx, 5*time.Second)
			defer cancel()
			_ = txStore.UpdateInstallTx(commit, txid, state, retErr.Error())
		}()
	}
	lease, err := m.newStage(insp.Name)
	if err != nil {
		return nil, err
	}
	defer lease.release()
	stage := lease.path
	if err := extractZip(zipPath, stage); err != nil {
		return nil, err
	}
	root, err := findPluginRoot(stage)
	if err != nil {
		return nil, err
	}
	info, err := loadManifest(root, insp.Name)
	if err != nil {
		return nil, err
	}
	if info.Version != insp.Version {
		return nil, fmt.Errorf("bundle version %s != manifest version %s", insp.Version, info.Version)
	}
	if m.cfg.HostVersion != "" {
		if err := info.CheckMinServer(m.cfg.HostVersion); err != nil {
			return &InstallResult{Plan: &InstallPlan{Name: insp.Name, Version: insp.Version, CanInstall: false, Missing: []string{err.Error()}}, State: "blocked", Source: source, Inspection: insp}, ErrInstallBlocked
		}
	}
	plan, err := m.PlanInstall(PlanInput{
		Name: info.Name, Version: info.Version, Permissions: info.Permissions,
		Requires: info.Requires, Conflicts: info.Conflicts,
	})
	if err != nil {
		return nil, err
	}
	if !plan.CanInstall {
		return &InstallResult{Plan: plan, State: "blocked", Source: source, Inspection: insp}, ErrInstallBlocked
	}
	if len(plan.AddedPermissions) > 0 && !opts.Consent {
		return &InstallResult{Plan: plan, State: "consent", Source: source, Inspection: insp}, ErrConsentRequired
	}
	wasEnabled, err := m.enabledBeforeSwap(ctx, info.Name)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hash, err := signedpkg.SHA256File(zipPath)
	if err != nil {
		return nil, err
	}
	if hash != insp.ZipSHA {
		return nil, ErrDigestMismatch
	}
	tree, err := treeSHA(root)
	if err != nil {
		return nil, err
	}
	incoming := bundleOrigin{Name: info.Name, Version: info.Version, Source: source, Trust: insp.Status, Signer: insp.KeyID, Checksum: insp.ZipSHA, TreeSHA: tree}
	j := swapIntent{Incoming: incoming, ID: txid, Tracked: m.installTxStore() != nil}
	if err := m.swap(ctx, root, j, wasEnabled, nil); err != nil {
		return nil, err
	}
	st := m.statusOf(info.Name)
	action := "plugin_install"
	if wasEnabled {
		action = "plugin_upgrade"
	}
	m.audit(ctx, action, map[string]any{
		"plugin": info.Name, "version": info.Version, "source": source,
		"trust": insp.Status, "signer": insp.KeyID, "digest": insp.ZipSHA,
	})
	return &InstallResult{Plan: plan, State: st.State, Source: source, Inspection: insp}, nil
}

func (m *Manager) enabledBeforeSwap(ctx context.Context, name string) (bool, error) {
	m.mu.RLock()
	inst := m.instances[name]
	running := inst != nil && inst.enabled
	m.mu.RUnlock()
	if running {
		return true, nil
	}
	return m.readEnabledOption(ctx, name)
}

func (m *Manager) statusOf(name string) *Status {
	m.mu.RLock()
	inst := m.instances[name]
	if inst == nil {
		m.mu.RUnlock()
		return nil
	}
	st, rt := inst.status(), inst.rt
	m.mu.RUnlock()
	st.addRuntime(rt)
	return &st
}

func (m *Manager) currentOrigin(ctx context.Context, name string) (bundleOrigin, error) {
	dir := filepath.Join(m.pluginDir(), name)
	tree, err := treeSHA(dir)
	if err != nil {
		// Only a verified replacement may move an unreadable tree aside.
		// Keep SQL errors separate so they can never authorize a repair.
		return bundleOrigin{}, errors.Join(ErrDigestMismatch, err)
	}
	// A repair may replace an unreadable receipt or modified files. Pin
	// their bytes for crash recovery without granting permission to run
	// them as a manual plugin on failed activation or a later rollback.
	blocked := bundleOrigin{Name: name, TreeSHA: tree, Blocked: true}
	if st := m.platformStore(); st != nil {
		meta, ok, err := st.GetPluginMeta(ctx, name)
		if err != nil {
			return bundleOrigin{}, err
		}
		var snapshot storedManifest
		if !ok || json.Unmarshal(meta.Manifest, &snapshot) != nil || snapshot.Name != name ||
			snapshot.Version != meta.Version || snapshot.TreeSHA != tree {
			return blocked, nil
		}
		if meta.Checksum != "" || meta.Trust != "" || meta.Signer != "" {
			o, err := m.managedOrigin(name, meta)
			if err != nil || o.TreeSHA != tree {
				return blocked, nil
			}
			return o, nil
		}
		if meta.Source != "manual" {
			return blocked, nil
		}
		return bundleOrigin{Name: name, Version: meta.Version, Source: meta.Source, TreeSHA: tree}, nil
	} else {
		var o bundleOrigin
		if err := readRecord(m.swapPath("origins", name), &o); err == nil {
			if o.TreeSHA != tree {
				return blocked, nil
			}
			return o, nil
		} else if !os.IsNotExist(err) {
			return blocked, nil
		}
	}
	info, _ := loadManifest(dir, name)
	return bundleOrigin{Name: name, Version: info.Version, Source: "manual", TreeSHA: tree}, nil
}

// Rollback restores the previous version saved by the last upgrade.
func (m *Manager) Rollback(ctx context.Context, name string) error {
	if !nameRe.MatchString(name) {
		return ErrNoRollback
	}
	finish, err := m.beginChange(ctx, name)
	if err != nil {
		return err
	}
	defer finish()
	if err := m.checkPending(ctx, name); err != nil {
		return err
	}
	backup := filepath.Join(m.stateDir(), "rollback", name)
	if _, err := os.Stat(backup); err != nil {
		return ErrNoRollback
	}
	var receipt rollbackReceipt
	if err := readRecord(backup+".json", &receipt); os.IsNotExist(err) {
		// Only unmanaged development directories support untracked backups.
		current, err := m.currentOrigin(ctx, name)
		if err != nil || current.Blocked || current.Checksum != "" {
			return ErrDigestMismatch
		}
		info, err := loadManifest(backup, name)
		if err != nil {
			return err
		}
		tree, err := treeSHA(backup)
		if err != nil {
			return err
		}
		receipt.bundleOrigin = bundleOrigin{Name: name, Version: info.Version, Source: "manual", TreeSHA: tree}
	} else if err != nil {
		return err
	}
	origin := receipt.bundleOrigin
	if err := origin.verify(name, origin.Version, backup); err != nil {
		return err
	}
	j := swapIntent{ID: txID(), Incoming: origin, Rollback: true}
	enabled, err := m.enabledBeforeSwap(ctx, name)
	if err != nil {
		return err
	}
	if st := m.installTxStore(); st != nil {
		if err := st.CreateInstallTx(ctx, InstallTxRecord{ID: j.ID, Kind: "rollback", Plugin: name, ToVersion: origin.Version, Source: origin.Source, State: "verifying", ActorUID: ActorFromContext(ctx)}); err != nil {
			return err
		}
		j.Tracked = true
	}
	if err := m.swap(ctx, backup, j, enabled, receipt.Public); err != nil {
		if j.Tracked && !errors.Is(err, errSwapUncertain) {
			work, cancel := m.workContext(ctx, 5*time.Second)
			defer cancel()
			_ = m.installTxStore().UpdateInstallTx(work, j.ID, "failed", err.Error())
		}
		return err
	}
	m.audit(ctx, "plugin_rollback", map[string]any{"plugin": name})
	return nil
}

// Uninstall removes the live plugin directory. Data is kept unless purge.
func (m *Manager) Uninstall(ctx context.Context, name string, purge bool) error {
	finish, err := m.beginChange(ctx, name)
	if err != nil {
		return err
	}
	defer finish()
	if err := m.checkPending(ctx, name); err != nil {
		return err
	}
	purger, canPurge := m.platformStore().(DataPurger)
	if purge && !canPurge && m.platformStore() != nil {
		return ErrPluginNoStore
	}
	if err := m.disable(ctx, name); err != nil {
		return err
	}
	// disable has unpublished and joined all VMs, including routes that
	// submit jobs. A late claim still has to match its original lease and
	// the worker's final UPDATE can never recreate a deleted row.
	if purge {
		if err := m.cleanupStaging(name); err != nil {
			return err
		}
		for _, path := range []string{
			filepath.Join(m.stateDir(), "rollback", name),
			m.swapPath("rollback", name),
			filepath.Join(m.stateDir(), "pending", name),
		} {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
		}
	} else if m.cfg.Jobs != nil {
		if err := m.cfg.Jobs.ReconcileHandlers(ctx, name, nil); err != nil {
			return err
		}
	}
	target := filepath.Join(m.pluginDir(), name)
	trash := filepath.Join(m.stateDir(), "quarantine", "trash", txID())
	if err := ensureDir(filepath.Dir(trash), 0o755); err != nil {
		return err
	}
	moved := false
	if _, err := os.Lstat(target); err == nil {
		if err := moveDurably(target, trash); err != nil {
			return err
		}
		moved = true
	} else if !os.IsNotExist(err) {
		return err
	}
	// Never leave a managed live tree without its SQL trust record, even
	// if Windows refuses the rename. Keep the disabled instance retryable.
	var identCount, stateCount int64
	if m.cfg.PurgeExternalLogin != nil {
		var err error
		identCount, stateCount, err = m.cfg.PurgeExternalLogin(ctx, name)
		if err != nil {
			return err
		}
	}
	if purge {
		if moved {
			if err := os.RemoveAll(trash); err != nil {
				return err
			}
		}
		if canPurge {
			if err := purger.DeletePluginData(ctx, name); err != nil {
				return err
			}
		} else if m.cfg.Jobs != nil {
			if err := m.cfg.Jobs.PurgePlugin(ctx, name); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(m.swapPath("origins", name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	m.removeInstance(name)
	m.audit(ctx, "plugin_uninstall", map[string]any{
		"plugin": name, "purge": purge,
		"external_identities_deleted": identCount, "external_states_deleted": stateCount,
	})
	return nil
}

func (m *Manager) stopRuntime(name string, replacing bool) {
	m.mu.Lock()
	inst, ok := m.instances[name]
	if !ok {
		m.mu.Unlock()
		return
	}
	rt, jobRt := inst.rt, inst.jobRt
	if !replacing {
		inst.guardPolicies = nil
	}
	inst.rt, inst.jobRt = nil, nil
	inst.enabled = false
	inst.state = "disabled"
	inst.health = "disabled"
	inst.updatedAt = time.Now()
	m.refreshHostInfoLocked()
	m.mu.Unlock()
	closeRuntimes(rt, jobRt)
	if jobRt != nil {
		// No old step may publish a cursor after migration or purge.
		inst.jobSem <- struct{}{}
		<-inst.jobSem
	}
}

func (m *Manager) removeInstance(name string) {
	m.mu.Lock()
	var rt, jobRt *runtime
	if inst, ok := m.instances[name]; ok {
		rt, jobRt = inst.rt, inst.jobRt
		inst.rt, inst.jobRt = nil, nil
		delete(m.instances, name)
	}
	out := m.order[:0]
	for _, n := range m.order {
		if n != name {
			out = append(out, n)
		}
	}
	m.order = out
	m.refreshHostInfoLocked()
	m.mu.Unlock()
	closeRuntimes(rt, jobRt)
}

// CleanupOldState prunes rollback copies older than the retention window.
func (m *Manager) CleanupOldState(maxAge time.Duration) {
	root := filepath.Join(m.stateDir(), "rollback")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cut := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !e.IsDir() || !nameRe.MatchString(e.Name()) {
			continue
		}
		name := e.Name()
		finish, err := m.beginChange(m.ctx, name)
		if err != nil {
			return
		}
		// Expire a pair by the receipt's publication time. An old file
		// mtime in a freshly upgraded tree must not evict its rollback.
		receipt := m.swapPath("rollback", name)
		_, pendingErr := os.Lstat(m.swapPath("pending", name))
		if info, err := os.Lstat(receipt); os.IsNotExist(pendingErr) && err == nil && info.ModTime().Before(cut) {
			if os.RemoveAll(filepath.Join(root, name)) == nil {
				_ = os.Remove(receipt)
			}
		}
		finish()
	}
}
