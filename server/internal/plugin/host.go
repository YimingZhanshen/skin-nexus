package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/signedpkg"
)

// StateStore is the minimal options K/V surface the host needs to persist
// enable/disable state. *store.Mysql satisfies it.
type StateStore interface {
	GetOption(ctx context.Context, k string) (string, bool, error)
	SetOption(ctx context.Context, k, v string) error
}

// RuntimeConfig tunes the host. Zero durations fall back to safe defaults.
type RuntimeConfig struct {
	Dir         string
	HostVersion string
	State       StateStore // v1 fallback; Store wins when set
	Store       PlatformStore
	Audit       func(ctx context.Context, action string, detail map[string]any)

	SessionResolver SessionResolver
	SessionCookie   string
	BearerResolver  BearerResolver // Authorization: Bearer → identity (machine clients)
	Account         AccountService // host-mediated player/texture bridge
	SecretBox       *SecretBox
	ClientIP        func(*http.Request) string
	AccessLog       func(ctx context.Context, pluginName, method, path, ip string, status, ms int64, tier string, uid int64)
	// VerifyPending reports whether the signed-in account is still blocked by
	// the email-verification gate. It is the SAME verdict webapi/adminapi
	// consume (nil = gate off). Only session-tier routes consult it; public
	// content and bearer machine clients stay open.
	VerifyPending func(ctx context.Context, uid int64) bool

	StateDir  string            // default <Dir>/.state
	Keyring   signedpkg.Keyring // required for signed bundle install
	MarketURL string            // signed static registry URL (empty = market off)
	UploadMax int64             // admin bundle upload cap (default 64 MiB)
	Jobs      *jobs.Store       // durable plugin job queue (nil = jobs disabled)
	JobsReady <-chan struct{}   // close after boot wiring, nil for fully wired standalone hosts

	// PurgeExternalLogin removes the plugin's external-login bindings and
	// pending states on uninstall; it returns the deleted row counts. Wired by
	// main to the same store the core sign-in flow reads.
	PurgeExternalLogin func(ctx context.Context, plugin string) (identities, states int64, err error)

	HookTimeout  time.Duration // default 100ms
	AuthTimeout  time.Duration // default 50ms
	RouteTimeout time.Duration // default 1s
	LoadTimeout  time.Duration // default 2s (entrypoint execution)
}

func (c *RuntimeConfig) withDefaults() {
	if c.HookTimeout <= 0 {
		c.HookTimeout = 100 * time.Millisecond
	}
	if c.AuthTimeout <= 0 {
		c.AuthTimeout = 50 * time.Millisecond
	}
	if c.RouteTimeout <= 0 {
		c.RouteTimeout = time.Second
	}
	if c.LoadTimeout <= 0 {
		c.LoadTimeout = 2 * time.Second
	}
	if c.UploadMax <= 0 {
		c.UploadMax = 64 << 20
	}
	if c.SessionCookie == "" {
		c.SessionCookie = "skin_session"
	}
	if c.StateDir == "" && c.Dir != "" {
		c.StateDir = filepath.Join(c.Dir, ".state")
	}
}

func (c *RuntimeConfig) timeouts() timeouts {
	return timeouts{hook: c.HookTimeout, auth: c.AuthTimeout, route: c.RouteTimeout, load: c.LoadTimeout}
}

// goRoute is a host-level (Go) plugin route registered via Manager.Bus.
type goRoute struct {
	method  string
	path    string
	handler func(ctx context.Context, req map[string]interface{}) (int, interface{})
	timeout time.Duration
}

type instance struct {
	info           Info
	rt             *runtime
	jobRt          *runtime
	enabled        bool
	state          string // loaded | disabled | error
	health         string // ok | degraded | error | disabled
	lastErr        string
	loadedAt       time.Time
	installedAt    time.Time
	updatedAt      time.Time
	source         string // market | upload | manual
	trust          string // verified | unknown-key | unsigned | invalid | ""
	signer         string // bundle key id
	checksum       string // zip SHA-256
	treeSHA        string // content at activation, including manual packages
	script         []byte // verified input shared by the candidate's VMs
	configSchema   *ConfigSchema
	config         *configState
	loadFailed     bool          // no authoritative config snapshot to write back
	cleanupPending bool          // SQL committed, filesystem receipt still pending
	jobSem         chan struct{} // one job step at a time per plugin

	guardPolicies map[string]bool // committed scope only, cleared on explicit disable
}

// Manager scans a plugin directory, owns per-plugin runtimes and dispatches
// hooks. It implements the frozen Host interface.
type Manager struct {
	cfg RuntimeConfig

	loadMu           sync.Mutex
	discoveryBlocked atomic.Bool // no authoritative inventory of enabled guards

	mu          sync.RWMutex
	instances   map[string]*instance
	order       []string
	extra       hookSet
	extraRoutes []goRoute

	events        chan eventItem
	ctx           context.Context
	cancel        context.CancelFunc
	workCtx       context.Context // claimed steps and committed changes drain until shutdown grace expires
	cancelWork    context.CancelFunc
	workers       sync.WaitGroup
	changing      map[string]chan struct{}
	deciding      map[string]*swapIntent // enabled activations between decision write and publication
	pendingImport map[string]bool        // unconfirmed config writes without a published schema
	assetReaders  map[string]*sync.WaitGroup
	reserved      int // first installations awaiting publication
	closeOnce     sync.Once
	limits        *routeLimits
	hostInfo      atomic.Pointer[HostInfo]

	marketMu      sync.Mutex
	marketCache   *MarketRegistry
	marketFetched time.Time
}

type eventItem struct {
	kind    int // eventUpload | eventLifecycle | eventAuth
	payload any
}

// event kinds routed through the bounded queue.
const (
	eventUpload = iota
	eventLifecycle
	eventAuth
	eventGeneric
)

// ErrPluginNotFound is returned by Enable/Disable/Reload for unknown names.
var ErrPluginNotFound = errors.New("plugin: not found")

