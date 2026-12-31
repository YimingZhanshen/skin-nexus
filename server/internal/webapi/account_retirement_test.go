package webapi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/union"
)

func TestReviewAccountDelete(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	b, db, uid := originGateFixture(t)
	password := rand.Text()
	hash, err := auth.HashArgon2id(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetPasswordHash(ctx, uid, hash); err != nil {
		t.Fatal(err)
	}
	var pids []int64
	var want []string
	for _, name := range []string{"First", "Second"} {
		pid, uuid, err := db.CreatePlayer(ctx, uid, name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "First" {
			next := strings.Repeat("c", 32)
			if err := db.ConvergeUUID(ctx, uuid, next); err != nil {
				t.Fatal(err)
			}
			uuid = next
		}
		pids = append(pids, pid)
		want = append(want, "DELETE /profile/"+uuid)
	}
	var mu sync.Mutex
	var received []string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) != 0 {
			t.Errorf("unexpected retirement body, length=%d error=%v", len(body), err)
		}
		if _, err := db.UserPermission(r.Context(), uid); !errors.Is(err, store.ErrNotFound) {
			t.Error("retired before account deletion committed", err)
		}
		mu.Lock()
		received = append(received, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hub.Close()
	out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: hub.URL}, hub.Client())
	if err != nil {
		t.Fatal(err)
	}
	b.MountUnion(out, nil, nil)
	// Both profiles must fit in a single admitted account task.
	b.UnionTasks = jobs.NewBackground(1, 0)
	defer b.UnionTasks.Shutdown(ctx)
	h := b.Handler()
	remove := func() *httptest.ResponseRecorder {
		return requestWithin(t, h, http.MethodDelete, "/api/v1/me", fmt.Sprintf(`{"password":%q}`, password), "origin-session")
	}
	if _, err := db.DB().Exec(`CREATE TRIGGER reject_account BEFORE DELETE ON users BEGIN SELECT RAISE(ABORT,'rollback'); END`); err != nil {
		t.Fatal(err)
	}
	if rec := remove(); rec.Code != http.StatusInternalServerError {
		t.Fatal("expected rollback", rec.Code, rec.Body)
	}
	if _, err := db.DB().Exec("DROP TRIGGER reject_account"); err != nil {
		t.Fatal(err)
	}
	if rec := remove(); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
		t.Fatal("self deletion failed", rec.Code, rec.Body)
	}
	b.UnionTasks.Shutdown(ctx)
	for _, pid := range pids {
		if _, err := db.PlayerByID(ctx, pid); !errors.Is(err, store.ErrNotFound) {
			t.Fatal("player retained", pid, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(want)
	slices.Sort(received)
	if !slices.Equal(received, want) {
		t.Fatal("unexpected Union requests", received, "want", want)
	}
}
