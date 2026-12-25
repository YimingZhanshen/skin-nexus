package adminapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/accesslog"
)

func TestInviteApplicationCaptureSuppressed(t *testing.T) {
	h := accesslog.Observe(invitePrivate(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]string
		if _, ok := inviteBody(r, &v); !ok || accesslog.Attach(r) != nil {
			t.Fatal("sensitive material captured")
		}
	}))
	r := httptest.NewRequest("POST", receiptPath, strings.NewReader(`{"token":"sensitive"}`))
	r.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(httptest.NewRecorder(), r)
}

func TestInviteApplicationHTTP(t *testing.T) {
	b := newDiagBackend(t)
	b.AdminTok = "machine"
	ctx := t.Context()
	uid, err := b.Store.CreateUser(ctx, "review@example.test", "Reviewer", "hash", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Store.SetUserPermission(ctx, uid, 1); err != nil {
		t.Fatal(err)
	}
	if err = b.Store.CreateSession(ctx, "session", uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	root := http.NewServeMux()
	root.Handle("/api/admin/v1/", b.Handler())
	secret := strings.Repeat("ab", 32)
	t.Cleanup(b.MountApplications(root, "web", secret))
	token := strings.Repeat("9", 64)
	body := `{"displayName":"Guest","email":"private@example.test","reason":"build","receiptHash":"` + digestHex([]byte(token)) + `"}`
	call := func(r *http.Request, want int) string {
		t.Helper()
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		root.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "private@example.test") {
			t.Fatalf("%s %s status %d want %d", r.Method, r.URL.Path, w.Code, want)
		}
		return w.Body.String()
	}
	sign := func(nonce string, delta int64) *http.Request {
		r := httptest.NewRequest("POST", submissionPath, strings.NewReader(body))
		ts := strconv.FormatInt(time.Now().Unix()+delta, 10)
		key := strings.Repeat("d", 32)
		r.Header.Set("X-Invite-Key", "web")
		r.Header.Set("X-Invite-Nonce", nonce)
		r.Header.Set("X-Invite-Time", ts)
		r.Header.Set("Idempotency-Key", key)
		raw, _ := hex.DecodeString(secret)
		mac := hmac.New(sha256.New, raw)
		mac.Write([]byte("web\n" + ts + "\n" + nonce + "\nPOST\n/internal/v1/invite-applications\n" + key + "\n" + digestHex([]byte(body))))
		r.Header.Set("X-Invite-Signature", hex.EncodeToString(mac.Sum(nil)))
		return r
	}
	nonce := strings.Repeat("a", 32)
	disabled := http.NewServeMux()
	t.Cleanup(b.MountApplications(disabled, "", ""))
	w := httptest.NewRecorder()
	disabled.ServeHTTP(w, sign(nonce, 0))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	call(sign(nonce, -400), 401)
	for _, h := range []string{"Cookie", "X-Admin-Token", "X-Invite-Signature"} {
		r := sign(nonce, 0)
		r.Header.Set(h, "invalid")
		if h == "X-Invite-Signature" {
			call(r, 401)
		} else {
			call(r, 403)
		}
	}
	accepted := call(sign(nonce, 0), 200)
	call(sign(nonce, 0), 409)
	if call(sign(strings.Repeat("b", 32), 0), 200) != accepted {
		t.Fatal("idempotency")
	}
	var out struct{ Ref string }
	if err = json.Unmarshal([]byte(accepted), &out); err != nil {
		t.Fatal(err)
	}
	receipt := func(status int) string {
		return call(httptest.NewRequest("POST", receiptPath, strings.NewReader(`{"token":"`+token+`"}`)), status)
	}
	if !strings.Contains(receipt(200), "pending") {
		t.Fatal("pending")
	}
	get := func(path string) *http.Request {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "session"})
		return r
	}
	call(get(reviewPath+"?status=pending&page=1"), 200)
	call(get(reviewPath+"/"+out.Ref), 200)
	decision := func() *http.Request {
		r := httptest.NewRequest("POST", reviewPath+"/"+out.Ref+"/decision", strings.NewReader(`{"decision":"rejected","publicReason":"retry later"}`))
		r.Header.Set("Origin", "https://example.com")
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "session"})
		return r
	}
	machine := decision()
	machine.Header.Del("Cookie")
	machine.Header.Set("X-Admin-Token", "machine")
	call(machine, 403)
	foreign := decision()
	foreign.Header.Set("Origin", "https://evil.test")
	call(foreign, 403)
	call(decision(), 200)
	call(decision(), 409)
	if got := receipt(200); !strings.Contains(got, "retry later") || strings.Contains(got, "reviewedBy") {
		t.Fatal("rejected")
	}
	for range 10 {
		receipt(200)
	}
	receipt(429)
	// A different token from the same IP must still exhaust the shared IP budget.
	for range 47 {
		call(httptest.NewRequest("POST", receiptPath, strings.NewReader(`{}`)), 400)
	}
	call(httptest.NewRequest("POST", receiptPath, strings.NewReader(`{}`)), 429)
	if err = b.Store.SetUserPermission(ctx, uid, 0); err != nil {
		t.Fatal(err)
	}
	call(get(reviewPath), 403)
}
