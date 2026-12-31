package union

import (
	"context"
	"errors"
	"fmt"
	mrand "math/rand"
	"sync"
	"sync/atomic"
	"time"

	"skin-nexus/server/internal/ygg"
)

// UnionSigner is the hub-distributed texture signing key (analysis/
// yggdrasil-connect.md §4.2 "GET /privatekey" + §7.1-5). It implements
// ygg.Signer so the yggdrasil surface can swap LocalSigner for it without
// touching the compatibility layer.
//
// Dual state:
//
//	union-managed  a hub-issued key is active (Mode() == ModeUnionManaged)
//	local          no hub key yet: delegate to the injected fallback signer
//
// Rotation policy (task H2): poll GET /privatekey on a 10-15 minute base
// interval plus jitter; switch only when the key fingerprint actually
// changes; after a switch every new signature uses the new key only (old
// signatures stay valid, no re-signing). More than 3 switches in one day is
// treated as an anomaly: automatic rotation suspends and an audit alert is
// emitted until an operator calls ResumeRotation.
type UnionSigner struct {
	out      *Outbound
	fallback ygg.Signer
	audit    AuditFunc
	now      func() time.Time
	enabled  bool

	// OnKeyPersist, when set (boot wiring in cmd/skin-nexus, before the first
	// key lands), receives every accepted key as its raw PEM plus the hub
	// version string so the caller can persist it across restarts. A nil
	// callback keeps the old in-memory-only behavior; a callback error is
	// audited ("union.signer.key.persist_failed") and surfaced to the caller
	// while the key stays active. RestoreKey installs such a persisted key
	// WITHOUT firing this callback.
	OnKeyPersist func(pem, version string) error

	cur     atomic.Pointer[signingKey] // nil => fallback mode; lock-free reads
	hubMode atomic.Bool                // hot toggle: false = ignore hub keys (union_enabled)

	mu          sync.Mutex
	loops       sync.WaitGroup
	stopped     bool
	publishing  chan struct{} // keep installs and persistence ordered without blocking status readers
	fetchID     atomic.Uint64 // hub version strings are opaque, order by request generation
	accepted    uint64        // newest accepted fetch or manual publication, guarded by publishing
	pendingPEM  string        // protected by publishing, only while persistence is outstanding
	loopRunning bool
	suspended   bool
	day         time.Time // UTC day bucket of the change counter
	changes     int
	rotCtx      context.Context
	rotBase     time.Duration
}

// signingKey is one immutable key state; swaps are atomic.
type signingKey struct {
	signer  *ygg.LocalSigner
	version string
}

// Mode() values for the admin panel.
const (
	ModeDisabled      = "disabled"
	ModeLocalFallback = "local"
	ModeUnionManaged  = "union-managed"
)

// Rotation tuning. Vars (not consts) so tests can drive the loop fast; the
// defaults are the approved policy window (task H2: 10-15min + jitter).
var (
	rotationIntervalMin = 10 * time.Minute
	rotationIntervalMax = 15 * time.Minute
	rotationJitterMax   = 90 * time.Second
)

// maxKeyChangesPerDay is the automatic-rotation anomaly budget
// ("日变更 > 3 次 → 停自动轮换").
const maxKeyChangesPerDay = 3

// Compile-time interface check.
var _ ygg.Signer = (*UnionSigner)(nil)

// NewUnionSigner builds the dual-state signer. fallback may be nil (then a
// missing hub key is a hard error at signing time). out may be nil: rotation
// then reports ErrNotConfigured while SetKey keeps working.
func NewUnionSigner(cfg Config, out *Outbound, fallback ygg.Signer, audit AuditFunc) *UnionSigner {
	s := &UnionSigner{
		publishing: make(chan struct{}, 1),
		out:        out,
		fallback:   fallback,
		audit:      audit,
		now:        time.Now,
		enabled:    cfg.Enabled,
	}
	s.hubMode.Store(true) // hub keys allowed until told otherwise
	return s
}

// Enabled reports whether the signer does real work (nil-safe).
func (s *UnionSigner) Enabled() bool { return s != nil && s.enabled }

// SetHubMode hot-toggles the key source (union_enabled option, 2026-10-24
// 拍板「热切换」): false = sign ONLY with the local fallback key even when a
// hub key has landed (trust statement: off means the shared network key is
// not in use); true = hub key when present. Constructor semantics are
// untouched — an Enabled()==false signer still refuses everything.
func (s *UnionSigner) SetHubMode(on bool) {
	if s != nil {
		s.hubMode.Store(on)
	}
}

