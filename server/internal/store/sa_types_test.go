package store

// The raw sql.NullTime struct shape ({Time,Valid}) used to leak into every
// owner-facing JSON response; the portal then rendered "[object Object]" for
// bans and credential timestamps. The API shape is null or RFC3339.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNullTimeJSONShape(t *testing.T) {
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	payload, err := json.Marshal(map[string]any{
		"ban":    SAServerBan{ExpiresAt: NullTimeOf(at)},
		"cred":   SACredential{},
		"tenant": SATenant{DeletedAt: NullTime{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(payload)
	if strings.Contains(text, `"Valid"`) || strings.Contains(text, `"Time"`) {
		t.Fatalf("raw sql.NullTime shape leaked into JSON: %s", text)
	}
	var out struct {
		Ban struct {
			ExpiresAt any `json:"expiresAt"`
		} `json:"ban"`
		Cred struct {
			ExpiresAt  any `json:"expiresAt"`
			LastUsedAt any `json:"lastUsedAt"`
		} `json:"cred"`
		Tenant struct {
			DeletedAt any `json:"deletedAt"`
		} `json:"tenant"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.Ban.ExpiresAt, at.UTC().Format(time.RFC3339); got != want {
		t.Fatalf("ban expiresAt = %v, want %s", got, want)
	}
	if out.Cred.ExpiresAt != nil || out.Cred.LastUsedAt != nil {
		t.Fatalf("absent credential timestamps = %v/%v, want null/null", out.Cred.ExpiresAt, out.Cred.LastUsedAt)
	}
	if out.Tenant.DeletedAt != nil {
		t.Fatalf("absent deletedAt = %v, want null", out.Tenant.DeletedAt)
	}
}
