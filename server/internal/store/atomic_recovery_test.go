package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUnionSigningKeySecondWriteRollsBack(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := t.Context()
	if err := s.SaveUnionSigningKey(ctx, "first", "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, `CREATE TRIGGER reject_version BEFORE UPDATE ON union_kv WHEN NEW.k = 'union_private_key_version'
 BEGIN SELECT RAISE(ABORT, 'rejected second write'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUnionSigningKey(ctx, "second", "v2"); err == nil || !strings.Contains(err.Error(), "rejected second write") {
		t.Fatal(err)
	}
	if k, v, err := s.UnionSigningKey(ctx); err != nil || k != "first" || v != "v1" {
		t.Fatal("partially committed pair", err)
	}
	if _, err := s.DB().ExecContext(ctx, "DROP TRIGGER reject_version"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveUnionSigningKey(ctx, "second", "v2"); err != nil {
		t.Fatal(err)
	}
	if k, v, err := s.UnionSigningKey(ctx); err != nil || k != "second" || v != "v2" {
		t.Fatal("failed to recover", err)
	}
}

func TestFailedResetInsertRetainsOldToken(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := t.Context()
	uid := newMeasureUser(t, s, "reset@example.org", "reset")
	old := strings.Repeat("a", 64)
	if err := s.CreatePasswordResetToken(ctx, uid, old, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, `CREATE TRIGGER reject_reset BEFORE INSERT ON password_reset_tokens
 BEGIN SELECT RAISE(ABORT, 'rejected reset'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePasswordResetToken(ctx, uid, strings.Repeat("b", 64), time.Hour); err == nil || !strings.Contains(err.Error(), "rejected reset") {
		t.Fatal("expected insert failure", err)
	}
	if got, err := s.ConsumePasswordResetToken(ctx, old); err != nil || got != uid {
		t.Fatal(got, err)
	}
	if _, err := s.ConsumePasswordResetToken(ctx, old); !errors.Is(err, ErrNotFound) {
		t.Fatal("token replay", err)
	}
}
