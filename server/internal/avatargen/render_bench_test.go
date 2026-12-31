package avatargen

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func BenchmarkRender(b *testing.B) {
	skin := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := range skin.Pix {
		skin.Pix[i] = byte(i * 7)
	}
	b.Run("Avatar3D256", func(b *testing.B) {
		for b.Loop() {
			RenderAvatar(skin, 256, true)
		}
	})
	b.Run("Preview", func(b *testing.B) {
		for b.Loop() {
			RenderPreview(skin, false)
		}
	})
	b.Run("DefaultAvatar", func(b *testing.B) {
		for b.Loop() {
			if _, err := DefaultAvatar(100, false); err != nil {
				b.Fatal(err)
			}
		}
	})
	var buf bytes.Buffer
	if err := png.Encode(&buf, skin); err != nil {
		b.Fatal(err)
	}
	b.Run("DecodeNRGBA", func(b *testing.B) {
		for b.Loop() {
			if _, err := LoadSkinReader(bytes.NewReader(buf.Bytes())); err != nil {
				b.Fatal(err)
			}
		}
	})
}
