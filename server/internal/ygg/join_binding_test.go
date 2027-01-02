package ygg

import (
	"context"
	"testing"
	"time"
)

const (
	bindingUUIDSteve = "11111111111111111111111111111111"
	bindingUUIDAlex  = "22222222222222222222222222222222"
)

func newJoinBindingFixture(t *testing.T) (*Service, *memStore, Player, Player) {
	t.Helper()
	f := newTTLFixture(t)
	u := User{ID: 1, Nickname: "steve", EmailVerified: true, CanJoinServer: true}
	f.st.byID[1] = u
	f.st.users["steve"] = u
	p1 := Player{ID: 10, UID: 1, Name: "Steve", UUID: bindingUUIDSteve}
	p2 := Player{ID: 11, UID: 1, Name: "Alex", UUID: bindingUUIDAlex}
	f.st.players["Steve"] = p1
	f.st.players["Alex"] = p2
	f.st.byUUID[bindingUUIDSteve] = p1
	f.st.byUUID[bindingUUIDAlex] = p2
	return f.svc, f.st, p1, p2
}

func seedBindingToken(st *memStore, key string, now time.Time, selectedPID int64) {
	st.tokens[key] = Token{
		AccessToken: key, ClientToken: "ct", UserID: 1, SelectedPID: selectedPID,
		CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour),
	}
}

// #19: every Yggdrasil token must be bound to a profile before join, including
// legacy tokens from a multi-profile authenticate.
func TestJoinRequiresBoundSelectedProfile(t *testing.T) {
	svc, st, p1, p2 := newJoinBindingFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	seedBindingToken(st, "unbound", now, 0)
	if err := svc.Join(ctx, "unbound", p1.UUID, "srv", "127.0.0.1"); err != ErrPlayerMismatch {
		t.Fatalf("unbound token join = %v, want player mismatch", err)
	}
	if len(st.joins) != 0 {
		t.Fatalf("unbound token saved %d join sessions", len(st.joins))
	}

	seedBindingToken(st, "bound-alex", now, p2.ID)
	if err := svc.Join(ctx, "bound-alex", p1.UUID, "srv", "127.0.0.1"); err != ErrPlayerMismatch {
		t.Fatalf("bound token joining another owned profile = %v, want player mismatch", err)
	}
	if err := svc.Join(ctx, "bound-alex", p2.UUID, "srv", "127.0.0.1"); err != nil {
		t.Fatalf("bound token joining its profile: %v", err)
	}
	if len(st.joins) != 1 || st.joins[0].UUID != p2.UUID {
		t.Fatalf("unexpected join sessions: %+v", st.joins)
	}
}

// #23: a bound legacy access token may renew itself, but selecting another
// owned profile on refresh must be rejected without burning the old token.
func TestRefreshCannotRebindBoundToken(t *testing.T) {
	svc, st, p1, p2 := newJoinBindingFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	seedBindingToken(st, "bound", now, p1.ID)

	if _, _, err := svc.Refresh(ctx, "bound", "ct", p2.ID); err != ErrPlayerMismatch {
		t.Fatalf("refresh bound token to another owned profile = %v, want player mismatch", err)
	}
	if st.tokens["bound"].Invalidated {
		t.Fatal("rejected reselect burned the old refresh token")
	}
	if len(st.tokens) != 1 {
		t.Fatalf("rejected reselect minted a token: %d live", len(st.tokens))
	}

	// Repeating the same selection is idempotent and allowed.
	tok, _, err := svc.Refresh(ctx, "bound", "ct", p1.ID)
	if err != nil {
		t.Fatalf("refresh with same selection: %v", err)
	}
	if tok.SelectedPID != p1.ID {
		t.Fatalf("refreshed SelectedPID = %d, want %d", tok.SelectedPID, p1.ID)
	}
	if !st.tokens["bound"].Invalidated {
		t.Fatal("successful refresh did not invalidate the old token")
	}

	// Omitting selectedProfile keeps the existing binding.
	seedBindingToken(st, "keep", now, p2.ID)
	tok2, _, err := svc.Refresh(ctx, "keep", "ct", 0)
	if err != nil {
		t.Fatalf("refresh keeping binding: %v", err)
	}
	if tok2.SelectedPID != p2.ID {
		t.Fatalf("refresh without selection lost binding: got %d want %d", tok2.SelectedPID, p2.ID)
	}

	// An unbound token (multi-profile login) may select one owned profile once.
	seedBindingToken(st, "fresh", now, 0)
	tok3, _, err := svc.Refresh(ctx, "fresh", "ct", p2.ID)
	if err != nil {
		t.Fatalf("refresh unbound token with selection: %v", err)
	}
	if tok3.SelectedPID != p2.ID {
		t.Fatalf("fresh bind SelectedPID = %d, want %d", tok3.SelectedPID, p2.ID)
	}
}
