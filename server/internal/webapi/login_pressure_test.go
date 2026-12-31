package webapi

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"skin-nexus/server/internal/ratelimit"
)

func TestLoginSucceedsWithFullFailureTable(t *testing.T) {
	registration, st := gateFixture(t, false, 0)
	reg := postRegister(t, registration, `{"email":"member@example.test","nickname":"member","password":"example1234"}`)
	if reg.Code != http.StatusCreated {
		t.Fatalf("registration returned %d", reg.Code)
	}
	l := ratelimit.New(120, 10*time.Minute, 3, 15*time.Minute)
	defer l.Stop()
	for i := range ratelimit.MaxKeys {
		l.Fail("id:missing-" + strconv.Itoa(i))
	}
	h := (&Backend{Store: st, Limiter: l}).Handler()
	login := func() int {
		return requestWithin(t, h, http.MethodPost, "/api/v1/login",
			`{"identifier":"member","password":"example1234"}`, "").Code
	}
	if code := login(); code != http.StatusOK {
		t.Fatalf("valid account blocked by unrelated failures: %d", code)
	}
	for range 3 {
		l.Fail("id:member")
	}
	if code := login(); code != http.StatusTooManyRequests {
		t.Fatalf("active account lock bypassed: %d", code)
	}
}
