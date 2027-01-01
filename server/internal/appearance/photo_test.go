package appearance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"skin-nexus/server/internal/theme"
)

func TestParsePhotoScenesMergesSkiesByName(t *testing.T) {
	got, err := ParsePhotoScenes("Square | https://img.example/day.jpg | day\r\n\n广场｜/uploads/plaza.webp｜雨天\nSquare | https://img.example/any.jpg\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Square" || got[1].Name != "广场" {
		t.Fatalf("scenes = %+v", got)
	}
	if got[0].Images["day"] != "https://img.example/day.jpg" || got[0].Images["any"] != "https://img.example/any.jpg" {
		t.Errorf("one name should be one scene under several skies: %+v", got[0])
	}
	if got[1].Images["rain"] != "/uploads/plaza.webp" {
		t.Errorf("full-width bar or Chinese sky name not understood: %+v", got[1])
	}
	if none, err := ParsePhotoScenes(" \n "); err != nil || len(none) != 0 {
		t.Errorf("empty setting = %v, %v", none, err)
	}
}

func TestParsePhotoScenesRefusesBadLines(t *testing.T) {
	for name, text := range map[string]string{
		"no address":       "Square",
		"no name":          " | https://img.example/a.jpg",
		"too many columns": "Square | https://img.example/a.jpg | day | x",
		"unknown sky":      "Square | https://img.example/a.jpg | noon",
		"same sky twice":   "Square | /a.jpg | day\nSquare | /b.jpg | day",
		"script address":   "Square | javascript:alert(1)",
		"data address":     "Square | data:image/png;base64,AAAA",
		"other host":       "Square | //evil.example/a.jpg",
		"backslash host":   `Square | /\evil.example/a.jpg`,
		"credentials":      "Square | https://user:pw@img.example/a.jpg",
		"relative":         "Square | a.jpg",
		"long name":        strings.Repeat("名", 41) + " | /a.jpg",
	} {
		if _, err := ParsePhotoScenes(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var many strings.Builder
	for i := range theme.MaxPhotoScenes + 1 {
		many.WriteString(strings.Repeat("a", i+1) + " | /a.jpg\n")
	}
	if _, err := ParsePhotoScenes(many.String()); err == nil {
		t.Error("an unbounded list was accepted")
	}
}

func TestGroupPhotoIsOffByDefaultAndMergesThePack(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "scenes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const man = `{"id":"scenes","name":"Scenes","version":"1.0.0","inject":{},"photo_scenes":[{"name":"Pack","images":{"any":"a.webp"}}]}`
	for name, body := range map[string]string{"theme.json": man, "a.webp": "x"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := theme.NewRegistry(root, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	kv := map[string]string{"active_theme": "scenes", "group_photo_scenes": "Own | /own.jpg"}
	if gp := NewEngine(&fakeOpts{kv: kv}, reg).GroupPhoto(ctx); gp != nil {
		t.Fatalf("scenes alone switched the page on: %+v", gp)
	}
	kv["group_photo_enabled"] = "1"
	gp := NewEngine(&fakeOpts{kv: kv}, reg).GroupPhoto(ctx)
	if gp == nil || len(gp.Scenes) != 2 || gp.Scenes[0].Name != "Own" || gp.Scenes[1].Images["any"] != "/theme-assets/scenes/1.0.0/a.webp" {
		t.Fatalf("group photo = %+v, want the site's scene first, then the pack's", gp)
	}
	// Switched on with nothing configured is a working page, not an error.
	bare := NewEngine(&fakeOpts{kv: map[string]string{"group_photo_enabled": "1", "group_photo_scenes": "broken by hand"}}, reg).GroupPhoto(ctx)
	if bare == nil || bare.Scenes == nil || len(bare.Scenes) != 0 {
		t.Errorf("bare = %+v, want an empty list", bare)
	}
}
