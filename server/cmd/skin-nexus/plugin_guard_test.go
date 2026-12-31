package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/dialect"
	"skin-nexus/server/internal/migrate"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
)

type bridgeIdentity int64

func (id bridgeIdentity) ResolveBearer(context.Context, string) (*plugin.SessionIdentity, error) {
	return &plugin.SessionIdentity{ID: int64(id)}, nil
}

func TestRouteRenameInvokesOwnGuardAndCloses(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open("sqlite", ":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := migrate.ApplySQLDirTracked(st.DB(), filepath.Join("..", "..", "migrations"), dialect.SQLite); err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateUserAdmin(ctx, "bridge@example.org", "bridge", "", 2)
	if err != nil {
		t.Fatal(err)
	}
	pid, uuid, err := st.CreatePlayer(ctx, uid, "Original")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "bridge")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for file, data := range map[string]string{
		"plugin.json": `{"name":"bridge","version":"1.0.0","hookApi":2,"entrypoint":"index.js",
			"permissions":["http:routes:bearer","players:write","auth:guards"],
			"routes":[{"method":"POST","path":"/rename","tier":"bearer"}]}`,
		"index.js": `
			skin.guards.on("player.rename.check", function(e) {
				if (e.playerName === "Timeout") { while (true) {} }
				return {allow:e.playerName !== "Denied", message:"denied by guard"};
			}, {onError:"deny", timeoutMS:20});
			skin.guards.on("player.rename.check", function(e) {
				if (e.playerName === "Allowed") throw new Error("optional");
				return true;
			}, {onError:"allow"});
			skin.route("POST", "/rename", function(r) {
				return skin.players.rename(r.body.pid, r.body.name);
			});`,
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := plugin.NewHost(plugin.RuntimeConfig{Dir: dir, BearerResolver: bridgeIdentity(uid)})
	defer func() {
		done := make(chan error, 1)
		go func() { done <- m.Close() }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("plugin Close blocked on route or guard")
		}
	}()
	m.SetAccountService(pluginAccount{svc: &account.Service{Store: st, CheckGuard: m.CheckGuard}, signer: m.PluginSigner})
	if err := m.Load(dir); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "bridge"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Denied", "Timeout", "Allowed"} {
		r := httptest.NewRequest("POST", "/api/plugins/bridge/rename", strings.NewReader(fmt.Sprintf(`{"pid":%d,"name":%q}`, pid, name)))
		r.Header.Set("Authorization", "Bearer placeholder")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { m.Handler().ServeHTTP(rec, r); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("route blocked calling guard", name)
		}
		var result struct {
			OK    bool
			Error struct{ Code string }
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.OK != (name == "Allowed") || !result.OK && result.Error.Code != account.CodeForbidden {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
		want := "Original"
		if result.OK {
			want = name
		}
		if got, err := st.PlayerByID(ctx, pid); err != nil || got.Name != want || got.UUID != uuid {
			t.Fatalf("after %s: %+v %v", name, got, err)
		}
	}
}
