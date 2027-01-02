package plugin

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// launcherErrAccount lets a test choose the account error a launcher route
// receives and records every texture assignment the plugin forwards.
type launcherErrAccount struct {
	*fakeAccount
	setErr   error
	setCalls []int64
}

func (a *launcherErrAccount) SetTexture(ctx context.Context, uid, pid int64, kind string, tid int64, meta AccountCallMeta) (PlayerView, error) {
	a.setCalls = append(a.setCalls, tid)
	if a.setErr != nil {
		return PlayerView{}, a.setErr
	}
	return a.fakeAccount.SetTexture(ctx, uid, pid, kind, tid, meta)
}

func newLauncherErrHost(t *testing.T, acc AccountService) *Manager {
	t.Helper()
	root := filepath.Join("testdata")
	m := NewHost(RuntimeConfig{
		Dir: root, HostVersion: "0.4.0",
		BearerResolver: fakeBearerResolver{}, Account: acc,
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

// The plugin's HTTP status must agree with account.Error.Status() (plus the
// bridge's own account.required/account.unavailable), never collapse a 4xx
// domain error into a generic 500. Structured details must survive the hop.
func TestLauncherAPIErrorStatusesMatchHost(t *testing.T) {
	cases := []struct {
		code    string
		status  int
		details map[string]any
	}{
		{code: "player.not_found", status: 404},
		{code: "library.not_found", status: 404},
		{code: "texture.not_found", status: 404},
		{code: "player.limit", status: 403},
		{code: "texture.not_owned", status: 403},
		{code: "account.forbidden", status: 403},
		{code: "texture.violation_reupload", status: 403},
		{code: "player.name_taken", status: 409},
		{code: "texture.duplicate_public", status: 409, details: map[string]any{
			"textureId": float64(7), "url": "https://skin.test/skinlib/7",
		}},
		{code: "texture.in_use", status: 409, details: map[string]any{
			"players": []any{"Steve"}, "playerCount": float64(1),
			"closets": []any{"Alex"}, "avatars": []any{},
		}},
		{code: "texture.busy", status: 409},
		{code: "common.conflict", status: 409},
		{code: "player.name_invalid", status: 400},
		{code: "texture.invalid", status: 400},
		{code: "texture.type_mismatch", status: 400},
		{code: "texture.source_url_required", status: 400},
		{code: "texture.source_url_invalid", status: 400},
		{code: "texture.dimensions_invalid", status: 400, details: map[string]any{
			"width": float64(100), "height": float64(100), "type": "skin",
		}},
		{code: "texture.pixel_bomb", status: 400},
		{code: "texture.metadata_invalid", status: 400},
		{code: "texture.model_invalid", status: 400},
		{code: "texture.source_invalid", status: 400},
		{code: "texture.too_large", status: 413},
		{code: "account.required", status: 401},
		{code: "account.unavailable", status: 503},
		{code: "internal", status: 500},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			acc := &launcherErrAccount{fakeAccount: &fakeAccount{}, setErr: &AccountError{
				Code: tc.code, Message: "boom:" + tc.code, Details: tc.details,
			}}
			m := newLauncherErrHost(t, acc)
			rec := bearerReqPath(m, "PUT", "/api/plugins/launcher-api/v1/players/1/skin", "Bearer good", "application/json", `{"textureId":12}`)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.status, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v; body=%s", err, rec.Body.String())
			}
			if body["error"] != tc.code || body["message"] != "boom:"+tc.code {
				t.Fatalf("envelope = %v, want error/message for %s", body, tc.code)
			}
			for k, want := range tc.details {
				if !reflect.DeepEqual(body[k], want) {
					t.Fatalf("detail %q = %#v, want %#v; body=%s", k, body[k], want, rec.Body.String())
				}
			}
			if len(tc.details) == 0 {
				if _, ok := body["details"]; ok {
					t.Fatalf("unexpected details object in body: %s", rec.Body.String())
				}
			}
		})
	}
}

// textureId is a JSON integer >= 0 in the OpenAPI contract. Anything else must
// be rejected, never coerced to 0 (which clears the slot) or NaN.
func TestLauncherAPITextureIDRejectsCoercibleValues(t *testing.T) {
	generic := "PNG body or textureId required"
	cases := []struct {
		name  string
		path  string
		body  string
		error string
	}{
		{"null", "skin", `{"textureId":null}`, "textureId must be a non-negative integer"},
		{"string", "skin", `{"textureId":"12"}`, "textureId must be a non-negative integer"},
		{"empty string", "skin", `{"textureId":""}`, "textureId must be a non-negative integer"},
		{"non numeric string", "skin", `{"textureId":"abc"}`, "textureId must be a non-negative integer"},
		{"fraction", "skin", `{"textureId":1.5}`, "textureId must be a non-negative integer"},
		{"negative", "skin", `{"textureId":-1}`, "textureId must be a non-negative integer"},
		{"boolean", "skin", `{"textureId":true}`, "textureId must be a non-negative integer"},
		{"array", "cape", `{"textureId":[]}`, "textureId must be a non-negative integer"},
		{"object", "cape", `{"textureId":{}}`, "textureId must be a non-negative integer"},
		{"unsafe integer", "skin", `{"textureId":9007199254740992}`, "textureId must be a non-negative integer"},
		{"missing textureId", "skin", `{}`, generic},
		{"array body", "cape", `[12]`, generic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := &launcherErrAccount{fakeAccount: &fakeAccount{}}
			m := newLauncherErrHost(t, acc)
			path := "/api/plugins/launcher-api/v1/players/1/" + tc.path
			rec := bearerReqPath(m, "PUT", path, "Bearer good", "application/json", tc.body)
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"error":"texture.invalid"`) || !strings.Contains(rec.Body.String(), tc.error) {
				t.Fatalf("body = %s, want texture.invalid with %q", rec.Body.String(), tc.error)
			}
			if len(acc.setCalls) != 0 {
				t.Fatalf("SetTexture called with %v; invalid textureId must not reach the host", acc.setCalls)
			}
		})
	}
}

func TestLauncherAPITextureIDAcceptsIntegers(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
		want int64
	}{
		{"assign", "skin", `{"textureId":12}`, 12},
		{"assign cape", "cape", `{"textureId":34}`, 34},
		{"explicit zero clears", "skin", `{"textureId":0}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := &launcherErrAccount{fakeAccount: &fakeAccount{}}
			m := newLauncherErrHost(t, acc)
			path := "/api/plugins/launcher-api/v1/players/1/" + tc.path
			rec := bearerReqPath(m, "PUT", path, "Bearer good", "application/json", tc.body)
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if len(acc.setCalls) != 1 || acc.setCalls[0] != tc.want {
				t.Fatalf("SetTexture calls = %v, want [%d]", acc.setCalls, tc.want)
			}
		})
	}
}
