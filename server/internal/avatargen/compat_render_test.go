package avatargen

import (
	"crypto/sha256"
	"fmt"
	"image"
	"testing"
)

func TestRenderPixelParity(t *testing.T) {
	sum := sha256.New()
	for _, height := range []int{32, 64} {
		skin := image.NewNRGBA(image.Rect(0, 0, 64, height))
		for i := range skin.Pix {
			skin.Pix[i] = byte(i*11 + i/32)
		}
		for _, size := range []int{8, 17, 64, 100, 255, 512} {
			for _, threeD := range []bool{true, false} {
				sum.Write(RenderAvatar(skin, size, threeD).Pix)
			}
		}
		for _, slim := range []bool{true, false} {
			for _, ratio := range []float64{5, 10} {
				sum.Write(RenderPreviewAt(skin, slim, ratio).Pix)
			}
		}
	}
	got := fmt.Sprintf("%x", sum.Sum(nil))
	// Captured from the original padded rasterizer on the same inputs.
	if got != "6125342f9bb7a4ffff2a152e46c061b25c025d07c93c6f2cdf123c9f0494072a" {
		t.Fatalf("rendered pixels changed: %s", got)
	}
}
