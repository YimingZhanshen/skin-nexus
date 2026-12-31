package oidc

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOIDCBodyLimit(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(strings.Repeat("x", 1<<20+1)))
		if unknown {
			r.ContentLength = -1
		}
		w := httptest.NewRecorder()
		if limitRequest(w, r) {
			if !unknown {
				t.Fatal("accepted oversized Content-Length")
			}
			n, err := io.Copy(io.Discard, r.Body)
			if err == nil || n != 1<<20 {
				t.Fatalf("chunked bytes %d %v", n, err)
			}
		} else if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatal(w.Code)
		}
	}
}
