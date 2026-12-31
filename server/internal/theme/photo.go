package theme

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits for one list of group-photo scenes. A site or a pack that needs more
// is building an album, not a backdrop picker.
const (
	MaxPhotoScenes   = 12
	MaxPhotoSpots    = 3
	maxPhotoNameRune = 40
	maxPhotoNoteRune = 80
)

// PhotoSkies are the keys Images may use. "any" is the picture for every sky
// that has none of its own.
var PhotoSkies = []string{"day", "dusk", "rain", "night", "any"}

// PhotoScene is one backdrop for the group-photo page. In theme.json the
// images are file names inside the pack; everywhere else they are URLs.
type PhotoScene struct {
	Name   string            `json:"name"`
	Note   string            `json:"note,omitempty"`
	Images map[string]string `json:"images"`
	// Spots are where people stand; empty means the page's own three.
	Spots []PhotoSpot `json:"spots,omitempty"`
	// Zoom is the share of the picture's height that is used, counted from the
	// bottom edge. 0 means all of it.
	Zoom float64 `json:"zoom,omitempty"`
}

// PhotoSpot is a pair of feet on the picture, in shares of its width and
// height, and how tall a person is there, in shares of its height.
type PhotoSpot struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	H float64 `json:"h"`
}

// CheckPhotoScene validates everything that does not depend on where the
// images live.
func CheckPhotoScene(s PhotoScene) error {
	if strings.TrimSpace(s.Name) == "" || utf8.RuneCountInString(s.Name) > maxPhotoNameRune {
		return faultf([]string{"name"}, "a scene needs a name of at most %d characters", maxPhotoNameRune)
	}
	if utf8.RuneCountInString(s.Note) > maxPhotoNoteRune {
		return faultf([]string{"note"}, "scene %q: the note is limited to %d characters", s.Name, maxPhotoNoteRune)
	}
	if len(s.Images) == 0 {
		return faultf([]string{"images"}, "scene %q has no image", s.Name)
	}
	for _, sky := range slices.Sorted(maps.Keys(s.Images)) {
		if !isPhotoSky(sky) {
			return faultf([]string{"images", sky}, "scene %q: unknown sky %q (use %s)", s.Name, sky, strings.Join(PhotoSkies, "/"))
		}
	}
	if len(s.Spots) > MaxPhotoSpots {
		return faultf([]string{"spots", strconv.Itoa(MaxPhotoSpots)}, "scene %q: at most %d spots", s.Name, MaxPhotoSpots)
	}
	for i, p := range s.Spots {
		// Written as "inside" rather than "outside": NaN fails every comparison.
		if !(p.X >= 0 && p.X <= 1 && p.Y > 0 && p.Y <= 1 && p.H >= .05 && p.H <= 1) {
			return faultf([]string{"spots", strconv.Itoa(i)}, "scene %q: a spot is outside the picture", s.Name)
		}
	}
	if s.Zoom != 0 && !(s.Zoom >= .3 && s.Zoom <= 1) {
		return faultf([]string{"zoom"}, "scene %q: zoom must be between 0.3 and 1", s.Name)
	}
	return nil
}

func isPhotoSky(s string) bool {
	for _, k := range PhotoSkies {
		if k == s {
			return true
		}
	}
	return false
}

// checkContent is the "does this pack carry anything" rule plus the scene
// checks that need nothing but the manifest.
func checkContent(m Manifest) error {
	if m.Name == "" || m.Version == "" {
		return fmt.Errorf("name/version/inject are required")
	}
	if len(m.Inject.CSS) == 0 && len(m.Inject.JS) == 0 && len(m.PhotoScenes) == 0 &&
		len(m.LandingBackgrounds) == 0 && m.BrandLogo == "" {
		return fmt.Errorf("name/version/inject are required (a pack without inject must carry photo_scenes, landing_backgrounds or brand_logo)")
	}
	if len(m.PhotoScenes) > MaxPhotoScenes {
		return faultf([]string{"photo_scenes", strconv.Itoa(MaxPhotoScenes)}, "photo_scenes: at most %d scenes", MaxPhotoScenes)
	}
	for i, s := range m.PhotoScenes {
		at := []string{"photo_scenes", strconv.Itoa(i)}
		if err := CheckPhotoScene(s); err != nil {
			var bad *fault
			if errors.As(err, &bad) {
				at = append(at, bad.at...)
			}
			return faultf(at, "photo_scenes: %v", err)
		}
		for _, sky := range slices.Sorted(maps.Keys(s.Images)) {
			if f := s.Images[sky]; !fileRe.MatchString(f) || !photoFile(f) {
				return faultf(append(at, "images", sky), "photo_scenes: scene %q: %q is not a picture in this pack (png/jpg/webp, lower-case file name)", s.Name, f)
			}
		}
	}
	return checkPictures(m)
}

// checkPhotoFiles refuses a scene whose picture did not come with the pack: it
// would install cleanly and then show visitors a broken backdrop.
func checkPhotoFiles(m Manifest, has func(name string) bool) error {
	for i, s := range m.PhotoScenes {
		for _, sky := range slices.Sorted(maps.Keys(s.Images)) {
			if f := s.Images[sky]; !has(f) {
				return faultf([]string{"photo_scenes", strconv.Itoa(i), "images", sky}, "photo_scenes: scene %q: %q is not in the pack", s.Name, f)
			}
		}
	}
	return nil
}

func photoFile(name string) bool {
	switch path.Ext(name) {
	case ".png", ".jpg", ".jpeg", ".webp":
		return true
	}
	return false
}

// PhotoScenes returns the pack's scenes with their images as versioned asset
// URLs, the same address shape HeadHTML uses.
func (t *Theme) PhotoScenes() []PhotoScene {
	base := t.assetBase()
	out := make([]PhotoScene, 0, len(t.Manifest.PhotoScenes))
	for _, s := range t.Manifest.PhotoScenes {
		images := make(map[string]string, len(s.Images))
		for sky, f := range s.Images {
			images[sky] = base + f
		}
		s.Images = images
		out = append(out, s)
	}
	return out
}
