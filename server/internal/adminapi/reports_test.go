package adminapi

// reports_test.go — the reason an operator gives when dismissing a report has to
// reach the audit log, and leaving it out stays valid for API callers.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"skin-nexus/server/internal/store"
)

func TestReportDismissReasonReachesTheAuditLog(t *testing.T) {
	st := admin2FAStore(t)
	ctx := context.Background()
	admin, err := st.CreateUserAdmin(ctx, "admin@example.test", "Admin", "hash", 3)
	if err != nil {
		t.Fatal(err)
	}
	player, err := st.CreateUser(ctx, "player@example.test", "Player", "hash", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	b := New(st, nil)

	resolve := func(hash, body string) string {
		t.Helper()
		tid, err := st.AddTexture(ctx, player, "skin", hash, "default", store.TextureMeta{Description: hash})
		if err != nil {
			t.Fatal(err)
		}
		id, err := st.CreateReport(ctx, tid, admin, "other", "")
		if err != nil {
			t.Fatal(err)
		}
		raw := strconv.FormatInt(id, 10)
		req := httptest.NewRequest(http.MethodPost, "/api/admin/v1/reports/"+raw+"/resolve", strings.NewReader(body))
		req.SetPathValue("id", raw)
		req = req.WithContext(context.WithValue(req.Context(), actorUIDKey{}, admin))
		rec := httptest.NewRecorder()
		b.handleReportResolve(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("resolve = %d %s", rec.Code, rec.Body.String())
		}
		var detail string
		if err := st.DB().QueryRowContext(ctx, `SELECT detail FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}

	if got := resolve("aaaa", `{"action":"dismiss","reason":"  original artwork  "}`); !strings.Contains(got, `"reason":"original artwork"`) {
		t.Errorf("audit detail = %s, want the trimmed reason", got)
	}
	if got := resolve("bbbb", `{"action":"dismiss"}`); strings.Contains(got, "reason") {
		t.Errorf("audit detail = %s, want no reason key when none was given", got)
	}
	long := resolve("cccc", `{"action":"dismiss","reason":"`+strings.Repeat("字", 600)+`"}`)
	if n := strings.Count(long, "字"); n != 500 {
		t.Errorf("a long reason kept %d characters, want 500", n)
	}
}