// hubKey reports whether hub-distributed keys may be used right now.
func (s *UnionSigner) hubKey() *signingKey {
	if s == nil || !s.hubMode.Load() {
		return nil
	}
	return s.cur.Load()
}

// Mode reports the active key source for the admin panel.
func (s *UnionSigner) Mode() string {
	if !s.Enabled() {
		return ModeDisabled
	}
	if s.hubKey() != nil {
		return ModeUnionManaged
	}
	return ModeLocalFallback
}

// PrivateKeyVersion reports the hub-issued key version ("0"/empty when none).
func (s *UnionSigner) PrivateKeyVersion() string {
	if s == nil {
		return ""
	}
	if k := s.hubKey(); k != nil {
		return k.version
	}
	return ""
}

// SignValue signs a textures property value (SHA1withRSA, base64) exactly
// like LocalSigner — the algorithm is fixed by the Yggdrasil compatibility
// surface (§7.1-5); only the key source differs.
func (s *UnionSigner) SignValue(value string) (string, error) {
	if !s.Enabled() {
		return "", ErrDisabled
	}
	if k := s.hubKey(); k != nil { // one-way switch: new signatures use the new key
		return k.signer.SignValue(value)
	}
	if s.fallback != nil {
		return s.fallback.SignValue(value)
	}
	return "", ErrNoSigningKey
}

// PublicKeyPEM returns the X.509 SubjectPublicKeyInfo PEM of the active key.
func (s *UnionSigner) PublicKeyPEM() string {
	if !s.Enabled() {
		return ""
	}
	if k := s.hubKey(); k != nil {
		return k.signer.PublicKeyPEM()
	}
	if s.fallback != nil {
		return s.fallback.PublicKeyPEM()
	}
	return ""
}

// KeyFingerprint identifies the active key (same SHA256-prefix format as
// internal/ygg so panel/audit output is comparable across signers).
func (s *UnionSigner) KeyFingerprint() string {
	if !s.Enabled() {
		return ""
	}
	if k := s.hubKey(); k != nil {
		return k.signer.KeyFingerprint()
	}
	if s.fallback != nil {
		return s.fallback.KeyFingerprint()
	}
	return ""
}

// SetKey installs a hub-issued (or operator-supplied) key manually. The key
// may be PKCS#8 or PKCS#1 PEM. Manual switches do not consume the automatic
// rotation budget — an operator acting deliberately is the human review the
// suspension asks for — but they do not lift a suspension either; call
// ResumeRotation to re-arm polling. The landed key is handed to OnKeyPersist
// (restart continuity); a persistence failure is audited and returned while
// the key stays active.
func (s *UnionSigner) SetKey(pemStr, version string) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	s.publishing <- struct{}{}
	defer func() { <-s.publishing }()
	sk, err := s.installKey(pemStr, version)
	if err != nil {
		return err
	}
	s.audit.call("union.signer.key.set", map[string]any{"version": version, "fingerprint": sk.signer.KeyFingerprint()})
	return s.persistKey(pemStr, version)
}

// RestoreKey reinstalls a key previously persisted via OnKeyPersist — called
// at boot BEFORE serving so a restart never falls back to the local key while
// waiting for the first rotation. Same acceptance rules as SetKey (PKCS#8 or
// PKCS#1 PEM), but it never re-persists the values it was restored from and
// never consumes rotation budget; the distinct audit event keeps restarts
// distinguishable from live key changes.
func (s *UnionSigner) RestoreKey(pemStr, version string) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	s.publishing <- struct{}{}
	defer func() { <-s.publishing }()
	sk, err := s.installKey(pemStr, version)
	if err != nil {
		return err
	}
	s.pendingPEM = ""
	s.audit.call("union.signer.key.restored", map[string]any{"version": version, "fingerprint": sk.signer.KeyFingerprint()})
	return nil
}

// installKey parses one key document and atomically activates it.
func (s *UnionSigner) installKey(pemStr, version string) (*signingKey, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	key, err := parsePrivateKeyPEM(pemStr)
	if err != nil {
		return nil, fmt.Errorf("union: signing key: %w", err)
	}
	signer, err := ygg.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	sk := &signingKey{signer: signer, version: version}
	s.accepted = s.fetchID.Add(1)
	s.cur.Store(sk)
	return sk, nil
}

