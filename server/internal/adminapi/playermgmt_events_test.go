package adminapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/plugin"
)

const playerEventsManifest = `{
  "name": "audit-events",
  "version": "1.0.0",
  "hookApi": 2,
  "entrypoint": "index.js",
  "permissions": ["store:kv", "events:subscribe", "auth:guards"]
}`

const playerEventsScript = `
skin.events.on("player.renamed", function (e) {
  skin.store.kv.set("renamed", e.playerName + "|" + e.data.oldName + "|" + String(e.userId) + "|" + String(e.playerId));
});
skin.events.on("player.deleted", function (e) {
  skin.store.kv.set("deleted", e.playerName + "|" + e.uuid + "|" + String(e.userId) + "|" + String(e.playerId));
});
`

func newPlayerEventsHost(t *testing.T, b *Backend, guardScript string) *adminMemStore {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "audit-events")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(playerEventsManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(playerEventsScript+guardScript), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &adminMemStore{
		opts: map[string]string{}, configs: map[string][]byte{}, secrets: map[string]pluginSecret{},
		kvs: map[string]plugin.KVRecord{}, docs: map[string]plugin.DocRecord{}, migrations: map[string]int{},
	}
	host := plugin.NewHost(plugin.RuntimeConfig{Dir: root, HostVersion: "0.4.0", Store: st})
	t.Cleanup(func() { _ = host.Close() })
	if err := host.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := host.Enable(context.Background(), "audit-events"); err != nil {
		t.Fatal(err)
	}
	b.MountPlugins(PluginsDeps{Host: host})
	return st
}

func waitPlayerKV(t *testing.T, st *adminMemStore, key string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		v, _, ok, err := st.GetPluginKV(context.Background(), "audit-events", "", key)
		if err != nil {
			t.Fatal(err)
		}
		if ok && v != "" {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("event %q not delivered", key)
	return ""
}

// Admin panel renames and deletes must emit the same player events as the
// user-facing path so plugins do not miss changes just because an admin made
// them.
func TestAdminPlayerMutationsEmitPluginEvents(t *testing.T) {
	ctx := context.Background()
	b := newDiagBackend(t)
	uid, err := b.Store.CreateUser(ctx, "events@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, uuid, err := b.Store.CreatePlayer(ctx, uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	st := newPlayerEventsHost(t, b, "")
	var unionRenamed, unionDeleted []string
	b.OnPlayerRenamed = func(u, n string) { unionRenamed = append(unionRenamed, u+" "+n) }
	b.OnPlayerDeleted = func(u, n string) { unionDeleted = append(unionDeleted, u+" "+n) }

	req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"name":"After"}`))
	req.SetPathValue("pid", strconv.FormatInt(pid, 10))
	rec := httptest.NewRecorder()
	b.handleAdminPlayerRename(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename status = %d, body=%s", rec.Code, rec.Body.String())
	}
	wantRenamed := fmt.Sprintf("After|Before|%d|%d", uid, pid)
	if got := waitPlayerKV(t, st, "renamed"); got != wantRenamed {
		t.Fatalf("player.renamed payload = %q, want %q", got, wantRenamed)
	}
	if len(unionRenamed) != 1 || unionRenamed[0] != uuid+" After" {
		t.Fatalf("union rename hook = %v", unionRenamed)
	}

	req = httptest.NewRequest(http.MethodDelete, "/", nil)
	req.SetPathValue("pid", strconv.FormatInt(pid, 10))
	rec = httptest.NewRecorder()
	b.handleAdminPlayerDelete(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body=%s", rec.Code, rec.Body.String())
	}
	wantDeleted := fmt.Sprintf("After|%s|%d|%d", uuid, uid, pid)
	if got := waitPlayerKV(t, st, "deleted"); got != wantDeleted {
		t.Fatalf("player.deleted payload = %q, want %q", got, wantDeleted)
	}
	if len(unionDeleted) != 1 || unionDeleted[0] != uuid+" After" {
		t.Fatalf("union delete hook = %v", unionDeleted)
	}
}

func TestAdminPlayerOwnerGuard(t *testing.T) {
	ctx := context.Background()
	b := newDiagBackend(t)
	owner, err := b.Store.CreateUser(ctx, "owner@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	deniedTarget, err := b.Store.CreateUser(ctx, "denied@example.test", "denied", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	allowedTarget, err := b.Store.CreateUser(ctx, "allowed@example.test", "allowed", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, _, err := b.Store.CreatePlayer(ctx, owner, "Owned")
	if err != nil {
		t.Fatal(err)
	}
	guard := fmt.Sprintf(`
skin.guards.on("player.owner.check", function (e) {
  var match = e.data.fromUID === %d && e.data.toUID === %d && e.playerName === "Owned" && e.playerId === %d;
  return {allow: !match, message: "owner change blocked", code: "test.blocked"};
}, {onError: "deny"});
`, owner, deniedTarget, pid)
	newPlayerEventsHost(t, b, guard)

	transfer := func(target int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(fmt.Sprintf(`{"uid":%d}`, target)))
		req.SetPathValue("pid", strconv.FormatInt(pid, 10))
		rec := httptest.NewRecorder()
		b.handleAdminPlayerOwner(rec, req)
		return rec
	}
	if rec := transfer(deniedTarget); rec.Code != http.StatusForbidden {
		t.Fatalf("guarded transfer status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if p, err := b.Store.PlayerByID(ctx, pid); err != nil || p.UID != owner {
		t.Fatalf("guarded transfer changed owner: %+v err=%v", p, err)
	}
	if rec := transfer(allowedTarget); rec.Code != http.StatusOK {
		t.Fatalf("allowed transfer status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if p, err := b.Store.PlayerByID(ctx, pid); err != nil || p.UID != allowedTarget {
		t.Fatalf("allowed transfer owner = %+v err=%v", p, err)
	}
}
