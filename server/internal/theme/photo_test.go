package theme

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scenePack() Manifest {
	return Manifest{ID: "scenes", Name: "Scenes", Version: "1.2.0", PhotoScenes: []PhotoScene{{
		Name: "Square", Images: map[string]string{"day": "square-day.webp", "any": "square.png"},
		Spots: []PhotoSpot{{X: .4, Y: .9, H: .3}}, Zoom: .8,
	}}}
}

// A pack may carry nothing but scenes. It injects no stylesheet, so the four
// skies stay on: sky-boot.js steps aside only for a /theme-assets/ stylesheet.
func TestScenesOnlyPackLoadsAndInjectsNothing(t *testing.T) {
	dir := t.TempDir()
	pack := filepath.Join(dir, "scenes")
	if err := os.MkdirAll(pack, 0o755); err != nil {
		t.Fatal(err)
	}
	const doc = `{"id":"scenes","name":"Scenes","version":"1.2.0","inject":{},
	  "photo_scenes":[{"name":"Square","images":{"day":"square-day.webp"},"spots":[{"x":0.4,"y":0.9,"h":0.3}]}]}`
	if err := os.WriteFile(filepath.Join(pack, "theme.json"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(dir, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Get("scenes"); err == nil {
		t.Error("a pack without its picture was loaded")
	}
	if err := os.WriteFile(filepath.Join(pack, "square-day.webp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reg.Rescan(); err != nil {
		t.Fatal(err)
	}
	th, err := reg.Get("scenes")
	if err != nil {
		t.Fatalf("a scenes-only pack was skipped: %v", err)
	}
	if head := th.HeadHTML(); head != "" {
		t.Errorf("a scenes-only pack injected %q", head)
	}
	got := th.PhotoScenes()
	if len(got) != 1 || got[0].Images["day"] != "/theme-assets/scenes/1.2.0/square-day.webp" || got[0].Spots[0].H != .3 {
		t.Errorf("scenes = %+v", got)
	}
	if th.Manifest.PhotoScenes[0].Images["day"] != "square-day.webp" {
		t.Error("resolving the URLs rewrote the manifest")
	}
}

func TestPhotoSceneValidation(t *testing.T) {
	if err := Validate(scenePack(), "scenes", "0.7.0"); err != nil {
		t.Fatalf("a good pack was refused: %v", err)
	}
	for name, breakIt := range map[string]func(*Manifest){
		"nothing at all":       func(m *Manifest) { m.PhotoScenes = nil },
		"no name":              func(m *Manifest) { m.PhotoScenes[0].Name = " " },
		"no image":             func(m *Manifest) { m.PhotoScenes[0].Images = nil },
		"unknown sky":          func(m *Manifest) { m.PhotoScenes[0].Images = map[string]string{"noon": "a.png"} },
		"foreign URL":          func(m *Manifest) { m.PhotoScenes[0].Images["day"] = "https://cdn.example/a.png" },
		"path outside":         func(m *Manifest) { m.PhotoScenes[0].Images["day"] = "../a.png" },
		"not a picture":        func(m *Manifest) { m.PhotoScenes[0].Images["day"] = "a.html" },
		"scriptable svg":       func(m *Manifest) { m.PhotoScenes[0].Images["day"] = "a.svg" },
		"spot off the picture": func(m *Manifest) { m.PhotoScenes[0].Spots[0].X = 1.2 },
		"NaN spot":             func(m *Manifest) { m.PhotoScenes[0].Spots[0].Y = math.NaN() },
		"zoom too far":         func(m *Manifest) { m.PhotoScenes[0].Zoom = .1 },
		"too many spots":       func(m *Manifest) { m.PhotoScenes[0].Spots = make([]PhotoSpot, MaxPhotoSpots+1) },
		"too many scenes": func(m *Manifest) {
			m.PhotoScenes = manyScenes(MaxPhotoScenes + 1)
		},
	} {
		m := scenePack()
		breakIt(&m)
		if err := Validate(m, "scenes", "0.7.0"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func manyScenes(n int) []PhotoScene {
	out := make([]PhotoScene, n)
	for i := range out {
		out[i] = PhotoScene{Name: strings.Repeat("a", i+1), Images: map[string]string{"any": "a.png"}}
	}
	return out
}
