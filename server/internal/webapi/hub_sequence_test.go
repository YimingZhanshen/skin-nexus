package webapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/auth"
	"skin-nexus/server/internal/jobs"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/union"
)

func TestGateHubSequence(t *testing.T) {
	for _, mode := range []string{"create-delete", "two-renames"} {
		t.Run(mode, func(t *testing.T) {
			b, db, uid := originGateFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			password := rand.Text()
			if mode == "create-delete" {
				hash, err := auth.HashArgon2id(password)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.SetPasswordHash(ctx, uid, hash); err != nil {
					t.Fatal(err)
				}
			}
			entered, unblock, other := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(unblock) })
			var mu sync.Mutex
			var applied []string
			var remote, profile string
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var info struct{ ID, Name string }
				if r.Method != http.MethodDelete {
					if err := json.NewDecoder(r.Body).Decode(&info); err != nil {
						t.Error(err)
					}
				}
				if info.Name == "Independent" {
					w.WriteHeader(http.StatusNoContent)
					close(other)
					return
				}
				if info.Name == "First" {
					close(entered)
					select {
					case <-unblock:
					case <-ctx.Done():
						t.Error("hub was not released")
					}
				}
				if info.ID == "" {
					info.ID = strings.TrimPrefix(r.URL.Path, "/profile/")
				}
				mu.Lock()
				if profile != "" && profile != info.ID {
					t.Error("changed UUID in flight")
				}
				profile, remote = info.ID, info.Name
				applied = append(applied, r.Method+" "+info.Name)
				mu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer hub.Close()
			out, err := union.NewOutbound(union.Config{Enabled: true, ApiRoot: hub.URL}, hub.Client())
			if err != nil {
				t.Fatal(err)
			}
			b.MountUnion(out, nil, nil)
			b.UnionTasks = jobs.NewBackground(8, 128)
			defer b.UnionTasks.Shutdown(ctx)
			defer release()
			svc := &account.Service{Store: db, MaxChars: 3, UnionCreate: b.SyncProfileCreate, UnionRename: b.SyncProfileRename}
			var id int64
			var uuid string
			if mode == "create-delete" {
				p, ok, e := svc.CreatePlayer(ctx, uid, "First", account.CallMeta{})
				if e != nil || !ok {
					t.Fatal(e)
				}
				id, uuid = p.ID, p.UUID
			} else {
				id, uuid, err = db.CreatePlayer(ctx, uid, "Original")
				if err != nil {
					t.Fatal(err)
				}
				if _, changed, e := svc.RenamePlayer(ctx, uid, id, "First", account.CallMeta{}); e != nil || !changed {
					t.Fatal(e)
				}
			}
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if mode == "create-delete" {
				rec := requestWithin(t, b.Handler(), http.MethodDelete, "/api/v1/me", fmt.Sprintf(`{"password":%q}`, password), "origin-session")
				if rec.Code != http.StatusOK {
					t.Fatal(rec.Code)
				}
			} else if _, changed, e := svc.RenamePlayer(ctx, uid, id, "Second", account.CallMeta{}); e != nil || !changed {
				t.Fatal(e)
			}
			b.SyncProfileRename(ctx, strings.Repeat("e", 32), "Independent")
			select {
			case <-other:
			case <-ctx.Done():
				t.Fatal("unrelated UUID blocked", ctx.Err())
			}
			mu.Lock()
			early := len(applied)
			mu.Unlock()
			if early != 0 {
				t.Fatal("later operation overtook pending request")
			}
			release()
			b.UnionTasks.Shutdown(ctx)
			player, err := db.PlayerByID(ctx, id)
			mu.Lock()
			defer mu.Unlock()
			if profile != uuid {
				t.Fatal("incorrect profile", profile, uuid)
			}
			if mode == "create-delete" {
				if !errors.Is(err, store.ErrNotFound) || remote != "" || !slices.Equal(applied, []string{"POST First", "DELETE "}) {
					t.Fatal(err, remote, applied)
				}
			} else if err != nil || player.Name != "Second" || remote != player.Name || !slices.Equal(applied, []string{"PUT First", "PUT Second"}) {
				t.Fatal(err, player.Name, remote, applied)
			}
		})
	}
}
