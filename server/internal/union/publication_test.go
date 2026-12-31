package union

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/store"
)

func TestInboundLargeSignedRemap(t *testing.T) {
	db, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate.ApplySQLDirTracked(db.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	batch := make(map[string]string, 16000)
	id := func(i int) string { return fmt.Sprintf("%032x", i) }
	for base := 0; base < 16000; base += 200 {
		var args []any
		for i := base; i < base+200; i++ {
			batch[id(i)] = id(i + 16000)
			args = append(args, fmt.Sprint(i), id(i), i+1)
		}
		if _, err := db.DB().ExecContext(t.Context(), "INSERT INTO uuid_map (name,uuid,player_id) VALUES "+strings.TrimSuffix(strings.Repeat("(?,?,?),", 200), ","), args...); err != nil {
			t.Fatal(err)
		}
	}
	batch[id(0)] = id(1)         // still occupied
	batch[id(2)] = id(1)         // released by the preceding move
	batch[id(15999)] = id(16001) // already claimed across chunk boundaries
	body, err := json.Marshal(map[string]any{"remapped_uuid": batch})
	if err != nil || len(body) <= 1<<20 {
		t.Fatal(len(body), err)
	}
	var applied, skipped int
	f := newInboundFixture(t, func(_ *Config, h *Hooks) {
		h.OnRemapUUID = func(m map[string]string) error {
			ctx, cancel := context.WithTimeout(t.Context(), store.RemapTimeout)
			defer cancel()
			start := time.Now()
			applied, skipped, err = db.RemapUUIDs(ctx, m)
			t.Logf("SQL batch elapsed %s, applied %d, skipped %d", time.Since(start), applied, skipped)
			return err
		}
	}, nil)
	rec := f.call(t, http.MethodPost, "/api/union/member/remapuuid", string(body))
	if rec.Code != 200 || rec.Body.Len() != 0 || applied != 15998 || skipped != 2 {
		t.Fatalf("batch %d bytes, %d applied, %d skipped, HTTP %d: %v", len(body), applied, skipped, rec.Code, err)
	}
	rows, err := db.DB().QueryContext(t.Context(), "SELECT player_id,uuid FROM uuid_map")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var pid int
		var got string
		if err := rows.Scan(&pid, &got); err != nil {
			t.Fatal(err)
		}
		want := batch[id(pid-1)]
		if pid == 1 || pid == 16000 {
			want = id(pid - 1)
		}
		if got != want {
			t.Fatalf("player %d got %s want %s", pid, got, want)
		}
		n++
	}
	if n != len(batch) || rows.Err() != nil {
		t.Fatal(n, rows.Err())
	}
}

func TestFetchGenerationOrdersInboundAndRotation(t *testing.T) {
	old, newer := genRSA(t, 2048), genRSA(t, 2048)
	oldPEM, newPEM := privPEM(t, old), privPEM(t, newer)
	for _, first := range []string{"inbound", "poll"} {
		t.Run(first, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			var pulls atomic.Int32
			f := newInboundFixture(t, nil, func(w http.ResponseWriter, _ hubCall) {
				if pulls.Add(1) == 1 {
					close(entered)
					<-release
					jsonRespond(w, 200, map[string]string{"privateKey": oldPEM, "privateKeyVersion": "old"})
					return
				}
				jsonRespond(w, 200, map[string]string{"privateKey": newPEM, "privateKeyVersion": "new"})
			})
			var persisted, version string
			var writes int
			f.signer.OnKeyPersist = func(p, v string) error { persisted, version = p, v; writes++; return nil }
			req := signedRequest(t, f.hubKey, http.MethodPost, "/api/union/member/updateprivatekey", "", time.Now(), "refresh")
			push := func() error {
				rec := httptest.NewRecorder()
				f.api.Handler().ServeHTTP(rec, req)
				if rec.Code != 200 {
					return fmt.Errorf("HTTP %d", rec.Code)
				}
				return nil
			}
			poll := func() error { _, err := f.signer.ForceRotation(t.Context()); return err }
			slow, fast := push, poll
			if first == "poll" {
				slow, fast = fast, slow
			}
			done := make(chan error, 1)
			go func() { done <- slow() }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatal("no fetch", err)
			case <-time.After(5 * time.Second):
				t.Fatal("no fetch")
			}
			if err := fast(); err != nil {
				t.Fatal(err)
			}
			finish()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			self := f.callUnsigned(t, http.MethodGet, "/api/union/member", "")
			var advertised selfDescription
			if err := json.Unmarshal(self.Body.Bytes(), &advertised); err != nil {
				t.Fatal(err)
			}
			if advertised.PrivateKeyVersion != "new" || f.signer.PrivateKeyVersion() != "new" || f.signer.PublicKeyPEM() != pubPEM(t, &newer.PublicKey) || persisted != newPEM || version != "new" || writes != 1 {
				t.Fatalf("stale publication: member=%s signer=%s durable=%s writes=%d", advertised.PrivateKeyVersion, f.signer.PrivateKeyVersion(), version, writes)
			}
		})
	}
}
