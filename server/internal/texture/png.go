package texture

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
)

const (
	MaxStoredPixels = 8 << 20
	MaxStoredBytes  = 16 << 20
)

// DecodeStoredPNG also protects the model backfill and imported HD images,
// which did not necessarily pass through the upload pipeline.
func DecodeStoredPNG(raw []byte) (image.Image, error) {
	if len(raw) > MaxStoredBytes {
		return nil, ErrTooLarge
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || uint64(cfg.Width)*uint64(cfg.Height) > MaxStoredPixels {
		return nil, fmt.Errorf("%w: %dx%d pixels outside stored texture limits", ErrPixelBomb, cfg.Width, cfg.Height)
	}
	return png.Decode(bytes.NewReader(raw))
}

// png.EncoderBuffer retains the last image and writer. Bound both the
// number of idle buffers and their input sizes. Never pool a response writer.
type pngBuffers chan *png.EncoderBuffer

func (p pngBuffers) Get() *png.EncoderBuffer {
	select {
	case b := <-p:
		return b
	default:
		return nil
	}
}
func (p pngBuffers) Put(b *png.EncoderBuffer) {
	select {
	case p <- b:
	default:
	}
}

var encoder = png.Encoder{BufferPool: make(pngBuffers, 4)}

// EncodePNG keeps the default compression level used by content hashes.
func EncodePNG(dst *bytes.Buffer, img image.Image) error {
	if b := img.Bounds(); b.Dx() > 512 || b.Dy() > 512 {
		return png.Encode(dst, img)
	}
	return encoder.Encode(dst, img)
}