// NewHost builds a Manager and starts its event worker.
func NewHost(cfg RuntimeConfig) *Manager {
	cfg.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	workCtx, cancelWork := context.WithCancel(context.Background())
	m := &Manager{
		workCtx:       workCtx,
		cancelWork:    cancelWork,
		cfg:           cfg,
		instances:     map[string]*instance{},
		events:        make(chan eventItem, 256),
		ctx:           ctx,
		cancel:        cancel,
		changing:      make(map[string]chan struct{}),
		deciding:      make(map[string]*swapIntent),
		pendingImport: make(map[string]bool),
		limits:        newRouteLimits(),
	}
	// A SQL-backed replacement has no in-memory record of outstanding
	// decisions. Keep the guard gate closed until Load reconciles them.
	m.discoveryBlocked.Store(m.installTxStore() != nil)
	m.workers.Go(m.eventWorker)
	if cfg.Jobs != nil {
		m.workers.Go(func() { m.jobWorker("worker-a") })
		m.workers.Go(func() { m.jobWorker("worker-b") })
	}
	return m
}

// Bus exposes host-level hook registration (tests / first-party integrations).
func (m *Manager) Bus() HookBus { return goBus{m} }

// SetBearerResolver wires machine-client authentication after the Yggdrasil
// service exists (main constructs it later than the plugin host). It must be
// called before the HTTP server starts serving requests.
func (m *Manager) SetBearerResolver(r BearerResolver) {
	m.mu.Lock()
	m.cfg.BearerResolver = r
	m.mu.Unlock()
}

// SetAccountService wires the player/texture bridge after the web backend
// exists (main constructs it later than the plugin host).
func (m *Manager) SetAccountService(s AccountService) {
	m.mu.Lock()
	m.cfg.Account = s
	m.mu.Unlock()
}

func (m *Manager) accountService() AccountService {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Account
}

// SetVerifyGate wires the email-verification verdict after the web backend
// exists (main constructs it later than the plugin host). Must be called before
// the HTTP server starts serving requests.
func (m *Manager) SetVerifyGate(f func(ctx context.Context, uid int64) bool) {
	m.mu.Lock()
	m.cfg.VerifyPending = f
	m.mu.Unlock()
}

func (m *Manager) verifyGate() func(ctx context.Context, uid int64) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.VerifyPending
}

// PluginSigner returns the bundle signer id recorded for a plugin, when known.
func (m *Manager) PluginSigner(name string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if inst := m.instances[name]; inst != nil {
		return inst.signer
	}
	return ""
}

func (m *Manager) logSink(line string) { slog.Info(line) }

func (m *Manager) audit(ctx context.Context, action string, detail map[string]any) {
	if m.cfg.Audit != nil {
		m.cfg.Audit(ctx, action, detail)
	}
}

func optionKey(name string) string { return "plugin_enabled:" + name }

// Load scans the plugin root. Invalid manifests are recorded as errored
// entries; only previously-enabled plugins start. A missing root is not an
// error so fresh deployments boot cleanly. Script execution happens outside
// Manager.mu so one slow entrypoint cannot block List/Handler.
func (m *Manager) Load(dir string) error {
	m.loadMu.Lock()
	defer m.loadMu.Unlock()
	// The server can continue serving diagnostics on a failed boot. Never
	// interpret an incomplete enabled list as an empty guard registry.
	m.discoveryBlocked.Store(true)
	m.mu.Lock()
	if err := m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.cfg.Dir = dir
	m.mu.Unlock()
	if err := m.cleanupStaging(""); err != nil {
		slog.Warn("plugin: staging cleanup failed", "error", err)
	}
	blocked, syncErr := m.recoverSwaps(m.ctx)
	if m.cfg.Jobs != nil {
		if err := m.cfg.Jobs.RecoverExpiredLeases(m.ctx, time.Now()); err != nil {
			// The worker repeats this sweep. Discovery must still run.
			slog.Warn("plugin: recover jobs", "error", err)
		}
	}
	// Discover enabled names independently of the filesystem. Visit them
	// first so stray directories cannot consume their registry slots.
	var names []string
	enabledNames := make(map[string]bool)
	if st := m.platformStore(); st != nil {
		enabled, err := st.ListEnabledPlugins(m.ctx)
		if err != nil {
			return errors.Join(syncErr, fmt.Errorf("list enabled plugins: %w", err))
		}
		for _, name := range enabled {
			if nameRe.MatchString(name) && !enabledNames[name] {
				enabledNames[name] = true
				names = append(names, name)
			}
		}
		if len(names) > maxPlugins {
			return errors.Join(syncErr, fmt.Errorf("enabled plugins exceed limit (%d)", maxPlugins))
		}
		sort.Strings(names)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		syncErr = errors.Join(syncErr, err)
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	// recoverSwaps logs every failure. A journal alone is not an
	// installation. checkPending still protects that name from mutation.
	seen := make(map[string]bool)
	for _, name := range names {
		if seen[name] {
			continue
		}
		if len(seen) >= maxPlugins {
			slog.Info("plugin: ignoring plugin (max plugins reached)", "name", name, "max", maxPlugins)
			continue
		}
		seen[name] = true
		finish, err := m.beginChange(m.ctx, name)
		if err != nil {
			return err
		}
		func() {
			defer finish()
			release, err := m.reserveInstance(name)
			if err != nil {
				syncErr = errors.Join(syncErr, err)
				return
			}
			defer release()
			enabled := enabledNames[name]
			delete(enabledNames, name)
			if recoveryErr := blocked[name]; recoveryErr != nil {
				m.publishFailure(name, recoveryErr, enabled)
				return
			}
			// A broken plugin is reported in List and does not stop discovery.
			inst, loadErr := m.loadOne(m.ctx, name, nil)
			if loadErr == nil {
				if m.platformStore() == nil {
					enabled, err = m.readEnabledOption(m.ctx, name)
				}
				if err != nil {
					loadErr = fmt.Errorf("read plugin enablement: %w", err)
				} else {
					loadErr = m.activate(m.ctx, inst, activation{start: enabled, audit: true, discovery: true})
				}
			}
			if loadErr != nil {
				inst.enabled, inst.loadFailed = false, true
				inst.state, inst.health, inst.lastErr = "error", "error", loadErr.Error()
				m.audit(m.ctx, "plugin_load_failed", map[string]any{"plugin": name, "version": inst.info.Version, "error": loadErr.Error()})
				// Resolve against the pre-failure row, before reconciliation
				// can create a repair form for a first-time discovery.
				if errors.Is(loadErr, errSwapUncertain) {
					syncErr = errors.Join(syncErr, loadErr)
					// Do not expose a candidate's repair form or permit writes
					// against a generation whose identity is still unknown.
					m.publishFailure(name, loadErr, true)
					return
				}
				inst.guardPolicies = m.failurePolicies(name, inst.guardPolicies, enabled, false)
				if err := m.syncInstance(m.ctx, inst); err != nil {
					syncErr = errors.Join(syncErr, fmt.Errorf("reconcile %s: %w", name, err))
				}
			}
			m.replaceInstance(name, inst)
		}()
	}
	if len(enabledNames) != 0 {
		return errors.Join(syncErr, errors.New("incomplete discovery of enabled plugins"))
	}
	m.discoveryBlocked.Store(false)
	return syncErr
}

func (m *Manager) pluginDir() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Dir
}

