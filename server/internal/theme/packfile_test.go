package theme

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const logoManifest = `{"id":"campus","name":"C","version":"1.0.0","inject":{},"brand_logo":"logo.png"}`

func scan(t *testing.T, root string) *Registry {
	t.Helper()
	reg, err := NewRegistry(root, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}
}

// A case-insensitive file system must not accept what Linux would refuse.
func TestPackFileNamesMatchExactly(t *testing.T) {
	root := t.TempDir()
	writePack(t, root, "campus", logoManifest, map[string]string{"Logo.png": "x"})
	if _, err := scan(t, root).Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a pack whose logo differs in case: %v, want ErrNotFound", err)
	}

	writePack(t, root, "dark", okManifest, map[string]string{"style.css": "body{}", "Preview.png": "x"})
	if _, err := scan(t, root).ResolveAsset("dark", "preview.png"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an asset that differs in case: %v, want ErrNotFound", err)
	}

	dir := filepath.Join(root, "caps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Theme.json"), []byte(`{"id":"caps","name":"C","version":"1.0.0","inject":{"css":["a.css"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := scan(t, root).Get("caps"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Theme.json was read as theme.json: %v", err)
	}
}

func TestPackDirectoryIsNotAFile(t *testing.T) {
	root := t.TempDir()
	writePack(t, root, "campus", logoManifest, nil)
	if err := os.Mkdir(filepath.Join(root, "campus", "logo.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := scan(t, root).Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a directory passed for the logo: %v", err)
	}
}

func TestPackSymlinksAreRefused(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, []byte(":root{--bg:#123456}"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePack(t, root, "campus", logoManifest, nil)
	symlink(t, outside, filepath.Join(root, "campus", "logo.png"))
	if _, err := scan(t, root).Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a linked logo loaded: %v", err)
	}

	// Links that appear after the scan are refused when they are asked for.
	writePack(t, root, "dark", okManifest, map[string]string{"style.css": "body{}"})
	reg := scan(t, root)
	style := filepath.Join(root, "dark", "style.css")
	if err := os.Remove(style); err != nil {
		t.Fatal(err)
	}
	symlink(t, outside, style)
	if _, err := reg.ResolveAsset("dark", "style.css"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a linked asset was served: %v", err)
	}
	th, err := reg.Get("dark")
	if err != nil {
		t.Fatal(err)
	}
	if css, bg := th.TokenStyle(), th.TokenMap()["--bg"]; css != "" || bg != "" {
		t.Errorf("tokens were read through a link: %q %q", css, bg)
	}
}
