package avatargen

import (
	"crypto/sha256"
	"fmt"
	"image"
	"testing"
)

// noiseSkin fills every byte, alpha included, so any change in sampling,
// blending or paint order moves the hash.
func noiseSkin(height int) *image.NRGBA {
	skin := image.NewNRGBA(image.Rect(0, 0, 64, height))
	for i := range skin.Pix {
		skin.Pix[i] = byte(i*11 + i/32)
	}
	return skin
}

func previewSum(skin *image.NRGBA) string {
	sum := sha256.New()
	for _, slim := range []bool{true, false} {
		for _, ratio := range []float64{5, 10} {
			sum.Write(RenderPreviewAt(skin, slim, ratio).Pix)
		}
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

func TestRenderPixelParity(t *testing.T) {
	avatars := sha256.New()
	for _, height := range []int{32, 64} {
		for _, size := range []int{8, 17, 64, 100, 255, 512} {
			for _, threeD := range []bool{true, false} {
				avatars.Write(RenderAvatar(noiseSkin(height), size, threeD).Pix)
			}
		}
	}
	// A 64×64 sheet with nothing painted in the body, sleeve and trouser
	// overlay areas: the base layer and the helmet only.
	bare := noiseSkin(64)
	for _, r := range bodyOverlaySheetAreas {
		clearRect(bare, r)
	}
	for _, c := range []struct{ name, got, want string }{
		{"avatars", fmt.Sprintf("%x", avatars.Sum(nil)), "99e9fa34b2d01cc81a46a2764da5116fed66b2e328099f2198dc4d2e28ebb436"},
		{"64x32 previews", previewSum(noiseSkin(32)), "2ad4b42c9572a702f3b67c2f95c701e3afcb5af1d80465d76b3a2f03467e4861"},
		{"64x64 previews without a body overlay", previewSum(bare), "d618755520a80f9ff4463c579be66de688a7d7e80646f42893adefbd527b928e"},
		{"64x64 previews with every overlay", previewSum(noiseSkin(64)), "e86445b790fce18f717123d53d00f9552c7d218117d06ebe6318647a14c9a021"},
	} {
		if c.got != c.want {
			t.Errorf("%s: rendered pixels changed: %s", c.name, c.got)
		}
	}
}

var bodyOverlaySheetAreas = []image.Rectangle{
	image.Rect(0, 32, 56, 48),  // right trouser leg, jacket, right sleeve
	image.Rect(0, 48, 16, 64),  // left trouser leg
	image.Rect(48, 48, 64, 64), // left sleeve
}

func clearRect(s *image.NRGBA, r image.Rectangle) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			i := s.PixOffset(x, y)
			copy(s.Pix[i:i+4], []byte{0, 0, 0, 0})
		}
	}
}