// loadOne builds a candidate inside beginChange. Only startup publishes
// broken plugins. An unsuccessful upgrade must leave stored config intact.
func (m *Manager) loadOne(ctx context.Context, name string, origin *bundleOrigin) (*instance, error) {
	info, err := loadManifest(filepath.Join(m.pluginDir(), name), name)
	if err != nil {
		return failedInstance(name, err), err
	}
	return m.prepareInstance(ctx, name, info, origin)
}

func failedInstance(name string, err error) *instance {
	return &instance{info: Info{Manifest: Manifest{Name: name}}, state: "error", health: "error", lastErr: err.Error(), loadFailed: true, jobSem: make(chan struct{}, 1)}
}

// Check the package before opening the activation transaction. The initial
// metadata is a hint for migration, never a source for legacy imports.
func (m *Manager) prepareInstance(ctx context.Context, name string, info Info, origin *bundleOrigin) (*instance, error) {
	inst := &instance{info: info, state: "disabled", health: "disabled", config: newConfigState(nil), jobSem: make(chan struct{}, 1)}
	if origin == nil {
		if err := m.checkPending(ctx, name); err != nil {
			return inst, err
		}
	}
	if m.cfg.HostVersion != "" {
		if err := info.CheckMinServer(m.cfg.HostVersion); err != nil {
			inst.state = "error"
			inst.health = "error"
			inst.lastErr = err.Error()
			return inst, err
		}
	}
	var historical *PluginMetaRecord
	if st := m.platformStore(); st != nil {
		if meta, ok, err := st.GetPluginMeta(ctx, name); err != nil {
			return inst, err
		} else if ok {
			inst.guardPolicies = committedPolicies(name, meta.Manifest)
			if origin == nil {
				historical = &meta
			}
			if origin == nil && (meta.Checksum != "" || meta.Trust != "" || meta.Signer != "") {
				stored, err := m.managedOrigin(name, meta)
				if err != nil {
					return inst, err
				}
				origin = &stored
			}
			if !meta.InstalledAt.IsZero() {
				inst.installedAt = meta.InstalledAt
			}
		}
	}
	if origin == nil && m.platformStore() == nil {
		var stored bundleOrigin
		if err := readRecord(m.swapPath("origins", name), &stored); err == nil {
			origin = &stored
		} else if !os.IsNotExist(err) {
			return inst, err
		}
	}
	if origin != nil || m.platformStore() != nil {
		// Oversized development trees can load manually, but never
		// qualify for automatic restoration without a verified digest.
		var err error
		inst.treeSHA, inst.script, err = inspectTree(info.Dir, info.ScriptPath)
		if err != nil && origin != nil {
			return inst, err
		}
	}
	if origin != nil {
		if origin.Blocked || origin.Name != name || origin.Version != info.Version || origin.TreeSHA != inst.treeSHA {
			return inst, ErrDigestMismatch
		}
		inst.source, inst.trust, inst.signer, inst.checksum = origin.Source, origin.Trust, origin.Signer, origin.Checksum
	}
	if historical != nil && needsConfigMigration(*historical, info.Config) {
		if err := m.migrateStoredConfig(ctx, name, info.Config, false); err != nil {
			return inst, err
		}
	}
	if m.platformStore() == nil {
		return inst, m.configure(ctx, inst, nil)
	}
	return inst, nil
}

func (m *Manager) configure(ctx context.Context, inst *instance, snapshot []byte) error {
	schema, cfg, err := m.loadConfig(ctx, inst.info.Name, inst.info, snapshot)
	inst.configSchema = schema
	if cfg != nil {
		inst.config = cfg
	}
	return err
}