// persistKey hands a landed key to OnKeyPersist (nil = in-memory only). The
// failure is audited here so it is never silent even when the caller drops
// the returned error.
func (s *UnionSigner) persistKey(pemStr, version string) error {
	s.pendingPEM = ""
	if s.OnKeyPersist == nil {
		return nil
	}
	if err := s.OnKeyPersist(pemStr, version); err != nil {
		s.pendingPEM = pemStr
		s.audit.call("union.signer.key.persist_failed", map[string]any{"version": version, "error": err.Error()})
		return fmt.Errorf("union: persist signing key: %w", err)
	}
	return nil
}

// RotationSuspended reports whether automatic rotation is halted (panel).
func (s *UnionSigner) RotationSuspended() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suspended
}

// StartRotation launches the polling loop. intervalBase must sit inside the
// approved 10-15 minute window (task H2). Idempotence: a second call while
// running is refused.
func (s *UnionSigner) StartRotation(ctx context.Context, intervalBase time.Duration) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	if intervalBase < rotationIntervalMin || intervalBase > rotationIntervalMax {
		return fmt.Errorf("union: rotation interval %s outside [%s,%s]",
			intervalBase, rotationIntervalMin, rotationIntervalMax)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || ctx.Err() != nil {
		return context.Canceled
	}
	if s.loopRunning {
		return errors.New("union: rotation loop already running")
	}
	s.rotCtx, s.rotBase = ctx, intervalBase
	s.loopRunning = true
	s.loops.Go(func() { s.rotationLoop(ctx, intervalBase) })
	return nil
}

// ResumeRotation lifts a suspension after human review and re-arms the
// polling loop when one is configured and its context is still alive.
func (s *UnionSigner) ResumeRotation() error {
	if !s.Enabled() {
		return ErrDisabled
	}
	s.mu.Lock()
	if !s.suspended {
		s.mu.Unlock()
		return nil
	}
	s.suspended = false
	s.changes = 0
	s.resumeLoopLocked()
	s.mu.Unlock()
	s.audit.call("union.signer.rotation.resumed", nil)
	return nil
}

// WaitRotation is called after cancelling the process context.
func (s *UnionSigner) WaitRotation() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.loops.Wait()
}

func (s *UnionSigner) resumeLoopLocked() {
	ctx, base := s.rotCtx, s.rotBase
	if s.loopRunning || s.stopped || s.suspended || !s.Enabled() || !s.hubMode.Load() || ctx == nil || ctx.Err() != nil || base <= 0 {
		return
	}
	s.loopRunning = true
	s.loops.Go(func() { s.rotationLoop(ctx, base) })
}

func (s *UnionSigner) finishRotation(reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loopRunning = false
	// A hot enable or a resume may have seen the outgoing loop as running.
	// Recheck intent under the same lock that admits its successor.
	if errors.Is(reason, ErrDisabled) || errors.Is(reason, ErrRotationSuspended) {
		s.resumeLoopLocked()
	}
}

