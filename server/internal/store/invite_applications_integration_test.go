//go:build integration

package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIntegrationInviteApplicationLifecycle(t *testing.T) {
	m := openTestStore(t)
	ctx := t.Context()
	uid := seedUser(t, m)
	if err := m.SetUserPermission(ctx, uid, 1); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	input := ApplicationInput{DisplayName: "Visitor", Reason: "visit", ReceiptHash: hash}
	submit := func() (string, error) { return m.SubmitApplication(ctx, "site", "key", hash, input) }
	ref, err := submit()
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := submit(); err != nil || retry != ref {
		t.Fatal(retry, err)
	}
	if err = m.DecideApplication(ctx, ref, "approved", "", uid); err != nil {
		t.Fatal(err)
	}
	r, err := m.ApplicationReceipt(ctx, hash)
	if err != nil || len(r.Code) != 32 {
		t.Fatal(err)
	}
	m.now = func() time.Time { return time.Unix(r.ExpiresAt, 0) }
	if err = m.SweepInviteApplications(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.FindInvitationCode(ctx, r.Code); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	items, total, err := m.Applications(ctx, "expired", 1, 20)
	if err != nil || total != 1 || len(items) != 1 || items[0].Ref != ref || items[0].Reason != "" {
		t.Fatal(total, err)
	}
}
