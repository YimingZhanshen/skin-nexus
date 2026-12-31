package theme

import (
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Size limits for the pictures every visitor downloads with the page. Scene
// pictures have none of their own: only somebody who opens /photo loads them.
const (
	MaxLandingBackgroundBytes = 2 << 20
	MaxBrandLogoBytes         = 512 << 10
)

// LandingSkies are the keys landing_backgrounds may use. There is no "any": a
// sky without a picture keeps the drawn landscape.
var LandingSkies = []string{"day", "dusk", "rain", "night"}

// checkPictures validates landing_backgrounds and brand_logo as far as the
// manifest alone allows.
func checkPictures(m Manifest) error {
	for _, sky := range slices.Sorted(maps.Keys(m.LandingBackgrounds)) {
		at := []string{"landing_backgrounds", sky}
		if !slices.Contains(LandingSkies, sky) {
			return faultf(at, "landing_backgrounds: unknown sky %q (use %s)", sky, strings.Join(LandingSkies, "/"))
		}
		if f := m.LandingBackgrounds[sky]; !fileRe.MatchString(f) || !photoFile(f) {
			return faultf(at, "landing_backgrounds: %q is not a picture in this pack (png/jpg/webp, lower-case file name)", f)
		}
	}
	if f := m.BrandLogo; f != "" && (!fileRe.MatchString(f) || !photoFile(f)) {
		return faultf([]string{"brand_logo"}, "brand_logo: %q is not a picture in this pack (png/jpg/webp, lower-case file name)", f)
	}
	return nil
}

// checkPictureFiles is the half that needs the pack's files.
func checkPictureFiles(m Manifest, size func(name string) (int64, bool)) error {
	check := func(at []string, f string, limit int64) error {
		n, ok := size(f)
		if !ok {
			return faultf(at, "%s: %q is not in the pack", at[0], f)
		}
		if n > limit {
			return faultf(at, "%s: %q is %d KiB, the limit is %d KiB", at[0], f, (n+1023)>>10, limit>>10)
		}
		return nil
	}
	for _, sky := range slices.Sorted(maps.Keys(m.LandingBackgrounds)) {
		if err := check([]string{"landing_backgrounds", sky}, m.LandingBackgrounds[sky], MaxLandingBackgroundBytes); err != nil {
			return err
		}
	}
	if m.BrandLogo != "" {
		return check([]string{"brand_logo"}, m.BrandLogo, MaxBrandLogoBytes)
	}
	return nil
}

func (t *Theme) assetBase() string {
	return "/theme-assets/" + t.Manifest.ID + "/" + url.PathEscape(t.Manifest.Version) + "/"
}

// LandingBackgrounds returns sky → versioned asset URL, nil when the pack has none.
func (t *Theme) LandingBackgrounds() map[string]string {
	if len(t.Manifest.LandingBackgrounds) == 0 {
		return nil
	}
	out := make(map[string]string, len(t.Manifest.LandingBackgrounds))
	for sky, f := range t.Manifest.LandingBackgrounds {
		out[sky] = t.assetBase() + f
	}
	return out
}

// BrandLogo returns the logo's versioned asset URL, "" when the pack has none.
func (t *Theme) BrandLogo() string {
	if t.Manifest.BrandLogo == "" {
		return ""
	}
	return t.assetBase() + t.Manifest.BrandLogo
}
