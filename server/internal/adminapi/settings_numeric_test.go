package adminapi

// settings_numeric_test.go — knobs whose store silently falls back on a bad
// value must reject the value at the write door, or the panel shows one number
// while the provider enforces another.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOIDCDeviceKnobsRejectNonPositiveIntegers(t *testing.T) {
	b := newDiagBackend(t)
	cases := []struct {
		key, value string
		want       int
		stored     string // expected option value after an accepted write
	}{
		{"oidc_device_lifetime", "abc", http.StatusBadRequest, ""},
		{"oidc_device_lifetime", "0", http.StatusBadRequest, ""},
		{"oidc_device_lifetime", "-30", http.StatusBadRequest, ""},
		{"oidc_device_lifetime", "600", http.StatusOK, "600"},
		{"oidc_device_poll_secs", "0", http.StatusBadRequest, ""},
		{"oidc_device_poll_secs", "5", http.StatusOK, "5"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/api/admin/v1/settings",
			strings.NewReader(`{"key":"`+tc.key+`","value":"`+tc.value+`"}`))
		b.handleSettingsPut(rec, r)
		if rec.Code != tc.want {
			t.Fatalf("PUT %s=%q = %d %s, want %d", tc.key, tc.value, rec.Code, rec.Body.String(), tc.want)
		}
		got, ok, err := b.Store.GetOption(context.Background(), tc.key)
		if err != nil {
			t.Fatalf("read %s: %v", tc.key, err)
		}
		if tc.want == http.StatusOK {
			if !ok || got != tc.stored {
				t.Fatalf("stored %s = %q/%v, want %q", tc.key, got, ok, tc.stored)
			}
		} else if ok && got == tc.value {
			t.Fatalf("rejected value %q was still stored for %s", tc.value, tc.key)
		}
	}
}
