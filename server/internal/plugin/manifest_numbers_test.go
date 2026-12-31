package plugin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestManifestFieldsExactNumbers(t *testing.T) {
	fields := func(value string) map[string]any {
		t.Helper()
		m := Manifest{Config: &ConfigSpec{Schema: json.RawMessage(`{"properties":{"x":{"enum":[` + value + `]}}}`)}}
		got, err := manifestFields(m)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, tc := range []struct {
		a, b  string
		equal bool
	}{
		{"1e-3", "0.001", true},
		{"-0", "0", true},
		{"1.50", "1.5", true},
		{"1.50E+01", "15", true},
		{"9007199254740993", "9007199254740992", false},
		{"9007199254740993", "90071992547409930e-1", true},
		{"1e-3", "1e-4", false},
		{"1.0000000000000001", "1", false},
		{"1", `"1"`, false},
		{"-1.5", "1.5", false},
		{"1e1000000000", "10e999999999", true},
		{"1e-1000000000", "0", false},
		{"1e" + strings.Repeat("9", 4096), "2e" + strings.Repeat("9", 4096), false},
	} {
		if got := reflect.DeepEqual(fields(tc.a), fields(tc.b)); got != tc.equal {
			t.Errorf("%.40s vs %.40s: equal=%t", tc.a, tc.b, got)
		}
	}
}