func (m *Manager) startInstance(ctx context.Context, inst *instance) error {
	if inst.script == nil {
		src, err := os.ReadFile(inst.info.ScriptPath)
		if err != nil {
			return fmt.Errorf("read entrypoint: %w", err)
		}
		inst.script = src
	}
	src := string(inst.script)
	st := m.platformStore()
	var storeSvc *storeService
	if st != nil && (inst.info.hasPermission(PermStoreKV) || inst.info.hasPermission(PermStoreDocs)) {
		storeSvc = newStoreService(st, inst.info.Name, inst.info.Store, inst.info.hasPermission(PermStoreKV), inst.info.hasPermission(PermStoreDocs))
	}
	rt, err := newRuntime(ctx, inst.info, src, m.cfg.timeouts(), m.logSink, inst.config, storeSvc, m.HostInfo, m.accountService, m.cfg.Jobs)
	if err != nil {
		return err
	}
	// A write from a JS route may synchronously call every plugin's guards.
	// Keep those callbacks out of all VMs that can initiate such a write,
	// including concurrent cross-plugin calls. A guard has no route identity.
	if len(rt.hooks.guards) != 0 && (inst.info.hasPermission(PermPlayersWrite) || inst.info.hasPermission(PermEditTextures)) {
		guards, err := newRuntime(ctx, inst.info, src, m.cfg.timeouts(), m.logSink, inst.config, storeSvc, m.HostInfo, nil, m.cfg.Jobs)
		if err != nil {
			rt.close()
			return fmt.Errorf("guard VM: %w", err)
		}
		rt.guardVM = guards
		// Never silently drop a registration or weaken its failure policy
		// if an entrypoint registers handlers conditionally.
		for kind, entries := range rt.hooks.guards {
			isolated := guards.hooks.guards[kind]
			if len(isolated) != len(entries) {
				rt.close()
				return fmt.Errorf("inconsistent guard registrations for %s", kind)
			}
			for i := range entries {
				if entries[i].failClosed != isolated[i].failClosed || entries[i].timeout != isolated[i].timeout {
					rt.close()
					return fmt.Errorf("inconsistent guard policy for %s", kind)
				}
				entries[i].fn = isolated[i].fn
			}
		}
	}
	var jobRt *runtime
	if m.cfg.Jobs != nil && inst.info.hasPermission(PermScheduleJobs) && len(inst.info.Jobs) > 0 {
		jobRt, err = newRuntime(ctx, inst.info, src, m.cfg.timeouts(), m.logSink, inst.config, storeSvc, m.HostInfo, m.accountService, m.cfg.Jobs)
		if err != nil {
			rt.close()
			return err
		}
	}
	inst.rt, inst.jobRt = rt, jobRt
	inst.enabled = true
	inst.state = "loaded"
	inst.health = "ok"
	inst.lastErr = ""
	inst.loadedAt = time.Now()
	inst.updatedAt = time.Now()
	return nil
}

// Only public values may be copied into metadata or rollback receipts.
// The in-memory configuration contains decrypted values.
func (inst *instance) publicValues() map[string]any {
	if inst.config == nil {
		return nil
	}
	values := inst.config.all()
	if inst.configSchema != nil {
		inst.configSchema.stripSecrets(values)
	}
	return values
}

func (m *Manager) persistMeta(ctx context.Context, current *instance) error {
	m.mu.RLock()
	inst := *current
	m.mu.RUnlock()
	st := m.platformStore()
	if st == nil || inst.info.Name == "" {
		return nil
	}
	if inst.config != nil && inst.config.uncertain.Load() {
		return st.UpdatePluginState(ctx, inst.info.Name, inst.state, inst.lastErr)
	}
	// Never rebuild a stored row from a failed startup's empty defaults.
	// On first discovery we still need a row for the config repair form.
	if inst.loadFailed {
		// Without a validated manifest there is no repair form. Do not
		// create a synthetic manifest that could hide an older declaration.
		if inst.info.Version == "" {
			return st.UpdatePluginState(ctx, inst.info.Name, inst.state, inst.lastErr)
		}
		if _, ok, err := st.GetPluginMeta(ctx, inst.info.Name); err != nil {
			return err
		} else if ok {
			return st.UpdatePluginState(ctx, inst.info.Name, inst.state, inst.lastErr)
		}
	}
	var policies map[string]bool
	if inst.enabled && inst.rt != nil {
		policies = inst.rt.guardPolicies()
	} else if inst.loadFailed {
		// Only reached for a missing row. Persist the recovered scope so
		// this repair form cannot make an uncommitted permission list
		// look authoritative on the next boot.
		policies = inst.guardPolicies
	}
	manifest, err := json.Marshal(storedManifest{Manifest: inst.info.Manifest, GuardPolicies: policies, TreeSHA: inst.treeSHA})
	if err != nil {
		return err
	}
	var cfg []byte
	if values := inst.publicValues(); values != nil {
		cfg, _ = json.Marshal(values)
	}
	state := inst.state
	if inst.enabled {
		state = "enabled"
	}
	source := inst.source
	if source == "" {
		source = "manual"
	}
	return st.UpsertPluginMeta(ctx, PluginMetaRecord{
		Name: inst.info.Name, Version: inst.info.Version, HookAPI: inst.info.HookAPI,
		Runtime: inst.info.Runtime, Manifest: manifest, Config: cfg,
		SchemaVersion: inst.info.configSchemaVersion(), Source: source,
		Trust: inst.trust, Signer: inst.signer, Checksum: inst.checksum,
		State: state, LastError: inst.lastErr, InstalledAt: inst.installedAt, UpdatedAt: inst.updatedAt,
	})
}

// Committed work keeps audit identity but is independent of HTTP cancellation.
// Shutdown cancels even a newly started recovery once its grace expires.
func (m *Manager) workContext(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), budget)
	stop := context.AfterFunc(m.workCtx, cancel)
	if m.workCtx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

// Called under the per-plugin change lock, including startup and retries
// of an already committed Enable/Disable.
func (m *Manager) syncInstance(parent context.Context, inst *instance) error {
	ctx, cancel := m.workContext(parent, 10*time.Second)
	defer cancel()
	return m.withActivation(ctx, func(ctx context.Context) error { return m.syncState(ctx, inst, false) })
}

func (m *Manager) withActivation(ctx context.Context, apply func(context.Context) error) error {
	if st := m.platformStore(); st != nil {
		return st.WithPluginActivation(ctx, apply)
	}
	return apply(ctx)
}

