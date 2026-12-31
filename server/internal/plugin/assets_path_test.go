package plugin

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"testing"
)

func TestInjectedAssetRevalidatesWhenThemeChanges(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "ui"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ui", "page.html"), []byte("<html><head></head></html>"), 0644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{instances: map[string]*instance{"demo": {enabled: true, info: Info{Manifest: Manifest{UI: &UISpec{Assets: "ui/"}}, Dir: root}}}}
	fragment := "<style>old</style>"
	h := m.AssetHandler(func(context.Context) string { return fragment })
	read := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/plugin-assets/demo/page.html", nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	first := read("")
	tag := first.Header().Get("ETag")
	if tag == "" || first.Code != 200 || read(tag).Code != 304 {
		t.Fatal("unchanged injected asset")
	}
	fragment = "<style>new</style>"
	if w := read(tag); w.Code != 200 || w.Header().Get("ETag") == tag || !strings.Contains(w.Body.String(), fragment) {
		t.Fatal("stale theme")
	}
}

func TestAssetRootBoundaries(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "ui", "nested")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "页面.html"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{instances: map[string]*instance{"demo": {enabled: true, info: Info{Manifest: Manifest{UI: &UISpec{Assets: "ui/"}}, Dir: root}}}}
	h := m.AssetHandler(nil)
	check := func(t *testing.T, p string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/plugin-assets/demo/"+p, nil))
		if w.Code != status {
			t.Fatalf("%s: got %d want %d", p, w.Code, status)
		}
	}
	check(t, "nested/页面.html", 200)
	for _, p := range []string{"nested", "nested/%2e%2e/nested/页面.html", "%2E%2E/nested/页面.html", "nested%5C页面.html", "nested/页面.html:stream", "nested/%00"} {
		check(t, p, 404)
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(root, filepath.Join(root, "ui", "link")); err != nil {
			if errors.Is(err, fs.ErrPermission) || (goruntime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314))) {
				t.Skip("host does not permit symlinks")
			}
			t.Fatal(err)
		}
		check(t, "link/ui/nested/页面.html", 404)
	})
}
