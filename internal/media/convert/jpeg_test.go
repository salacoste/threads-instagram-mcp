package convert

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

func TestToJPEG_PNGWithAlphaCompositesWhite(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	// Top half fully transparent -> must become white (#FFFFFF).
	// Bottom half opaque red -> must remain red.
	for y := range 16 {
		for x := range 16 {
			if y < 8 {
				img.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 0})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
			}
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}

	res, err := ToJPEG(pngBuf.Bytes())
	if err != nil {
		t.Fatalf("ToJPEG: %v", err)
	}
	if res.ConvertedFrom != "image/png" {
		t.Fatalf("ConvertedFrom = %q, want image/png", res.ConvertedFrom)
	}
	if res.Width != 16 || res.Height != 16 {
		t.Fatalf("dims = %dx%d, want 16x16", res.Width, res.Height)
	}
	if err := media.CheckIGImage(res.JPEGBytes[:32], "image/jpeg"); err != nil {
		t.Fatalf("CheckIGImage failed: %v", err)
	}

	decoded, err := jpeg.Decode(bytes.NewReader(res.JPEGBytes))
	if err != nil {
		t.Fatalf("decode jpeg: %v", err)
	}
	r, g, b, _ := decoded.At(2, 2).RGBA()
	if r>>8 < 245 || g>>8 < 245 || b>>8 < 245 {
		t.Fatalf("transparent top pixel expected white, got rgb(%d,%d,%d)", r>>8, g>>8, b>>8)
	}
	r2, g2, b2, _ := decoded.At(2, 12).RGBA()
	if r2>>8 < 200 || g2>>8 > 50 || b2>>8 > 50 {
		t.Fatalf("bottom pixel expected red, got rgb(%d,%d,%d)", r2>>8, g2>>8, b2>>8)
	}
}

func TestToJPEG_WebPConversion(t *testing.T) {
	// Valid minimal 1x1 lossless WebP (VP8L) pixel.
	const webp1x1B64 = "UklGRh4AAABXRUJQVlA4TBEAAAAvAAAAAAfQ//73v/+BiOh/AAA="
	raw, err := base64.StdEncoding.DecodeString(webp1x1B64)
	if err != nil {
		t.Fatalf("decode base64 webp: %v", err)
	}

	res, err := ToJPEG(raw)
	if err != nil {
		t.Fatalf("ToJPEG(webp): %v", err)
	}
	if res.ConvertedFrom != "image/webp" {
		t.Fatalf("ConvertedFrom = %q, want image/webp", res.ConvertedFrom)
	}
	if res.Width != 1 || res.Height != 1 {
		t.Fatalf("dims = %dx%d, want 1x1", res.Width, res.Height)
	}
	if err := media.CheckIGImage(res.JPEGBytes[:min(len(res.JPEGBytes), 32)], "image/jpeg"); err != nil {
		t.Fatalf("CheckIGImage failed: %v", err)
	}
}

func TestToJPEG_RejectsOversizedDimensionBombBeforeDecode(t *testing.T) {
	// Craft a valid PNG IHDR claiming 4096x4096 without allocating a 4096x4096 pixel buffer.
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 4096)
	binary.BigEndian.PutUint32(ihdr[4:8], 4096)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB
	// Write length + "IHDR" + payload + dummy CRC (png.DecodeConfig checks length/type/data).
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	_ = binary.Write(&buf, binary.BigEndian, uint32(0x12345678))

	_, err := ToJPEG(buf.Bytes())
	if err == nil {
		t.Fatal("expected error for 4096x4096 PNG bomb")
	}
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeMediaInvalid {
		t.Fatalf("expected CodeMediaInvalid, got %v", err)
	}
}

func TestToJPEG_RejectsNonPNGNonWebP(t *testing.T) {
	_, err := ToJPEG([]byte("not an image at all"))
	if err == nil {
		t.Fatal("expected error for invalid bytes")
	}
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeMediaInvalid {
		t.Fatalf("expected CodeMediaInvalid, got %v", err)
	}
}