func (m *Manager) schemaVersion(ctx context.Context, info Info) (int, error) {
	st := m.platformStore()
	if st == nil {
		return 0, nil
	}
	latest, err := st.PluginMigrationLatest(ctx, info.Name)
	if err != nil {
		return 0, err
	}
	if to := info.configSchemaVersion(); latest > to {
		return 0, fmt.Errorf("plugin schema version %d is newer than manifest %d", latest, to)
	}
	return latest, nil
}

type activation struct {
	start         bool
	discovery     bool
	snapshot      []byte // public projection for a managed replacement or rollback
	persistEnable bool
	audit         bool
	restore       bool // re-open the previous version without replacing its SQL row
	swap          *swapIntent
}

// The change owner is the only writer of runtime pointers. Stop admission
// on all VMs first, then wait for each independently. In particular, hold
// neither Manager.mu nor a VM token while waiting for a nested guard.
func (m *Manager) quiesce(parent context.Context, name string) (func(), error) {
	m.mu.RLock()
	old := m.instances[name]
	m.mu.RUnlock()
	if old == nil || old.rt == nil {
		return func() {}, nil
	}
	vms := []*runtime{old.rt, old.jobRt, old.rt.guardVM}
	resume := func() {
		for _, rt := range vms {
			if rt != nil {
				rt.paused.Store(false)
			}
		}
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	for _, rt := range vms {
		if rt != nil {
			rt.paused.Store(true)
		}
	}
	for _, rt := range vms {
		if rt == nil {
			continue
		}
		select {
		case rt.busy <- struct{}{}:
			<-rt.busy
		case <-ctx.Done():
		}
		if err := ctx.Err(); err != nil {
			resume()
			return nil, err
		}
	}
	if old.jobRt != nil {
		select {
		case old.jobSem <- struct{}{}:
			<-old.jobSem
		case <-ctx.Done():
			resume()
			return nil, ctx.Err()
		}
	}
	return resume, nil
}

func (m *Manager) activate(parent context.Context, inst *instance, a activation) error {
	resume, err := m.quiesce(parent, inst.info.Name)
	if err != nil {
		return err
	}
	err = m.activateCandidate(parent, inst, a)
	if err != nil && !errors.Is(err, errSwapUncertain) {
		resume()
	}
	return err
}

// Lock metadata first, before any consistent read can establish an older
// InnoDB snapshot. The lock covers validation, all secret reads, possible
// imports, and the final metadata write. Never rely on a prior host's flags.
func (m *Manager) prepareActivation(ctx context.Context, inst *instance, a activation) error {
	st := m.platformStore()
	if st == nil {
		return nil
	}
	name := inst.info.Name
	meta, ok, err := st.GetPluginMeta(ctx, name)
	if err != nil {
		return err
	}
	if a.discovery || a.restore {
		enabled, err := m.readEnabledOption(ctx, name)
		if err != nil || enabled != a.start {
			return errors.Join(errSwapUncertain, errors.New("cannot confirm plugin enablement"), err)
		}
	}
	if a.restore {
		if !ok {
			return ErrDigestMismatch
		}
		if err := verifyRestore(meta, inst, a.start); err != nil {
			return err
		}
	} else if ok && a.swap == nil {
		inst.guardPolicies = committedPolicies(name, meta.Manifest)
		// A prior repair can have changed the declaration and the values.
		if err := m.flushStoredConfig(ctx, name, meta, inst.info.Config, false); err != nil {
			return err
		}
	}
	return m.configure(ctx, inst, a.snapshot)
}

// Build every VM inside the same transaction as migrations, job
// reconciliation and metadata. A unique decision also covers same-version
// reloads, where comparing the manifest or migration number is insufficient.
func (m *Manager) activateCandidate(parent context.Context, inst *instance, a activation) error {
	ctx, cancel := m.workContext(parent, 30*time.Second)
	defer cancel()
	decision, err := m.activationDecision(ctx, inst, a.swap)
	if err != nil {
		return err
	}
	ready := false
	err = m.withActivation(ctx, func(ctx context.Context) error {
		if err := m.prepareActivation(ctx, inst, a); err != nil {
			return err
		}
		latest, err := m.schemaVersion(ctx, inst.info)
		if err != nil {
			return err
		}
		if a.start {
			to := inst.info.configSchemaVersion()
			if to > 0 && m.platformStore() == nil {
				return ErrPluginNoStore
			}
			if a.restore && latest < to {
				return errors.New("previous plugin requires an unapplied migration")
			}
			if err := m.startInstance(ctx, inst); err != nil {
				return err
			}
			if a.restore && m.platformStore() != nil && !maps.Equal(inst.guardPolicies, inst.rt.guardPolicies()) {
				return errors.New("restored guard registrations differ from the committed policy")
			}
			if a.audit {
				m.audit(ctx, "plugin_loaded", map[string]any{"plugin": inst.info.Name, "version": inst.info.Version, "permissions": inst.info.Permissions})
			}
			if latest < to {
				if err := inst.rt.runMigrations(ctx, latest, to); err != nil {
					return fmt.Errorf("plugin migration %d->%d: %w", latest, to, err)
				}
				if err := m.platformStore().RecordPluginMigration(ctx, inst.info.Name, to); err != nil {
					return err
				}
			}
		}
		if !a.restore {
			if inst.config != nil && len(inst.config.importSecrets) != 0 {
				if err := m.writeSecrets(ctx, inst.info.Name, inst.config.importSecrets); err != nil {
					return err
				}
			}
			if err := m.syncState(ctx, inst, a.persistEnable); err != nil {
				return err
			}
		}
		if err := m.recordDecision(ctx, decision, inst.state); err != nil {
			return err
		}
		if a.start && !a.restore && decision != nil {
			// COMMIT can take effect before the caller learns its outcome.
			// Cover the gap even if the last generation registered nothing.
			m.mu.Lock()
			m.deciding[inst.info.Name] = decision
			m.mu.Unlock()
		}
		ready = true
		return nil
	})
	// An error after a successful callback can be a lost commit reply.
	// Never move files back before observing the durable decision.
	if err != nil && ready && decision != nil {
		check, done := m.workContext(parent, 5*time.Second)
		defer done()
		committed, readErr := m.swapCommitted(check, *decision)
		if readErr != nil {
			err = errors.Join(errSwapUncertain, err, readErr)
		} else if committed {
			err = nil
		}
	}
	if err == nil && !a.restore && inst.config != nil {
		inst.config.importSecrets = nil
	}
	if err != nil {
		if ready && !errors.Is(err, errSwapUncertain) {
			m.mu.Lock()
			delete(m.deciding, inst.info.Name)
			m.mu.Unlock()
		}
		closeRuntimes(inst.rt, inst.jobRt)
		inst.rt, inst.jobRt = nil, nil
		inst.enabled = false
		if a.swap == nil && decision != nil && decision.Tracked && (!ready || !errors.Is(err, errSwapUncertain)) {
			check, done := m.workContext(parent, 5*time.Second)
			defer done()
			_ = m.installTxStore().UpdateInstallTx(check, decision.ID, "failed", "")
		}
	}
	return err
}

func (m *Manager) syncState(ctx context.Context, inst *instance, enable bool) error {
	// Standalone reconciliation takes the same first lock as activation,
	// configuration saves and purge, before touching the queue.
	if err := m.persistMeta(ctx, inst); err != nil {
		return err
	}
	if m.cfg.Jobs != nil {
		if err := m.reconcileJobs(ctx, inst.info.Name, inst); err != nil {
			return fmt.Errorf("sync plugin jobs %s: %w", inst.info.Name, err)
		}
	}
	if enable {
		if err := m.setEnabledOption(ctx, inst.info.Name, true); err != nil {
			return err
		}
	}
	return nil
}

// Changes to one plugin run in order. The registry lock must stay free
// during filesystem/SQL calls and VM shutdown, including reentrant reads.
func (m *Manager) beginChange(ctx context.Context, name string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.ctx.Err() != nil {
			m.mu.Unlock()
			return nil, context.Canceled
		}
		pending := m.changing[name]
		if pending == nil {
			pending = make(chan struct{})
			m.changing[name] = pending
			readers := m.assetReaders[name]
			delete(m.assetReaders, name)
			m.mu.Unlock()
			if readers != nil {
				readers.Wait()
			}
			finish := func() {
				m.mu.Lock()
				delete(m.changing, name)
				close(pending)
				m.mu.Unlock()
			}
			if err := m.settleChange(ctx, name); err != nil {
				finish()
				return nil, err
			}
			return finish, nil
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-m.ctx.Done():
			return nil, m.ctx.Err()
		case <-pending:
		}
	}
}

