package store

import (
	"errors"
	"sync"
	"testing"
)

func TestAccountSummaryAndIndependentSlots(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := t.Context()
	uid := newMeasureUser(t, s, "slots@example.org", "slotuser")
	pid, _, err := s.CreatePlayer(ctx, uid, "SlotTest")
	if err != nil {
		t.Fatal(err)
	}
	skin, err := s.AddTexture(ctx, uid, "skin", hashOf("skin"), "default", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	cape, err := s.AddTexture(ctx, uid, "cape", hashOf("cape"), "", TextureMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetUserAvatar(ctx, uid, skin); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for slot, id := range map[string]int64{"skin": skin, "cape": cape} {
		wg.Go(func() {
			if err := s.SetPlayerSlot(ctx, pid, uid, slot, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err = s.SetPlayerSlot(ctx, pid, uid+1, "skin", 0); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err = s.SetPlayerSlot(ctx, pid, 0, "cape", cape); err != nil {
		t.Fatal(err)
	}
	if err = s.SetPlayerSlot(ctx, pid, 0, "bad", skin); err == nil {
		t.Fatal("invalid slot accepted")
	}
	if p, err := s.PlayerByID(ctx, pid); err != nil || p.SkinTID != skin || p.CapeTID != cape {
		t.Fatal("lost concurrent update", err)
	}
	if a, err := s.AccountSummary(ctx, uid); err != nil || a.PlayerCount != 1 || a.Nickname != "slotuser" || a.AvatarHash != hashOf("skin") {
		t.Fatal(a, err)
	}
	if hashes, next, err := s.TextureUsagePage(ctx, uid, 0); err != nil || len(hashes) != 2 || next != 0 {
		t.Fatal(len(hashes), next, err)
	}
}
