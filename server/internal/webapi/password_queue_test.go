package webapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"skin-nexus/server/internal/jobs"
)

func TestRejectedResetMailPreservesPreviousLink(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprintf("stopped=%t", stopped), func(t *testing.T) {
			_, db := mailFixture(t)
			q := jobs.NewBackground(1, 1)
			release := make(chan struct{})
			defer func() { close(release); q.Shutdown(t.Context()) }()
			if stopped {
				q.Shutdown(t.Context())
			} else {
				for range 2 {
					if !q.TryGo(func(context.Context) { <-release }) {
						t.Fatal("could not occupy queue")
					}
				}
			}
			h := (&Backend{Store: db, MailTasks: q, BaseURL: "https://skin.example.com"}).Handler()
			ctx := t.Context()
			uid, err := db.UserByEmail(ctx, "own@example.com")
			if err != nil {
				t.Fatal(err)
			}
			var raw [32]byte
			rand.Read(raw[:])
			token := hex.EncodeToString(raw[:])
			digest := sha256.Sum256([]byte(token))
			if err := db.CreatePasswordResetToken(ctx, uid, hex.EncodeToString(digest[:]), resetTokenTTL); err != nil {
				t.Fatal(err)
			}
			known := postWithin(t, h, "/api/v1/password/forgot", `{"email":"own@example.com"}`, "")
			unknown := postWithin(t, h, "/api/v1/password/forgot", `{"email":"missing@example.com"}`, "")
			if known.Code != 200 || known.Code != unknown.Code || known.Body.String() != unknown.Body.String() {
				t.Fatal("different forgot responses", known.Code, known.Body, unknown.Body)
			}
			var n int
			if err := db.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM password_reset_tokens WHERE uid=?", uid).Scan(&n); err != nil || n != 1 {
				t.Fatal("replacement token created", n, err)
			}
			body := fmt.Sprintf(`{"token":%q,"password":%q}`, token, rand.Text())
			for _, want := range []int{200, 400} {
				if rec := postWithin(t, h, "/api/v1/password/reset", body, ""); rec.Code != want {
					t.Fatalf("old link returned %d, want %d: %s", rec.Code, want, rec.Body)
				}
			}
		})
	}
}
