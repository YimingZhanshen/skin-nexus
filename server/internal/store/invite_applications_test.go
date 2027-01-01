package store

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSQLiteInviteApplications(t *testing.T) {
	m := openSQLiteStore(t)
	ctx := t.Context()
	now := time.Now().UTC()
	m.now = func() time.Time { return now }
	a := ApplicationInput{DisplayName: "Visitor", Email: "guest@example.test", Reason: "build", ReceiptHash: strings.Repeat("a", 64)}
	submit := func() (string, error) { return m.SubmitApplication(ctx, "web", "one", "payload", a) }
	if _, err := submit(); !errors.Is(err, ErrNoReviewers) {
		t.Fatal(err)
	}
	var ids []int64
	for i, p := range []int{1, 2, 0, -1} {
		name := string(rune('a' + i))
		id, err := m.CreateUser(ctx, name+"@example.test", name, "hash", 3, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = m.SetUserPermission(ctx, id, p); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := m.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER fail_notify BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT,'fail'); END")
	if _, err := submit(); err == nil {
		t.Fatal("missing notification must roll back")
	}
	exec("DROP TRIGGER fail_notify")
	ref, err := submit()
	if err != nil {
		t.Fatal(err)
	}
	if other, err := submit(); err != nil || ref != other {
		t.Fatal(other, err)
	}
	if _, err := m.SubmitApplication(ctx, "web", "one", "changed", a); !errors.Is(err, ErrApplicationConflict) {
		t.Fatal(err)
	}
	for i, id := range ids {
		rows, n, err := m.ListNotifications(ctx, id, false, 1, 20)
		if err != nil || i < 2 && (n != 1 || rows[0].Kind != NotifInviteApplication || rows[0].Ref != ref || rows[0].TextureID != 0) || i >= 2 && n != 0 {
			t.Fatal(i, n, rows, err)
		}
	}
	exec("CREATE TRIGGER fail_code BEFORE INSERT ON invitation_codes BEGIN SELECT RAISE(ABORT,'fail'); END")
	if err := m.DecideApplication(ctx, ref, "approved", "", ids[0]); err == nil {
		t.Fatal("expected rollback")
	}
	exec("DROP TRIGGER fail_code")
	exec("CREATE TRIGGER fail_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'fail'); END")
	for status, reason := range map[string]string{"approved": "", "rejected": "no"} {
		if err := m.DecideApplication(ctx, ref, status, reason, ids[0]); err == nil {
			t.Fatal("a decision without an audit row was kept")
		}
	}
	exec("DROP TRIGGER fail_audit")
	if got, err := m.Application(ctx, ref); err != nil || got.Status != "pending" {
		t.Fatal(got.Status, err)
	}
	if free, _, err := m.ListInvitationCodes(ctx); err != nil || len(free) != 0 {
		t.Fatal("a rolled back approval left a code", err)
	}
	results := make(chan error, 2)
	for _, id := range ids[:2] {
		go func() { results <- m.DecideApplication(ctx, ref, "approved", "", id) }()
	}
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, ErrApplicationConflict) || second != nil {
		t.Fatal(first, second)
	}
	audit := func(action string) (details []string) {
		t.Helper()
		rows, err := m.db.QueryContext(ctx, "SELECT actor_uid, detail FROM audit_log WHERE action=? ORDER BY id", action)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var uid int64
			var detail string
			if err := rows.Scan(&uid, &detail); err != nil || uid != ids[0] && uid != ids[1] {
				t.Fatal(uid, err)
			}
			details = append(details, detail)
		}
		return details
	}
	// One row for the winner, none for the administrator who came second.
	if got := audit("invite_application_approve"); len(got) != 1 || got[0] != `{"application":"`+ref+`"}` {
		t.Fatal(got)
	}
	receipt := func(hash string) Receipt {
		t.Helper()
		r, err := m.ApplicationReceipt(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := receipt(a.ReceiptHash)
	if len(r.Code) != 32 || r.ExpiresAt != now.Add(48*time.Hour).Unix() {
		t.Fatal("approval")
	}
	free, _, err := m.ListInvitationCodes(ctx)
	if err != nil || len(free) != 1 || free[0].Code != r.Code {
		t.Fatal(err)
	}
	if _, err = m.CreateUserWithInvitation(ctx, "used@example.test", "Used", "hash", 3, r.Code, ""); err != nil {
		t.Fatal(err)
	}
	if got := receipt(a.ReceiptHash); got.Code != "" || got.Status != "used" {
		t.Fatal("used code exposed")
	}
	a.ReceiptHash = strings.Repeat("b", 64)
	ref2, err := m.SubmitApplication(ctx, "web", "two", "second", a)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.DecideApplication(ctx, ref2, "approved", "", ids[1]); err != nil {
		t.Fatal(err)
	}
	code := receipt(a.ReceiptHash).Code
	a.ReceiptHash = strings.Repeat("c", 64)
	ref3, err := m.SubmitApplication(ctx, "web", "three", "third", a)
	if err != nil {
		t.Fatal(err)
	}
	// The reason outlives the scrub, so the row must carry nothing else about the applicant.
	b := a
	b.ReceiptHash = strings.Repeat("d", 64)
	ref4, err := m.SubmitApplication(ctx, "web", "four", "fourth", b)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.DecideApplication(ctx, ref4, "rejected", "请补充说明", ids[0]); err != nil {
		t.Fatal(err)
	}
	now = now.Add(48 * time.Hour)
	if _, err = m.CreateUserWithInvitation(ctx, "late@example.test", "Late", "hash", 3, code, ""); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if got := receipt(strings.Repeat("b", 64)); got.Status != "expired" || got.Code != "" {
		t.Fatal("late receipt")
	}
	now = now.Add(5 * 24 * time.Hour)
	if err = m.DecideApplication(ctx, ref3, "approved", "", ids[0]); !errors.Is(err, ErrApplicationConflict) {
		t.Fatal(err)
	}
	for range 2 {
		if err = m.SweepInviteApplications(ctx); err != nil {
			t.Fatal(err)
		}
	}
	free, used, err := m.ListInvitationCodes(ctx)
	if err != nil || len(free) != 0 || len(used) != 1 {
		t.Fatal(err)
	}
	var count int
	if err = m.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM invite_applications WHERE email='' AND display_name='' AND reason='' AND scrubbed_at>0 AND status='expired'").Scan(&count); err != nil || count != 4 {
		t.Fatal(count, err)
	}
	if got := audit("invite_application_reject"); len(got) != 1 || got[0] != `{"application":"`+ref4+`","reason":"请补充说明"}` {
		t.Fatal(got)
	}
	if got := audit("invite_application_approve"); len(got) != 2 {
		t.Fatal("a refused late decision was audited", got)
	}
}