// The prior owner has exited. Resolve any lost acknowledgement before
// even the first metadata read of the next change, including discovery.
func (m *Manager) settleChange(ctx context.Context, name string) error {
	m.mu.RLock()
	decision, inst, pending := m.deciding[name], m.instances[name], m.pendingImport[name]
	m.mu.RUnlock()
	if decision != nil {
		if _, err := m.swapCommitted(ctx, *decision); err != nil {
			return errors.Join(errSwapUncertain, err)
		}
		m.mu.Lock()
		delete(m.deciding, name)
		m.mu.Unlock()
	}
	if pending {
		// No usable schema was published. Wait for the prior writer to
		// release the row before looking up the historical declaration.
		if err := m.withActivation(ctx, func(tx context.Context) error {
			_, _, err := m.platformStore().GetPluginConfig(tx, name)
			return err
		}); err != nil {
			return err
		}
		m.mu.Lock()
		delete(m.pendingImport, name)
		m.mu.Unlock()
	}
	if inst != nil && inst.config != nil && inst.config.uncertain.Load() {
		return m.refreshConfig(ctx, inst)
	}
	return nil
}

// Enable validates, persists and starts a plugin.
func (m *Manager) Enable(ctx context.Context, name string) error {
	finish, err := m.beginChange(ctx, name)
	if err != nil {
		return err
	}
	defer finish()
	m.mu.RLock()
	inst, ok := m.instances[name]
	if !ok {
		m.mu.RUnlock()
		return ErrPluginNotFound
	}
	if inst.enabled {
		m.mu.RUnlock()
		return m.syncInstance(ctx, inst)
	}
	m.mu.RUnlock()
	info, err := loadManifest(filepath.Join(m.pluginDir(), name), name)
	if err != nil {
		return m.changeFailed(ctx, inst, "error", err)
	}
	next, prepErr := m.prepareInstance(ctx, name, info, nil)
	if prepErr != nil {
		return m.changeFailed(ctx, inst, "error", prepErr)
	}
	if m.platformStore() != nil {
		if err := m.activate(ctx, next, activation{start: true, persistEnable: true}); err != nil {
			return m.changeFailed(ctx, inst, "error", err)
		}
	} else {
		// State-only hosts have no atomic option/queue store. Keep a successful
		// enable visible so a queue failure can be retried in place.
		if next.info.configSchemaVersion() > 0 {
			return m.changeFailed(ctx, inst, "error", ErrPluginNoStore)
		}
		if err := m.startInstance(ctx, next); err != nil {
			return m.changeFailed(ctx, inst, "error", err)
		}
		if err := m.setEnabledOption(ctx, name, true); err != nil {
			closeRuntimes(next.rt, next.jobRt)
			return m.changeFailed(ctx, inst, "error", err)
		}
		err = m.syncInstance(ctx, next)
	}
	m.replaceInstance(name, next)
	m.audit(ctx, "plugin_enable", map[string]any{"plugin": name, "version": info.Version, "permissions": info.Permissions})
	return err
}

// Disable removes a plugin from dispatch and closes its VM.
func (m *Manager) Disable(ctx context.Context, name string) error {
	finish, err := m.beginChange(ctx, name)
	if err != nil {
		return err
	}
	defer finish()
	return m.disable(ctx, name)
}

