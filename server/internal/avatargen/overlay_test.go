package avatargen

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

// The base skin of makeSkin with one flat colour per overlay part.
var overlayParts = []struct {
	name string
	area image.Rectangle // whole net on the sheet, unused corners included
	c    color.NRGBA
}{
	{"right trouser leg", image.Rect(0, 32, 16, 48), color.NRGBA{200, 10, 10, 255}},
	{"jacket", image.Rect(16, 32, 40, 48), color.NRGBA{10, 200, 10, 255}},
	{"right sleeve", image.Rect(40, 32, 56, 48), color.NRGBA{10, 10, 200, 255}},
	{"left trouser leg", image.Rect(0, 48, 16, 64), color.NRGBA{200, 200, 10, 255}},
	{"left sleeve", image.Rect(48, 48, 64, 64), color.NRGBA{200, 10, 200, 255}},
}

func paint(s *image.NRGBA, r image.Rectangle, c color.NRGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			s.SetNRGBA(x, y, c)
		}
	}
}

func count(img *image.NRGBA, c color.NRGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if (color.NRGBA{img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3]}) == c {
			n++
		}
	}
	return n
}

func half(img *image.NRGBA, right bool) *image.NRGBA {
	b := img.Bounds()
	if right {
		b.Min.X = b.Dx() / 2
	} else {
		b.Max.X = b.Dx() / 2
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		copy(out.Pix[y*out.Stride:][:b.Dx()*4], img.Pix[img.PixOffset(b.Min.X, y):])
	}
	return out
}

// Every painted part has to reach the picture from the front and from behind,
// on both arm widths. Only the helmet used to.
func TestPreviewDrawsEveryBodyOverlay(t *testing.T) {
	skin := makeSkin()
	for _, p := range overlayParts {
		paint(skin, p.area, p.c)
	}
	for _, slim := range []bool{false, true} {
		out := RenderPreview(skin, slim)
		for _, p := range overlayParts {
			if back, front := count(half(out, false), p.c), count(half(out, true), p.c); back < 100 || front < 100 {
				t.Errorf("slim=%v %s: %d px from behind, %d px from the front", slim, p.name, back, front)
			}
		}
		// The overlay hides its own part only: the face stays as it was.
		if count(out, color.NRGBA{255, 0, 255, 255}) == 0 {
			t.Errorf("slim=%v: the face disappeared", slim)
		}
	}
}

// One painted texel in one part must not drag in the others.
func TestPreviewOverlayHolesShowTheBase(t *testing.T) {
	skin := makeSkin()
	button := color.NRGBA{250, 120, 0, 255}
	skin.SetNRGBA(23, 40, button) // on the jacket's front
	out := RenderPreview(skin, false)
	if count(out, button) == 0 {
		t.Error("a single jacket texel is missing")
	}
	if n := count(half(out, false), button); n != 0 {
		t.Errorf("a texel on the front shows up %d times from behind", n)
	}
	if grey := count(half(out, true), color.NRGBA{128, 128, 128, 255}); grey < 1000 {
		t.Errorf("the shirt under the jacket is gone: %d px left", grey)
	}
}

// Transparent overlays are the common case (every skin without a jacket). They
// must not move a single pixel, not even by widening the frame; colour hidden
// under zero alpha counts as transparent.
func TestPreviewTransparentOverlayChangesNothing(t *testing.T) {
	want := RenderPreview(makeSkin(), false)
	skin := makeSkin()
	for _, p := range overlayParts {
		paint(skin, p.area, color.NRGBA{p.c.R, p.c.G, p.c.B, 0})
	}
	got := RenderPreview(skin, false)
	if got.Bounds() != want.Bounds() || !bytes.Equal(got.Pix, want.Pix) {
		t.Errorf("a transparent overlay changed the picture (%v → %v)", want.Bounds(), got.Bounds())
	}
}

// Skins saved without alpha carry the sheet's background colour where the
// overlays should be; drawing it would wrap the whole figure in a white box.
func TestPreviewKeysOutBackgroundOverlay(t *testing.T) {
	white := color.NRGBA{255, 255, 255, 255}
	skin := makeSkin()
	paint(skin, image.Rect(0, 0, 8, 8), white)
	want := RenderPreview(skin, false)
	for _, p := range overlayParts {
		paint(skin, p.area, white)
	}
	if got := RenderPreview(skin, false); !bytes.Equal(got.Pix, want.Pix) {
		t.Error("the sheet background was drawn as clothing")
	}
}

// A 64×32 sheet ends where the overlays would start. Its HD upscales are the
// ones that could go wrong: 128×64 has rows 32–63, but they are the base layer.
func TestPreviewLegacySheetHasNoBodyOverlay(t *testing.T) {
	for _, scale := range []int{1, 2, 10} {
		skin := image.NewNRGBA(image.Rect(0, 0, 64*scale, 32*scale))
		paint(skin, skin.Bounds(), color.NRGBA{40, 90, 160, 255})
		paint(skin, image.Rect(0, 0, scale, scale), color.NRGBA{})
		for _, slim := range []bool{false, true} {
			got := RenderPreview(skin, slim)
			want := project(newCam(-45, 10), modelParts(slim, false)).size(10)
			if dx := got.Bounds().Dx(); dx != 2*(30+15)+2*want.X {
				t.Errorf("%d× slim=%v: width %d, a legacy skin must keep its old frame", scale, slim, dx)
			}
		}
	}
	if legacy := newSheet(image.NewNRGBA(image.Rect(0, 0, 64, 32))); legacy.visible(uvRect{0, 36, 4, 12}) {
		t.Error("rows below the sheet must read as transparent")
	}
}

// HD sheets go through the same path with a coarser UV grid.
func TestPreviewDrawsHDOverlay(t *testing.T) {
	base := makeSkin()
	for _, p := range overlayParts {
		paint(base, p.area, p.c)
	}
	hd := resizeNearest(base, base.Bounds(), 256, 256)
	if !bytes.Equal(RenderPreview(hd, true).Pix, RenderPreview(base, true).Pix) {
		t.Error("the same skin at 4× renders differently")
	}
}
