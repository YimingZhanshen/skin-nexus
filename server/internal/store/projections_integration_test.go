//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/ygg"
)

func TestIntegrationSlotAndDeleteInterleaving(t *testing.T) {
	checkSlotAndDelete(t, openTestStore(t))
}

func TestIntegrationProfilesJoinsAndCards(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	uid := seedUser(t, s)
	_, uuid, err := s.CreatePlayer(ctx, uid, "Projection")
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := s.LookupProfiles(ctx, []string{"PROJECTION", "missing", "projection"})
	if err != nil || len(profiles) != 2 || profiles[0].UUID != uuid || profiles[1].UUID != uuid {
		t.Fatal(profiles, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, server := range []string{"srv", "SRV"} {
		if err := s.SaveJoin(ctx, ygg.JoinSession{UUID: uuid, ServerID: server, ServerIP: "2001:db8::1", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := s.MatchLiveJoin(ctx, uuid, "srv", now, func(ip string) bool { return ip == "2001:db8::1" })
	if err != nil || j.ServerID != "srv" {
		t.Fatal(j, err)
	}
	id, err := s.AddTexture(ctx, uid, "skin", hashOf("ab"), "default", TextureMeta{Description: "public", DetailMD: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTexturePrivate(ctx, uid, "skin", hashOf("bc"), "default", TextureMeta{}); err != nil {
		t.Fatal(err)
	}
	if cards, err := s.FeaturedCards(ctx); err != nil || len(cards) != 1 || cards[0].TID != id {
		t.Fatal(cards, err)
	}
	if rows, n, err := s.SkinlibList(ctx, SkinlibOpts{CardsOnly: true, PublicOnly: true, Keyword: "public"}); err != nil || len(rows) != 1 || n != 1 || rows[0].DetailMD != "" {
		t.Fatal(rows, n, err)
	}
}

func TestIntegrationReferenceDeletionOrder(t *testing.T) {
	checkReferenceDeletionOrder(t, openTestStore(t))
}

// Stop wear exactly between its player and closet locks. While account
// deletion waits for the player, the closet must still be available to wear.
// Reversing the deletion order makes one of the two statements deadlock.
func TestIntegrationPlayerBeforeCloset(t *testing.T) {
	s := openTestStore(t)
	if s.Engine() == dialect.SQLite {
		t.Skip("SQLite acquires its writer at BEGIN")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	uid := seedUser(t, s)
	pid, _, err := s.CreatePlayer(ctx, uid, "LockOrder")
	if err != nil {
		t.Fatal(err)
	}
	tid, err := s.AddTexture(ctx, uid, "skin", hashOf("lock-order"), "default", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddClosetEntry(ctx, uid, tid, ""); err != nil {
		t.Fatal(err)
	}
	wear, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wear.Rollback()
	if _, _, _, err := lockTexture(ctx, wear, tid); err != nil {
		t.Fatal(err)
	}
	if err := lockPlayer(ctx, wear, pid); err != nil {
		t.Fatal(err)
	}
	erase, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer erase.Rollback()
	if err := lockUser(ctx, erase, uid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if err := deleteUserTx(ctx, erase, uid, nil); err != nil {
			done <- err
			return
		}
		done <- erase.Commit()
	}()
	select {
	case err := <-done:
		t.Fatal("account deletion bypassed locked player", err)
	case <-time.After(150 * time.Millisecond):
	}
	if err := s.setSlotTx(ctx, wear, pid, uid, "skin", tid, true); err != nil {
		t.Fatal("closet unavailable to wear", err)
	}
	if err := wear.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal("deletion failed", err)
	}
	if _, err := s.AddClosetEntry(ctx, uid, tid, ""); err != ErrNotFound {
		t.Fatal("recreated deleted closet", err)
	}
}

// Hold B as a rename would, and let deletion reach B through A. Deleting A
// early makes the unique index check wait on deletion, forming a cycle.
func TestIntegrationDeleteUserVsRename(t *testing.T) {
	s := openTestStore(t)
	if s.Engine() == dialect.SQLite {
		t.Skip("requires independent row locks")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	uid := seedUser(t, s)
	if _, _, err := s.CreatePlayer(ctx, uid, "LockFirst"); err != nil {
		t.Fatal(err)
	}
	b, _, err := s.CreatePlayer(ctx, uid, "LockSecond")
	if err != nil {
		t.Fatal(err)
	}
	rename, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rename.Rollback()
	if err := lockPlayer(ctx, rename, b); err != nil {
		t.Fatal(err)
	}
	erase, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer erase.Rollback()
	if err := lockUser(ctx, erase, uid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if err := deleteUserTx(ctx, erase, uid, nil); err != nil {
			done <- err
			return
		}
		done <- erase.Commit()
	}()
	competing := make(chan error, 1)
	go func() { competing <- s.RenameOwnedPlayer(ctx, b, uid, "LockFirst") }()
	select {
	case err := <-done:
		t.Fatal("deleted locked player", err)
	case err := <-competing:
		t.Fatal("rename bypassed owner lock", err)
	case <-time.After(150 * time.Millisecond):
	}
	if _, err := rename.ExecContext(ctx, "UPDATE players SET name=? WHERE id=?", "LockFirst", b); !isDupKey(err) {
		t.Fatalf("first name must still be occupied: %v", err)
	}
	if err := rename.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-competing; !errors.Is(err, ErrNotFound) {
		t.Fatal("rename after deletion", err)
	}
}

func TestIntegrationLargeRemap(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	batch := make(map[string]string, 16000)
	for base := 0; base < 16000; base += 200 {
		var args []any
		for i := base; i < base+200; i++ {
			var player any = i + 1
			if i == 0 {
				player = nil
			}
			args = append(args, fmt.Sprint(i), id(i), player)
			batch[id(i)] = id(i + 16000)
		}
		if _, err := s.db.ExecContext(ctx, "INSERT INTO uuid_map (name,uuid,player_id) VALUES "+strings.TrimSuffix(strings.Repeat("(?,?,?),", 200), ","), args...); err != nil {
			t.Fatal(err)
		}
	}
	batch[id(1)] = id(0)         // occupied by an orphan
	batch[id(2)] = id(3)         // not yet released
	batch[id(5)] = id(3)         // now available
	batch[id(15000)] = id(16004) // duplicate destination
	ctx, cancel := context.WithTimeout(ctx, RemapTimeout)
	defer cancel()
	start := time.Now()
	applied, skipped, err := s.RemapUUIDs(ctx, batch)
	t.Logf("SQL batch elapsed %s, applied %d, skipped %d", time.Since(start), applied, skipped)
	if err != nil || applied != 15996 || skipped != 4 {
		t.Fatal(applied, skipped, err)
	}
	for i, want := range map[int]int{0: 0, 1: 1, 2: 2, 3: 16003, 4: 16004, 5: 3, 15000: 15000, 15999: 31999} {
		var got string
		if err := s.db.QueryRowContext(ctx, "SELECT uuid FROM uuid_map WHERE name=?", fmt.Sprint(i)).Scan(&got); err != nil || got != id(want) {
			t.Fatal(i, got, err)
		}
	}
}

func TestIntegrationIdentityDeletionInterleavings(t *testing.T) {
	checkIdentityDeletion(t, openTestStore(t))
}