// rotationLoop polls with jitter until the context ends or rotation suspends.
func (s *UnionSigner) rotationLoop(ctx context.Context, base time.Duration) {
	var reason error
	defer func() { s.finishRotation(reason) }()
	for {
		wait := base
		if rotationJitterMax > 0 {
			wait += time.Duration(mrand.Int63n(int64(rotationJitterMax)))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if _, err := s.rotateOnce(ctx); err != nil {
			if errors.Is(err, ErrRotationSuspended) || errors.Is(err, ErrDisabled) || errors.Is(err, ErrNotConfigured) {
				reason = err
				return
			}
			s.audit.call("union.signer.rotation.error", map[string]any{"error": err.Error()})
		}
	}
}

// rotateOnce performs one poll/compare/switch cycle (also the unit under
// test). Reports whether the key changed.
func (s *UnionSigner) rotateOnce(ctx context.Context) (bool, error) {
	if !s.Enabled() {
		return false, ErrDisabled
	}
	if !s.hubMode.Load() {
		// hot-off (union_enabled): no hub traffic, no hub keys — same
		// "needs human action" halt the loop applies to ErrDisabled, and
		// setEnabled(true) restarts the loop.
		return false, ErrDisabled
	}
	s.mu.Lock()
	suspended := s.suspended
	s.mu.Unlock()
	if suspended {
		return false, ErrRotationSuspended
	}
	if s.out == nil {
		return false, ErrNotConfigured
	}
	update, err := s.fetchKey(ctx, s.out)
	if err != nil {
		return false, err
	}
	return s.publishFetched(ctx, update, true)
}

type fetchedKey struct {
	*PrivateKeyDoc
	generation uint64
}

// Inbound refreshes and polls share the same generation counter. Network
// I/O stays outside the publication lock so a slow response cannot stall a
// newer update or a manual key change.
func (s *UnionSigner) fetchKey(ctx context.Context, out *Outbound) (fetchedKey, error) {
	id := s.fetchID.Add(1)
	doc, err := out.Privatekey(ctx)
	return fetchedKey{doc, id}, err
}

func (s *UnionSigner) publishFetched(ctx context.Context, doc fetchedKey, automatic bool) (bool, error) {
	if !s.Enabled() {
		return false, ErrDisabled
	}
	key, err := parsePrivateKeyPEM(doc.PrivateKey)
	if err != nil {
		return false, fmt.Errorf("union: hub private key rejected: %w", err)
	}
	signer, err := ygg.NewSignerFromKey(key)
	if err != nil {
		return false, err
	}
	fp := signer.KeyFingerprint()
	select {
	case s.publishing <- struct{}{}:
		defer func() { <-s.publishing }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if !s.hubMode.Load() {
		return false, ErrDisabled
	}
	if doc.generation <= s.accepted {
		return false, nil
	}
	if !automatic {
		// Hub notifications, like SetKey, do not consume the polling budget.
		s.accepted = doc.generation
		s.cur.Store(&signingKey{signer: signer, version: doc.PrivateKeyVersion})
		s.audit.call("union.signer.key.set", map[string]any{"version": doc.PrivateKeyVersion, "fingerprint": fp})
		if err := s.persistKey(doc.PrivateKey, doc.PrivateKeyVersion); err != nil {
			return true, err
		}
		s.audit.call("union.updateprivatekey.updated", map[string]any{"version": doc.PrivateKeyVersion, "fingerprint": fp})
		return true, nil
	}
	if cur := s.cur.Load(); cur != nil && cur.signer.KeyFingerprint() == fp {
		s.accepted = doc.generation
		// The active generation, including its original version, is still
		// authoritative. A retry is not a rotation and costs no change budget.
		if s.pendingPEM != "" {
			return false, s.persistKey(s.pendingPEM, cur.version)
		}
		return false, nil // switch only on fingerprint difference
	}
	now := s.now()
	s.mu.Lock()
	if s.suspended {
		s.mu.Unlock()
		return false, ErrRotationSuspended
	}
	if s.changesTodayLocked(now) >= maxKeyChangesPerDay {
		s.suspended = true
		changes := s.changes
		s.mu.Unlock()
		s.audit.call("union.signer.rotation.suspended", map[string]any{
			"reason":   "daily_change_budget_exceeded",
			"changes":  changes,
			"limit":    maxKeyChangesPerDay,
			"previous": s.KeyFingerprint(),
			"incoming": fp,
		})
		return false, ErrRotationSuspended
	}
	s.changes++
	changes := s.changes
	s.mu.Unlock()
	s.accepted = doc.generation
	s.cur.Store(&signingKey{signer: signer, version: doc.PrivateKeyVersion})
	s.audit.call("union.signer.rotation.switched", map[string]any{
		"version":     doc.PrivateKeyVersion,
		"fingerprint": fp,
		"changes":     changes,
	})
	// Restart continuity: a rotation-landed key must survive a restart just
	// like a SetKey-landed one. A persist failure keeps the switch (the old
	// key is already retired) and is surfaced to the loop for auditing.
	if err := s.persistKey(doc.PrivateKey, doc.PrivateKeyVersion); err != nil {
		return true, err
	}
	return true, nil
}

// ForceRotation runs one rotation pass on demand (B5.3 admin "更新密钥对"
// button). Same budget/suspension rules as the loop — this only makes the
// trigger operator-initiated instead of timer-driven. Wire untouched.
func (s *UnionSigner) ForceRotation(ctx context.Context) (bool, error) {
	return s.rotateOnce(ctx)
}

// changesTodayLocked resets the day bucket when the UTC day rolled over and
// returns the current change count. Caller holds s.mu.
func (s *UnionSigner) changesTodayLocked(now time.Time) int {
	day := now.UTC().Truncate(24 * time.Hour)
	if !day.Equal(s.day) {
		s.day = day
		s.changes = 0
	}
	return s.changes
}
