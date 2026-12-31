package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSPAAssetRevalidation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "assets", "script.js")
	if err := os.WriteFile(path, []byte("first"), 0644); err != nil {
		t.Fatal(err)
	}
	handler := gzipHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !serveSPAAsset(w, r, root, strings.TrimPrefix(r.URL.Path, "/")) {
			http.NotFound(w, r)
		}
	}))
	get := func(path, encoding, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Encoding", encoding)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	first := get("/assets/script.js", "gzip", "")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || first.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(tag, "W/") {
		t.Fatal(first.Code, first.Header())
	}
	for _, encoding := range []string{"gzip", "identity"} {
		w := get("/assets/script.js", encoding, tag)
		if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatal(w.Code, w.Header())
		}
	}
	if err := os.WriteFile(path, []byte("second"), 0644); err != nil {
		t.Fatal(err)
	}
	if w := get("/assets/script.js", "identity", tag); w.Code != 200 || w.Body.String() != "second" || w.Header().Get("ETag") == tag {
		t.Fatal(w.Code, w.Header())
	}
	for _, p := range []string{"/assets", "/assets/../assets/script.js", "/assets%5cscript.js", "/index.html"} {
		if w := get(p, "", ""); w.Code != 404 {
			t.Fatal(p, w.Code)
		}
	}
}

func TestColdRenderAdmissionBound(t *testing.T) {
	for range cap(renderAdmission) {
		renderAdmission <- struct{}{}
	}
	defer func() {
		for range cap(renderAdmission) {
			<-renderAdmission
		}
	}()
	d := &avatarDeps{}
	w := httptest.NewRecorder()
	d.writeRender(w, httptest.NewRequest("GET", "/avatar", nil), renderSpec{kind: "avatar", size: 128})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}
}