// disable is also used by Uninstall, which already owns the change.
func (m *Manager) disable(ctx context.Context, name string) error {
	m.mu.RLock()
	inst, ok := m.instances[name]
	if !ok {
		m.mu.RUnlock()
		return ErrPluginNotFound
	}
	m.mu.RUnlock()
	if err := m.setEnabledOption(ctx, name, false); err != nil {
		return err
	}
	m.stopRuntime(name, false)
	err := m.syncInstance(ctx, inst)
	m.audit(ctx, "plugin_disable", map[string]any{"plugin": name, "version": inst.info.Version})
	return err
}

// Reload keeps the old VM paused through activation. Only a confirmed
// rollback permits it to serve against the old schema again.
func (m *Manager) Reload(ctx context.Context, name string) error {
	finish, err := m.beginChange(ctx, name)
	if err != nil {
		return err
	}
	defer finish()
	m.mu.RLock()
	old, ok := m.instances[name]
	if !ok {
		m.mu.RUnlock()
		return ErrPluginNotFound
	}
	m.mu.RUnlock()
	wasEnabled, err := m.enabledBeforeSwap(ctx, name)
	if err != nil {
		return err
	}
	info, err := loadManifest(filepath.Join(m.pluginDir(), name), name)
	if err != nil {
		return m.changeFailed(ctx, old, "degraded", err)
	}
	next, prepErr := m.prepareInstance(ctx, name, info, nil)
	if prepErr != nil {
		return m.changeFailed(ctx, old, "degraded", prepErr)
	}
	if err := m.activate(ctx, next, activation{start: wasEnabled}); err != nil {
		return m.changeFailed(ctx, old, "degraded", err)
	}
	m.replaceInstance(name, next)
	m.audit(ctx, "plugin_reload", map[string]any{"plugin": name, "version": info.Version})
	return nil
}

// Persist the instance still visible to dispatch, including its original
// version and configuration. Reload preserves the prior state (including
// disabled) and degrades health. Enable has no running fallback.
func (m *Manager) changeFailed(ctx context.Context, inst *instance, health string, err error) error {
	if errors.Is(err, errSwapUncertain) {
		// Keep SQL (including enabled state and queue) untouched. Discovery
		// can reconstruct the committed generation once the store is back.
		m.publishFailure(inst.info.Name, err, inst.enabled)
		return err
	}
	msg := err.Error()
	m.mu.Lock()
	if health == "error" {
		inst.state = "error"
	}
	inst.health = health
	inst.lastErr = msg
	inst.updatedAt = time.Now()
	m.mu.Unlock()
	return errors.Join(err, m.persistMeta(ctx, inst))
}

func closeRuntimes(rt, jobRt *runtime) {
	if jobRt != nil {
		jobRt.close()
	}
	if rt != nil {
		rt.close()
	}
}

// Reserve capacity before any durable change. Once SQL commits, publication
// under the per-plugin change lock cannot fail.
func (m *Manager) reserveInstance(name string) (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.instances[name] != nil {
		return func() {}, nil
	}
	if len(m.instances)+m.reserved >= maxPlugins {
		return nil, ErrInstallBlocked
	}
	m.reserved++
	return func() { m.mu.Lock(); m.reserved--; m.mu.Unlock() }, nil
}

func (m *Manager) replaceInstance(name string, next *instance) {
	next.script = nil
	// Candidate registrations are visible only after the activation
	// decision (including the persisted manifest) has been confirmed.
	if next.enabled && next.rt != nil {
		next.guardPolicies = next.rt.guardPolicies()
	} else if !next.loadFailed {
		next.guardPolicies = nil
	}
	m.mu.Lock()
	old := m.instances[name]
	if old != nil {
		next.installedAt = old.installedAt
		// Discovery can publish an error in place of the instance that
		// owned an interrupted legacy import. Keep its read barrier alive.
		if old.config != nil && old.config.uncertain.Load() {
			m.pendingImport[name] = true
		}
	} else {
		if next.installedAt.IsZero() {
			next.installedAt = time.Now()
		}
		m.order = append(m.order, name)
		sort.Strings(m.order)
	}
	next.updatedAt = time.Now()
	m.instances[name] = next
	if !next.loadFailed {
		delete(m.deciding, name)
	}
	m.refreshHostInfoLocked()
	m.mu.Unlock()
	if old != nil {
		closeRuntimes(old.rt, old.jobRt)
	}
}

// Close stops the event worker and releases every VM.
func (m *Manager) Close() error {
	return m.Shutdown(context.Background())
}

// Shutdown stops admission immediately. At grace expiry, cancel outstanding
// step/activation I/O and interrupt step JS. Always join before closing SQL.
func (m *Manager) Shutdown(grace context.Context) error {
	stop := context.AfterFunc(grace, m.cancelWork)
	defer stop()
	m.closeOnce.Do(func() {
		defer m.cancelWork()
		// Serialize the last hook admission with the start of Wait.
		m.mu.Lock()
		m.cancel()
		m.mu.Unlock()
		m.workers.Wait()
		// No new changes are admitted after cancellation. Let current swaps
		// finish so none can publish a live VM after the final snapshot.
		m.mu.RLock()
		pending := make([]chan struct{}, 0, len(m.changing))
		for _, ch := range m.changing {
			pending = append(pending, ch)
		}
		m.mu.RUnlock()
		for _, ch := range pending {
			<-ch
		}
		if m.limits != nil {
			m.limits.close()
		}
		var retired []*runtime
		m.mu.Lock()
		for _, inst := range m.instances {
			if inst.rt != nil {
				retired = append(retired, inst.rt)
				inst.rt = nil
			}
			if inst.jobRt != nil {
				retired = append(retired, inst.jobRt)
				inst.jobRt = nil
			}
		}
		m.mu.Unlock()
		for _, rt := range retired {
			rt.close()
		}
	})
	return nil
}

