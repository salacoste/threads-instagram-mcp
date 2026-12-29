// Package convert provides pure-Go PNG and WebP to baseline RGB JPEG conversion
// with alpha compositing onto white (#FFFFFF), decompression-bomb guards, and
// Instagram JPEG verification (STORY-31-03).
package convert

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/webp"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const (
	// MaxDimension is the maximum width or height accepted by ToJPEG.
	MaxDimension = 2048
	// MaxPixels is the 16 MP decompression-bomb guard enforced before full decode.
	MaxPixels = 16_000_000
	// DefaultQuality is the baseline JPEG quality used by ToJPEG.
	DefaultQuality = 85
)

// Result holds the converted JPEG bytes and source/output metadata.
type Result struct {
	JPEGBytes     []byte
	ConvertedFrom string // "image/png" | "image/webp"
	Width         int
	Height        int
}

// SniffConvertible checks whether data starts with PNG or WebP magic bytes.
// Returns ("image/png"|"image/webp", true) when convertible, or ("", false) otherwise.
func SniffConvertible(data []byte) (string, bool) {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png", true
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp", true
	}
	return "", false
}

// ToJPEG converts PNG or WebP image bytes into a baseline RGB JPEG composited onto
// solid white (#FFFFFF), enforcing <= 2048x2048 / <= 16 MP decompression-bomb limits
// via DecodeConfig prior to full pixel allocation, <= media.MaxImageBytes (8 MiB),
// and verifying the output with media.CheckIGImage.
func ToJPEG(data []byte) (Result, error) {
	return ToJPEGWithQuality(data, DefaultQuality)
}

// ToJPEGWithQuality converts PNG or WebP image bytes into a baseline RGB JPEG using
// the specified quality (1..100, defaulting to DefaultQuality if <= 0 or > 100).
func ToJPEGWithQuality(data []byte, quality int) (Result, error) {
	if quality <= 0 || quality > 100 {
		quality = DefaultQuality
	}
	srcMIME, ok := SniffConvertible(data)
	if !ok {
		return Result{}, errs.New(
			errs.CodeMediaInvalid,
			"input image is neither PNG nor WebP",
			errs.WithDetails{"constraint": "format", "limit": "png|webp"},
		)
	}

	var (
		cfg image.Config
		err error
	)
	switch srcMIME {
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil {
		return Result{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("invalid %s header: %v", srcMIME, err))
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return Result{}, errs.New(errs.CodeMediaInvalid, "image has non-positive dimensions")
	}
	if cfg.Width > MaxDimension || cfg.Height > MaxDimension {
		return Result{}, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("image dimensions %dx%d exceed maximum %dx%d", cfg.Width, cfg.Height, MaxDimension, MaxDimension),
			errs.WithDetails{"constraint": "dimensions", "limit": MaxDimension, "width": cfg.Width, "height": cfg.Height},
		)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return Result{}, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("image pixel count %d exceeds %d pixel bomb guard", int64(cfg.Width)*int64(cfg.Height), MaxPixels),
			errs.WithDetails{"constraint": "pixels", "limit": MaxPixels},
		)
	}

	var img image.Image
	switch srcMIME {
	case "image/png":
		img, err = png.Decode(bytes.NewReader(data))
	case "image/webp":
		img, err = webp.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return Result{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("unable to decode %s image: %v", srcMIME, err))
	}
	if img == nil {
		return Result{}, errs.New(errs.CodeMediaInvalid, "decoded image is empty")
	}

	// Composite onto opaque white (#FFFFFF) canvas so alpha transparency flattens cleanly.
	bounds := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}}, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Over)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: quality}); err != nil {
		return Result{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to encode JPEG: %v", err))
	}

	jpegBytes := out.Bytes()
	if int64(len(jpegBytes)) > media.MaxImageBytes {
		// Retry once at quality 72 if 85 exceeded 8 MiB.
		out.Reset()
		if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 72}); err != nil {
			return Result{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to re-encode JPEG: %v", err))
		}
		jpegBytes = out.Bytes()
	}
	if int64(len(jpegBytes)) > media.MaxImageBytes {
		return Result{}, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("converted JPEG size %d bytes exceeds limit %d bytes", len(jpegBytes), media.MaxImageBytes),
			errs.WithDetails{"constraint": "bytes", "limit": media.MaxImageBytes, "actual": len(jpegBytes)},
		)
	}

	if err := media.CheckIGImage(jpegBytes[:min(len(jpegBytes), 32)], "image/jpeg"); err != nil {
		return Result{}, err
	}

	return Result{
		JPEGBytes:     jpegBytes,
		ConvertedFrom: srcMIME,
		Width:         bounds.Dx(),
		Height:        bounds.Dy(),
	}, nil
}

// ReadLimited reads up to maxBytes+1 bytes from r and rejects inputs larger than maxBytes.
func ReadLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("input image exceeds maximum size %d bytes", maxBytes),
			errs.WithDetails{"constraint": "bytes", "limit": maxBytes},
		)
	}
	return data, nil
}
