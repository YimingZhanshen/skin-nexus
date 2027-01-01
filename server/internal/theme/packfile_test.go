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
	writePack(t, root, "dark", okManifest, map[string]string{"style.css": "body{}", "Preview.png": "x"})
	reg, err := NewRegistry(root, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ResolveAsset("dark", "preview.png"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an asset that differs in case: %v, want ErrNotFound", err)
	}
	if _, err := reg.ResolveAsset("dark", "style.css"); err != nil {
		t.Fatalf("an exact asset name was refused: %v", err)
	}

	// The brand logo is held to the same rule.
	writePack(t, root, "campus", logoManifest, map[string]string{"Logo.png": "x"})
	if _, err := scan(t, root).Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a pack whose logo differs in case: %v, want ErrNotFound", err)
	}

	dir := filepath.Join(root, "caps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Theme.json"), []byte(`{"id":"caps","name":"C","version":"1.0.0","inject":{"css":["style.css"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "style.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Get("caps"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Theme.json was read as theme.json: %v", err)
	}
}

func TestPackDirectoryIsNotAFile(t *testing.T) {
	root := t.TempDir()
	writePack(t, root, "dark", okManifest, nil)
	if err := os.Mkdir(filepath.Join(root, "dark", "preview.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory standing where the brand logo belongs is not a logo.
	writePack(t, root, "campus", logoManifest, nil)
	if err := os.Mkdir(filepath.Join(root, "campus", "logo.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(root, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ResolveAsset("dark", "preview.png"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a directory passed as an asset: %v", err)
	}
	if _, err := reg.Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a directory passed for the logo: %v", err)
	}
	// The manifest points at style.css; a directory with that name must not be
	// parsed as a stylesheet either.
	if err := os.Mkdir(filepath.Join(root, "dark", "style.css"), 0o755); err != nil {
		t.Fatal(err)
	}
	th, err := reg.Get("dark")
	if err != nil {
		t.Fatal(err)
	}
	if css, bg := th.TokenStyle(), th.TokenMap()["--bg"]; css != "" || bg != "" {
		t.Errorf("tokens were read from a directory: %q %q", css, bg)
	}
}

func TestPackSymlinksAreRefused(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.css")
	if err := os.WriteFile(outside, []byte(":root{--bg:#123456}"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideLogo := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outsideLogo, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A brand logo that is a link out of the pack must not load on scan.
	writePack(t, root, "campus", logoManifest, nil)
	symlink(t, outsideLogo, filepath.Join(root, "campus", "logo.png"))

	// Links that appear after the scan are refused when they are asked for.
	writePack(t, root, "dark", okManifest, map[string]string{"style.css": "body{}"})
	reg := scan(t, root)
	if _, err := reg.Get("campus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a linked logo loaded: %v", err)
	}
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

	// A manifest that is itself a link out of the pack must not load on scan.
	writePack(t, root, "linked", "", nil)
	if err := os.WriteFile(filepath.Join(outsideDir, "theme.json"), []byte(`{"id":"linked","name":"L","version":"1.0.0","inject":{"css":["style.css"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(outsideDir, "theme.json"), filepath.Join(root, "linked", "theme.json"))
	if err := os.WriteFile(filepath.Join(root, "linked", "style.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reg.Rescan(); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Get("linked"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a symlinked theme.json was loaded: %v", err)
	}
}

func TestPackFileRejectsNonRegularEntries(t *testing.T) {
	root := t.TempDir()
	const manifest = `{"id":"p","name":"P","version":"1.0.0","inject":{"css":["style.css"]}}`
	if err := os.WriteFile(filepath.Join(root, "theme.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := packFile(root, "theme.json"); !ok {
		t.Error("a regular file with an exact name was refused")
	}
	if _, ok := packFile(root, "Theme.json"); ok {
		t.Error("packFile accepted a different case on a case-insensitive file system")
	}
	if _, ok := packFile(root, "missing"); ok {
		t.Error("packFile accepted a missing file")
	}
}
