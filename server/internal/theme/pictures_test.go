package theme

import (
	"os"
	"strings"
	"testing"
)

const dressed = `{
  "id": "campus", "name": "Campus", "version": "1.1.0", "inject": {},
  "landing_backgrounds": {
    "day": "field-day.webp",
    "night": "field-night.webp"
  },
  "brand_logo": "logo.png"
}`

func TestPicturesAloneMakeAPack(t *testing.T) {
	for name, body := range map[string]string{
		"backgrounds": `"landing_backgrounds":{"rain":"a.webp"}`,
		"logo":        `"brand_logo":"a.png"`,
	} {
		doc := `{"id":"campus","name":"C","version":"1.0.0","inject":{},` + body + `}`
		if _, err := ValidatePack([]byte(doc), "campus", "0.7.0", func(string) (int64, bool) { return 1, true }); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	th := &Theme{Manifest: Manifest{ID: "campus", Version: "1.0.0"}}
	if th.LandingBackgrounds() != nil || th.BrandLogo() != "" {
		t.Error("a pack without pictures must report none")
	}
}

func TestPictureFaultsNameTheLine(t *testing.T) {
	files := map[string]int64{"field-day.webp": MaxLandingBackgroundBytes, "field-night.webp": 1, "logo.png": MaxBrandLogoBytes, "huge.png": MaxLandingBackgroundBytes + 1}
	size := func(f string) (int64, bool) { n, ok := files[f]; return n, ok }
	if _, err := ValidatePack([]byte(dressed), "campus", "0.7.0", size); err != nil {
		t.Fatalf("a good pack was refused: %v", err)
	}
	for name, c := range map[string]struct{ old, new, want string }{
		"missing background":     {"field-night.webp", "gone.webp", `line 5: landing_backgrounds: "gone.webp" is not in the pack`},
		"missing logo":           {"logo.png", "gone.png", `line 7: brand_logo: "gone.png" is not in the pack`},
		"background extension":   {"field-night.webp", "field-night.svg", "line 5: landing_backgrounds:"},
		"logo extension":         {"logo.png", "logo.svg", "line 7: brand_logo:"},
		"background in capitals": {"field-night.webp", "Field-Night.webp", "line 5: landing_backgrounds:"},
		"logo in capitals":       {"logo.png", "logo.PNG", "line 7: brand_logo:"},
		"sky in capitals":        {`"day": "field-day.webp",`, "\"DAY\": \"field-day.webp\",\n\"day\": \"field-day.webp\",", `line 4: landing_backgrounds: unknown sky "DAY"`},
		"any is not a sky here":  {`"night"`, `"any"`, `line 5: landing_backgrounds: unknown sky "any"`},
		"foreign address":        {"logo.png", "https://cdn.example/a.png", "line 7: brand_logo:"},
		"path outside":           {"field-night.webp", "../a.webp", "line 5: landing_backgrounds:"},
		"background too big":     {"field-night.webp", "huge.png", `line 5: landing_backgrounds: "huge.png" is 2049 KiB`},
		"logo too big":           {"logo.png", "huge.png", `line 7: brand_logo: "huge.png" is 2049 KiB`},
		"wrong type":             {`"logo.png"`, `["logo.png"]`, "line 7:"},
	} {
		doc := strings.Replace(dressed, c.old, c.new, 1)
		_, err := ValidatePack([]byte(doc), "campus", "0.7.0", size)
		if err == nil || !strings.HasPrefix(err.Error(), "theme.json "+c.want) {
			t.Errorf("%s: error = %v, want %s", name, err, c.want)
		}
	}
}

// The sample pack goes through the same scan a deployment runs.
func TestSampleGalleryLoadsAndKeepsTheSkies(t *testing.T) {
	const dir = "../../../examples/themes"
	if _, err := os.Stat(dir); err != nil {
		t.Skip("examples are not part of this checkout")
	}
	reg, err := NewRegistry(dir, "0.7.0")
	if err != nil {
		t.Fatal(err)
	}
	th, err := reg.Get("sample-gallery")
	if err != nil {
		t.Fatal(err)
	}
	if head := th.HeadHTML(); head != "" {
		t.Errorf("the pack injects %q, which switches the four skies off", head)
	}
	bg := th.LandingBackgrounds()
	for _, sky := range LandingSkies {
		if want := "/theme-assets/sample-gallery/1.0.0/lighthouse-" + sky + ".webp"; bg[sky] != want {
			t.Errorf("%s = %q, want %q", sky, bg[sky], want)
		}
	}
	if got := th.BrandLogo(); got != "/theme-assets/sample-gallery/1.0.0/mark.png" {
		t.Errorf("logo = %q", got)
	}
	if n := len(th.PhotoScenes()); n != 4 {
		t.Errorf("%d photo scenes, want 4", n)
	}
}
