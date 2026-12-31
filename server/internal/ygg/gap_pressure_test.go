package ygg

import (
	"strconv"
	"testing"
	"time"

	"skin-nexus/server/internal/ratelimit"
)

func TestSignOutRevokesAtGapCapacity(t *testing.T) {
	f := newTTLFixture(t)
	f.st.users["steve"] = User{ID: 1}
	h := NewAPI(f.svc, MetadataConfig{}).Handler()
	for _, expired := range []bool{false, true} {
		f.svc.gap = gapGuard{}
		for i := range ratelimit.MaxKeys {
			if ok, _ := f.svc.AuthGapAllow(t.Context(), strconv.Itoa(i)); !ok {
				t.Fatal(i)
			}
		}
		if expired {
			f.now = f.now.Add(time.Second)
		}
		tok := f.issue(t, "current", time.Minute)
		if err := f.svc.Validate(t.Context(), tok.AccessToken, "ct"); err != nil {
			t.Fatal(err)
		}
		rec := do(t, h, "POST", "/api/yggdrasil/authserver/signout", `{"username":"steve","password":"pw-ok"}`, nil)
		if rec.Code != 204 || rec.Body.Len() != 0 || !f.st.tokens[tok.AccessToken].Invalidated || f.svc.Validate(t.Context(), tok.AccessToken, "ct") == nil {
			t.Fatalf("expired=%t signout=%d, token invalidated=%t", expired, rec.Code, f.st.tokens[tok.AccessToken].Invalidated)
		}
		g := &f.svc.gap
		if g.last["0"] != nil || g.last["steve"] == nil || g.order.Len() != len(g.last) {
			t.Fatal("wrong eviction")
		}
		if expired && len(g.last) != 1 || !expired && (len(g.last) != ratelimit.MaxKeys || g.last["1"] == nil) {
			t.Fatal("unexpected size", len(g.last))
		}
		if ok, wait := f.svc.AuthGapAllow(t.Context(), "steve"); ok || wait != time.Second {
			t.Fatal("lost same-name gap")
		}
	}
}
