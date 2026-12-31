//go:build integration

package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
)

// The same clock tick and same value force the zero-changed-rows case on
// MySQL/MariaDB. The missing row must instead abort the enclosing write.
func TestIntegrationConfigRequiresMeta(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	s.now = func() time.Time { return now }
	const name = "config-commit"
	raw := []byte(`{"label":"same"}`)
	err := s.DBX().InTransaction(ctx, func(ctx context.Context) error {
		if err := s.SetPluginSecret(ctx, name, "token", PluginSecret{Ciphertext: []byte("fixture"), Nonce: []byte("fixture")}); err != nil {
			return err
		}
		return s.SetPluginConfig(ctx, name, raw)
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatal("expected metadata failure", err)
	}
	if _, err := s.GetPluginSecret(ctx, name, "token"); !errors.Is(err, ErrNotFound) {
		t.Fatal("orphan secret", err)
	}
	if err := s.UpsertPluginMeta(ctx, PluginMeta{Name: name, Version: "1.0.0", Config: raw}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.DBX().InTransaction(ctx, func(ctx context.Context) error {
			return s.SetPluginConfig(ctx, name, raw)
		}); err != nil {
			t.Fatal("unchanged configuration", err)
		}
	}
}

func TestIntegrationLockedPlayerLimit(t *testing.T) {
	s := openTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	uid := seedUser(t, s)
	gate, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := gate.ExecContext(ctx, "UPDATE users SET player_limit=1 WHERE id=?", uid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, name := range []string{"First", "Second"} {
		go func() {
			_, _, err := s.CreatePlayer(ctx, uid, name)
			done <- err
		}()
	}
	waitIdentityWriter(t, ctx, s, done, 3)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	a, b := <-done, <-done
	if b == nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrPlayerLimit) {
		t.Fatal(a, b)
	}
	rows, err := s.PlayersByUID(ctx, uid)
	if err != nil || len(rows) != 1 || rows[0].UUID == "" {
		t.Fatal(rows, err)
	}
}

func TestIntegrationRenameAfterRemap(t *testing.T) {
	s := openTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	uid := seedUser(t, s)
	pid, old, err := s.CreatePlayer(ctx, uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Repeat("e", 32)
	// Simulate a legacy mapping writer that does not lock the player.
	// READ COMMITTED must observe its change or retry the lock sequence.
	gate, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := gate.ExecContext(ctx, "UPDATE uuid_map SET uuid=? WHERE uuid=?", next, old); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	var result PlayerRename
	go func() {
		var err error
		result, err = s.RenameOwnedPlayerReturningProfile(ctx, pid, uid, "Before", "After")
		done <- err
	}()
	waitIdentityWriter(t, ctx, s, done, 2)
	if s.Engine() != dialect.SQLite {
		waitPlayerLocked(t, ctx, s, pid, done)
	}
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || result.PreviousName != "Before" || result.Player.UUID != next || result.Player.Name != "After" {
		t.Fatal(result, err)
	}
}
