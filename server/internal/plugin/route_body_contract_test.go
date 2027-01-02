package plugin

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Malformed or non-single JSON bodies are client errors (400) with a stable
// plugin code; only a body that really exceeds the route limit is a 413.
func TestRouteBodyErrorClassification(t *testing.T) {
	m := newBinHost(t)
	cases := []struct {
		name        string
		path        string
		contentType string
		body        string
		wantStatus  int
		wantError   string
	}{
		{"truncated json", "/json", "application/json", `{"x":`, http.StatusBadRequest, "plugin.body_invalid"},
		{"trailing garbage", "/json", "application/json", `{"x":1} garbage`, http.StatusBadRequest, "plugin.body_invalid"},
		{"second json value", "/json", "application/json", `{"x":1}{"y":2}`, http.StatusBadRequest, "plugin.body_invalid"},
		{"malformed on base64 route", "/bin", "application/json", `[1,2`, http.StatusBadRequest, "plugin.body_invalid"},
		{"oversize json", "/json", "application/json", `{"x":"` + strings.Repeat("y", 2048) + `"}`, http.StatusRequestEntityTooLarge, "plugin.body_too_large"},
		{"oversize raw", "/json", "text/plain", strings.Repeat("x", 2048), http.StatusRequestEntityTooLarge, "plugin.body_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := binReq(m, tc.path, tc.contentType, []byte(tc.body))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("error body is not JSON: %v (%s)", err, rec.Body.String())
			}
			if payload["error"] != tc.wantError || payload["code"] != tc.wantError {
				t.Fatalf("error/code = %v/%v, want %q", payload["error"], payload["code"], tc.wantError)
			}
			if msg, _ := payload["message"].(string); msg == "" {
				t.Fatalf("missing message in %s", rec.Body.String())
			}
		})
	}
}

func TestRouteBodyTrailingWhitespaceStillAccepted(t *testing.T) {
	m := newBinHost(t)
	for _, body := range []string{`{"x":1}`, "{\n  \"x\": 1\n}\n", "  {\"x\":1}\t "} {
		rec := binReq(m, "/json", "application/json; charset=utf-8", []byte(body))
		if rec.Code != http.StatusOK {
			t.Fatalf("valid JSON body %q rejected: %d %s", body, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"x":1`) {
			t.Fatalf("handler did not receive parsed body: %s", rec.Body.String())
		}
	}
}

func TestRouteRawBodyStillAccepted(t *testing.T) {
	m := newBinHost(t)
	rec := binReq(m, "/json", "text/plain", []byte("plain body"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"plain body"`) {
		t.Fatalf("raw body = %d %s", rec.Code, rec.Body.String())
	}
}
