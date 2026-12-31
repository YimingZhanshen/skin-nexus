package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"skin-nexus/server/internal/i18n"
)

// The scene list is typed by hand, so a rejected one has to say which line.
func TestGroupPhotoScenesNamesTheBadLine(t *testing.T) {
	b := newDiagBackend(t)
	put := func(value string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"key": "group_photo_scenes", "value": value})
		rec := httptest.NewRecorder()
		b.handleSettingsPut(rec, httptest.NewRequest(http.MethodPut, "/api/admin/v1/settings", strings.NewReader(string(body))))
		return rec
	}

	good := "Square | https://img.example/day.jpg | day"
	if rec := put(good); rec.Code != http.StatusOK {
		t.Fatalf("valid list = %d %s", rec.Code, rec.Body.String())
	}
	rec := put(good + "\nPark | javascript:alert(1)")
	var got struct {
		Code string `json:"code"`
		Line int    `json:"line"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadRequest || got.Code != i18n.MsgPhotoSceneLine || got.Line != 2 {
		t.Fatalf("bad second line = %d %s", rec.Code, rec.Body.String())
	}
	// Blank lines above the list are lines in the box too, however they end.
	for value, line := range map[string]int{"\n\n" + good + "\nPark | ftp://x": 4, "\r\n \r\nPark | ftp://x\r\n": 3} {
		got.Line = 0
		if err := json.Unmarshal(put(value).Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Line != line {
			t.Errorf("%q: line = %d, want %d", value, got.Line, line)
		}
	}
	if stored, _, _ := b.Store.GetOption(context.Background(), "group_photo_scenes"); stored != good {
		t.Errorf("a rejected list replaced the stored one: %q", stored)
	}
}
