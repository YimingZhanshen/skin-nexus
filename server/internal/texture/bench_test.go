package texture

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func BenchmarkProcessSkin(b *testing.B) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 64, 64))); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := Process(bytes.NewReader(buf.Bytes()), TypeSkin); err != nil {
			b.Fatal(err)
		}
	}
}
