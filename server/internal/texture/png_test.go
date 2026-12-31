package texture

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestStageOnlyPublishesVerifiedBytes(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw := testPNG(t, 64, 64)
	result, err := ProcessBytes(raw, TypeSkin)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Import(strings.Repeat("0", 64), bytes.NewReader(result.Bytes)); err == nil {
		t.Fatal("accepted mismatch")
	}
	file, err := st.Stage(result.Hash, bytes.NewReader(result.Bytes))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Open(result.Hash); err == nil {
		t.Fatal("file visible before publish")
	}
	file.Discard()
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("staging residue: %v %v", files, err)
	}
}
func TestStoredImageLimitsAndEncoderParity(t *testing.T) {
	var huge bytes.Buffer
	if err := png.Encode(&huge, image.NewGray(image.Rect(0, 0, 9000, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectModelFromBytes(huge.Bytes()); !errors.Is(err, ErrPixelBomb) {
		t.Fatalf("model limit: %v", err)
	}
	for _, size := range []int{64, 128, 256, 64} {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		for i := range img.Pix {
			img.Pix[i] = byte(i * 7)
		}
		var want, got bytes.Buffer
		if err := png.Encode(&want, img); err != nil {
			t.Fatal(err)
		}
		if err := EncodePNG(&got, img); err != nil || !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("encoding drift at %d: %v", size, err)
		}
	}
}
