package adminapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"skin-nexus/server/internal/plugin"
)

func TestAdminRenameGuardSnapshot(t *testing.T) {
	ctx := t.Context()
	b := newDiagBackend(t)
	uid, err := b.Store.CreateUser(ctx, "frozen@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, uuid, err := b.Store.CreatePlayer(ctx, uid, "Frozen")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dir := filepath.Join(root, "freeze")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"plugin.json": `{"name":"freeze","version":"1.0.0","hookApi":2,"entrypoint":"index.js","permissions":["auth:guards"]}`,
		"index.js":    `skin.guards.on("player.rename.check",p=>p.data.oldName!=="Frozen" || p.playerName!=="Later",{onError:"allow"})`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := plugin.NewHost(plugin.RuntimeConfig{Dir: root})
	defer m.Close()
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(ctx, "freeze"); err != nil {
		t.Fatal(err)
	}
	b.MountPlugins(PluginsDeps{Host: m})
	b.OnPlayerRenamed = func(string, string) { t.Error("unexpected rename notification") }
	req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"name":"Later"}`))
	req.SetPathValue("pid", strconv.FormatInt(pid, 10))
	rec := httptest.NewRecorder()
	b.handleAdminPlayerRename(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatal(rec.Code, rec.Body)
	}
	if p, err := b.Store.PlayerByID(ctx, pid); err != nil || p.Name != "Frozen" || p.UUID != uuid {
		t.Fatal(p, err)
	}
}

func TestAdminRenameUsesCommittedUUID(t *testing.T) {
	ctx := t.Context()
	b := newDiagBackend(t)
	uid, err := b.Store.CreateUser(ctx, "rename@example.test", "owner", "x", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	pid, old, err := b.Store.CreatePlayer(ctx, uid, "Before")
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Repeat("b", 32)
	if err := b.Store.ConvergeUUID(ctx, old, next); err != nil {
		t.Fatal(err)
	}
	var calls []string
	b.OnPlayerRenamed = func(uuid, name string) { calls = append(calls, uuid+" "+name) }
	rename := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"name":"After"}`))
		req.SetPathValue("pid", strconv.FormatInt(pid, 10))
		rec := httptest.NewRecorder()
		b.handleAdminPlayerRename(rec, req)
		return rec
	}
	// Simulate a real zero-drift violation inside the mutation. A check
	// outside the transaction could report the failure only after commit.
	if _, err := b.Store.DB().Exec(`CREATE TRIGGER force_drift AFTER UPDATE OF name ON uuid_map
		BEGIN UPDATE uuid_map SET uuid='11111111111111111111111111111111' WHERE player_id=NEW.player_id; END`); err != nil {
		t.Fatal(err)
	}
	if rec := rename(); rec.Code != http.StatusInternalServerError || len(calls) != 0 {
		t.Fatal(rec.Code, rec.Body, calls)
	}
	if p, err := b.Store.PlayerByID(ctx, pid); err != nil || p.UUID != next || p.Name != "Before" {
		t.Fatal("drift was committed", p, err)
	}
	if _, err := b.Store.DB().Exec("DROP TRIGGER force_drift"); err != nil {
		t.Fatal(err)
	}
	rec := rename()
	var result struct{ UUID string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.UUID != next || len(calls) != 1 || calls[0] != next+" After" {
		t.Fatal(rec.Code, rec.Body, calls)
	}
}