// eventWorker drains the bounded event queue off the request path.
func (m *Manager) eventWorker() {
	for {
		select {
		case <-m.ctx.Done():
			return
		case item := <-m.events:
			if m.ctx.Err() != nil {
				return
			}
			m.dispatchEvent(item)
		}
	}
}

func (m *Manager) emit(kind int, payload any) {
	select {
	case m.events <- eventItem{kind, payload}:
	default:
		// queue saturated: drop rather than block the request path
	}
}

func (m *Manager) dispatchEvent(item eventItem) {
	ctx := m.ctx
	m.mu.RLock()
	// Host hooks are append-only. Capture their slice headers with the VM
	// targets, then invoke both sets after releasing the registry lock.
	extra := m.extra
	type target struct {
		fn func(context.Context) error
	}
	var targets []target
	for _, name := range m.order {
		inst := m.instances[name]
		if !inst.enabled || inst.rt == nil {
			continue
		}
		rt := inst.rt
		switch item.kind {
		case eventUpload:
			e := item.payload.(TextureUploadedEvent)
			for _, h := range rt.hooks.upload {
				h := h
				targets = append(targets, target{func(context.Context) error { return h.fn(ctx, e) }})
			}
		case eventLifecycle:
			e := item.payload.(UserLifecycleEvent)
			for _, h := range rt.hooks.lifecycle {
				h := h
				targets = append(targets, target{func(context.Context) error { return h.fn(ctx, e) }})
			}
		case eventAuth:
			e := item.payload.(AuthPhaseEvent)
			for _, h := range rt.hooks.auth {
				h := h
				targets = append(targets, target{func(context.Context) error { return h.fn(ctx, e) }})
			}
		case eventGeneric:
			e := item.payload.(EventPayload)
			for _, h := range rt.hooks.events[e.Kind] {
				h := h
				targets = append(targets, target{func(context.Context) error { return h.fn(ctx, e) }})
			}
		}
	}
	m.mu.RUnlock()
	switch item.kind {
	case eventUpload:
		e := item.payload.(TextureUploadedEvent)
		for _, h := range extra.upload {
			m.runGuarded(ctx, h.timeout, func(inner context.Context) error { return h.fn(inner, e) })
		}
	case eventLifecycle:
		e := item.payload.(UserLifecycleEvent)
		for _, h := range extra.lifecycle {
			m.runGuarded(ctx, h.timeout, func(inner context.Context) error { return h.fn(inner, e) })
		}
	case eventAuth:
		e := item.payload.(AuthPhaseEvent)
		for _, h := range extra.auth {
			m.runGuarded(ctx, h.timeout, func(inner context.Context) error { return h.fn(inner, e) })
		}
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		_ = t.fn(ctx) // JS hooks self-timeout inside the VM
	}
}

// The dispatcher stops waiting at timeout. Shutdown still owns the
// callback through cancellation and any subsequent resource cleanup.
func (m *Manager) runGuarded(ctx context.Context, d time.Duration, fn func(context.Context) error) bool {
	m.mu.Lock()
	if ctx.Err() != nil || m.ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	done := make(chan struct{})
	m.workers.Go(func() {
		defer close(done)
		_ = fn(ctx)
	})
	m.mu.Unlock()
	select {
	case <-done:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// ProfileFilter chains host-level then plugin profile filters (name order).
// Failures are fail-open: the payload simply keeps its prior value.
func (m *Manager) ProfileFilter(ctx context.Context, p *UserProfileFilter) {
	m.mu.RLock()
	extra := append([]timed[profileHookFn](nil), m.extra.profile...)
	var pluginFns []profileHookFn
	for _, name := range m.order {
		inst := m.instances[name]
		if inst.enabled && inst.rt != nil {
			for _, h := range inst.rt.hooks.profile {
				pluginFns = append(pluginFns, h.fn)
			}
		}
	}
	m.mu.RUnlock()

	for _, h := range extra {
		// A Go hook cannot be forcibly stopped. Only publish completed edits.
		candidate := *p
		candidate.TexturesURL = maps.Clone(p.TexturesURL)
		if m.runGuarded(ctx, h.timeout, func(inner context.Context) error { return h.fn(inner, &candidate) }) {
			*p = candidate
		}
	}
	for _, fn := range pluginFns {
		_ = fn(ctx, p)
	}
}

// TextureURL applies URL filters and returns the (possibly rewritten) URL.
func (m *Manager) TextureURL(ctx context.Context, hash, base, typ string) string {
	f := TextureURLFilter{Hash: hash, URL: base, Type: typ}
	m.mu.RLock()
	extra := append([]timed[textureHookFn](nil), m.extra.texture...)
	var pluginFns []textureHookFn
	for _, name := range m.order {
		inst := m.instances[name]
		if inst.enabled && inst.rt != nil {
			for _, h := range inst.rt.hooks.texture {
				pluginFns = append(pluginFns, h.fn)
			}
		}
	}
	m.mu.RUnlock()

	for _, h := range extra {
		candidate := f
		if m.runGuarded(ctx, h.timeout, func(inner context.Context) error { return h.fn(inner, &candidate) }) {
			f = candidate
		}
	}
	for _, fn := range pluginFns {
		_ = fn(ctx, &f)
	}
	return f.URL
}

// Emit* enqueue fire-and-forget events; they never block the request path.
func (m *Manager) EmitTextureUploaded(_ context.Context, e TextureUploadedEvent) {
	m.emit(eventUpload, e)
}

func (m *Manager) EmitUserLifecycle(_ context.Context, e UserLifecycleEvent) {
	m.emit(eventLifecycle, e)
}

func (m *Manager) EmitAuthPhase(_ context.Context, e AuthPhaseEvent) {
	m.emit(eventAuth, e)
}

// UploadMax returns the configured admin bundle size cap.
func (m *Manager) UploadMax() int64 {
	if m.cfg.UploadMax > 0 {
		return m.cfg.UploadMax
	}
	return 64 << 20
}
