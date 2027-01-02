package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func newLauncherErrorHost(t *testing.T, acct AccountService) *Manager {
	t.Helper()
	root := filepath.Join("testdata")
	m := NewHost(RuntimeConfig{
		Dir: root, HostVersion: "0.4.0",
		BearerResolver: fakeBearerResolver{}, Account: acct,
	})
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(context.Background(), "launcher-api"); err != nil {
		t.Fatal(err)
	}
	return m
}

type failingAccount struct {
	*fakeAccount
	err error
}

func (f *failingAccount) Account(ctx context.Context, uid int64) (AccountView, error) {
	if f.err != nil {
		return AccountView{}, f.err
	}
	return f.fakeAccount.Account(ctx, uid)
}

// An unconfigured account bridge must be reported as the documented
// account.unavailable result so launcher-api can answer 503 with its normal
// error envelope instead of the runtime's generic exception response.
func TestLauncherAccountUnavailableEnvelope(t *testing.T) {
	m := newLauncherErrorHost(t, nil)
	rec := bearerReqPath(m, "GET", "/api/plugins/launcher-api/v1/account", "Bearer good", "", "")
	if rec.Code != 503 {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	if payload["error"] != "account.unavailable" {
		t.Fatalf("error = %v, want account.unavailable; body=%s", payload["error"], rec.Body.String())
	}
	if msg, _ := payload["message"].(string); msg != "account bridge is not configured" {
		t.Fatalf("message = %q", msg)
	}
}

// Unexpected host errors stay in the server-side plugin log; the public
// response carries only the generic internal error.
func TestLauncherInternalErrorIsOpaqueAndLogged(t *testing.T) {
	const secret = "sql: connection refused to 10.0.0.5:3306"
	m := newLauncherErrorHost(t, &failingAccount{fakeAccount: &fakeAccount{}, err: errors.New(secret)})
	rec := bearerReqPath(m, "GET", "/api/plugins/launcher-api/v1/account", "Bearer good", "", "")
	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	if payload["error"] != "internal" || payload["message"] != "internal error" {
		t.Fatalf("payload = %v, want generic internal error", payload)
	}
	if strings.Contains(rec.Body.String(), "connection refused") || strings.Contains(rec.Body.String(), "10.0.0.5") {
		t.Fatalf("internal detail leaked to client: %s", rec.Body.String())
	}

	inst := m.instances["launcher-api"]
	if inst == nil || inst.rt == nil {
		t.Fatalf("launcher-api runtime not found")
	}
	inst.rt.mu.Lock()
	logs := strings.Join(inst.rt.logs, "\n")
	inst.rt.mu.Unlock()
	if !strings.Contains(logs, secret) {
		t.Fatalf("internal error was not recorded server-side; logs=%q", logs)
	}
}

const bridgeProbeManifest = `{
  "name": "probe",
  "version": "1.0.0",
  "hookApi": 2,
  "entrypoint": "index.js",
  "permissions": %s,
  "routes": [
    {"method": "GET", "path": "/pub", "tier": "public"},
    {"method": "GET", "path": "/who", "tier": "bearer"}
  ]
}`

const bridgeProbeScript = `
skin.route("GET", "/pub", function () { return skin.account.get(); });
skin.route("GET", "/who", function () { return skin.account.get(); });
`

func newBridgeProbeHost(t *testing.T, permissions string) *Manager {
	t.Helper()
	root := t.TempDir()
	writePlugin(t, root, "probe", strings.Replace(bridgeProbeManifest, "%s", permissions, 1), bridgeProbeScript)
	m := NewHost(RuntimeConfig{Dir: root, HostVersion: "0.4.0", BearerResolver: fakeBearerResolver{}, Account: &fakeAccount{}})
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Load(root); err != nil {
		t.Fatal(err)
	}
	if err := m.Enable(context.Background(), "probe"); err != nil {
		t.Fatal(err)
	}
	return m
}

func decodeBridgeResult(t *testing.T, body []byte) (code, message string) {
	t.Helper()
	var payload struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("bridge result is not JSON: %v (%s)", err, body)
	}
	if payload.OK {
		t.Fatalf("bridge unexpectedly succeeded: %s", body)
	}
	return payload.Error.Code, payload.Error.Message
}

// Missing account permission and calls from unauthenticated routes return
// structured bridge errors ({ok:false,error:{code,message}}) instead of
// aborting the whole route handler with a runtime exception.
func TestAccountBridgeStructuredFailures(t *testing.T) {
	t.Run("missing permission", func(t *testing.T) {
		m := newBridgeProbeHost(t, `["http:routes","http:routes:bearer"]`)
		rec := bearerReqPath(m, "GET", "/api/plugins/probe/who", "Bearer good", "", "")
		if rec.Code != 200 {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		code, msg := decodeBridgeResult(t, rec.Body.Bytes())
		if code != "account.forbidden" || !strings.Contains(msg, "account:read") {
			t.Fatalf("code=%q message=%q", code, msg)
		}
	})
	t.Run("unauthenticated route", func(t *testing.T) {
		m := newBridgeProbeHost(t, `["http:routes","account:read","http:routes:bearer"]`)
		rec := bearerReqPath(m, "GET", "/api/plugins/probe/pub", "", "", "")
		if rec.Code != 200 {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		code, msg := decodeBridgeResult(t, rec.Body.Bytes())
		if code != "account.required" || msg != "authenticated route required" {
			t.Fatalf("code=%q message=%q", code, msg)
		}
	})
}
