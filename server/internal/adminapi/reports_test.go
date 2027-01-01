package adminapi

// reports_test.go — the reason an operator gives for a verdict has to reach the
// audit log whichever verdict it is, and leaving it out stays valid for API callers.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"skin-nexus/server/internal/store"
)

func TestReportVerdictReasonReachesTheAuditLog(t *testing.T) {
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

	resolve := func(hash, body string) (string, string) {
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
		var event, detail string
		if err := st.DB().QueryRowContext(ctx, `SELECT action, detail FROM audit_log ORDER BY id DESC LIMIT 1`).Scan(&event, &detail); err != nil {
			t.Fatal(err)
		}
		return event, detail
	}

	for _, action := range []string{"resolve", "dismiss", "hide"} {
		t.Run(action, func(t *testing.T) {
			event, got := resolve(action+"-given", `{"action":"`+action+`","reason":"  original artwork  "}`)
			if event != "texture_report_"+action {
				t.Errorf("audit action = %s", event)
			}
			if !strings.Contains(got, `"reason":"original artwork"`) {
				t.Errorf("audit detail = %s, want the trimmed reason", got)
			}
			if marked := strings.Contains(got, `"moderation":"violation"`); marked != (action == "hide") {
				t.Errorf("audit detail = %s, moderation mark = %v", got, marked)
			}
			if _, got := resolve(action+"-none", `{"action":"`+action+`"}`); strings.Contains(got, "reason") {
				t.Errorf("audit detail = %s, want no reason key when none was given", got)
			}
			_, long := resolve(action+"-long", `{"action":"`+action+`","reason":"`+strings.Repeat("字", 600)+`"}`)
			if n := strings.Count(long, "字"); n != 500 {
				t.Errorf("a long reason kept %d characters, want 500", n)
			}
		})
	}
}
