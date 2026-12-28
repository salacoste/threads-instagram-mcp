package media

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-01-1
// FR-051 AC1
func TestConstraints_Golden(t *testing.T) {
	testkit.NoNetwork(t)

	got, err := ConstraintsJSON()
	if err != nil {
		t.Fatalf("ConstraintsJSON: %v", err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "constraints.golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("ConstraintsJSON mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// T-06-01-2
// FR-051 AC1
func TestValidate_BoundaryTable(t *testing.T) {
	testkit.NoNetwork(t)

	okImg := func() MediaMeta {
		return MediaMeta{Format: FormatJPEG, ContentType: "image/jpeg", Bytes: 1024, Width: 640, Height: 480}
	}
	okVid := func() MediaMeta {
		return MediaMeta{Format: FormatMP4, ContentType: "video/mp4", Codec: CodecH264, Bytes: 1024, Width: 1280, Height: 720, Duration: 5 * time.Second}
	}

	cases := []struct {
		name           string
		target         Target
		meta           MediaMeta
		wantConstraint string // empty = expect pass
	}{
		// Image bytes: 8 MiB inside, 8 MiB+1 outside
		{"threads_image/bytes/inside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Bytes = 8 << 20; return m }(), ""},
		{"threads_image/bytes/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Bytes = (8 << 20) + 1; return m }(), "bytes"},
		// Image width: 319 outside, 320 inside, 4096 inside, 4097 outside
		{"threads_image/width_min/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 319; m.Height = 319; return m }(), "width"},
		{"threads_image/width_min/inside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 320; m.Height = 320; return m }(), ""},
		{"threads_image/width_max/inside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 4096; m.Height = 1000; return m }(), ""},
		{"threads_image/width_max/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 4097; m.Height = 1000; return m }(), "width"},
		// Aspect ratio landscape 10:1 inside, 10.01:1 outside
		{"threads_image/aspect_landscape/inside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 1000; m.Height = 100; return m }(), ""},
		{"threads_image/aspect_landscape/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 1001; m.Height = 100; return m }(), "aspect_ratio"},
		// Aspect ratio portrait 1:10 inside, 1:10.01 outside
		{"threads_image/aspect_portrait/inside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 320; m.Height = 3200; return m }(), ""},
		{"threads_image/aspect_portrait/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Width = 320; m.Height = 3201; return m }(), "aspect_ratio"},
		// Image zero bytes / zero height
		{"threads_image/bytes_zero/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Bytes = 0; return m }(), "bytes"},
		{"threads_image/height_zero/outside", TargetThreadsImage, func() MediaMeta { m := okImg(); m.Height = 0; return m }(), "aspect_ratio"},
		// Video bytes: 1 GiB inside, 1 GiB+1 outside
		{"threads_video/bytes/inside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Bytes = 1 << 30; return m }(), ""},
		{"threads_video/bytes/outside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Bytes = (1 << 30) + 1; return m }(), "bytes"},
		// Video duration: 300s inside, 300.001s outside, 0s outside
		{"threads_video/duration/inside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Duration = 300 * time.Second; return m }(), ""},
		{"threads_video/duration/outside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Duration = 300*time.Second + time.Millisecond; return m }(), "duration"},
		{"threads_video/duration_zero/outside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Duration = 0; return m }(), "duration"},
		// Video width: 1920 inside, 1921 outside
		{"threads_video/width/inside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Width = 1920; m.Height = 1080; return m }(), ""},
		{"threads_video/width/outside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Width = 1921; m.Height = 1080; return m }(), "width"},
		// MOV + HEVC valid
		{"threads_video/mov_hevc/inside", TargetThreadsVideo, func() MediaMeta { m := okVid(); m.Format = FormatMOV; m.Codec = CodecHEVC; return m }(), ""},
		// IG image bytes
		{"ig_image/bytes/inside", TargetIGImage, func() MediaMeta { m := okImg(); m.Bytes = 8 << 20; return m }(), ""},
		{"ig_image/bytes/outside", TargetIGImage, func() MediaMeta { m := okImg(); m.Bytes = (8 << 20) + 1; return m }(), "bytes"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMeta(tc.target, tc.meta)
			if tc.wantConstraint == "" {
				if err != nil {
					t.Fatalf("ValidateMeta(%s) = %v, want nil", tc.target, err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("ValidateMeta(%s) = %v, want *errs.Error", tc.target, err)
			}
			if de.Code != errs.CodeMediaInvalid {
				t.Errorf("code = %q, want %q", de.Code, errs.CodeMediaInvalid)
			}
			if got := de.Details["constraint"]; got != tc.wantConstraint {
				t.Errorf("details.constraint = %v, want %q", got, tc.wantConstraint)
			}
		})
	}
}

// T-06-01-3
// FR-051 AC1
func TestValidate_FormatAndCodec(t *testing.T) {
	testkit.NoNetwork(t)

	cases := []struct {
		name           string
		target         Target
		meta           MediaMeta
		wantConstraint string
	}{
		{"gif_threads_image", TargetThreadsImage, MediaMeta{Format: FormatGIF, Bytes: 100, Width: 640, Height: 480}, "format"},
		{"webp_threads_image", TargetThreadsImage, MediaMeta{Format: FormatWebP, Bytes: 100, Width: 640, Height: 480}, "format"},
		{"heic_threads_image", TargetThreadsImage, MediaMeta{Format: FormatHEIC, Bytes: 100, Width: 640, Height: 480}, "format"},
		{"vp9_threads_video", TargetThreadsVideo, MediaMeta{Format: FormatMP4, Codec: CodecVP9, Bytes: 100, Width: 1280, Height: 720, Duration: 5 * time.Second}, "codec"},
		{"av1_threads_video", TargetThreadsVideo, MediaMeta{Format: FormatMP4, Codec: CodecAV1, Bytes: 100, Width: 1280, Height: 720, Duration: 5 * time.Second}, "codec"},
		{"png_ig_image_fails", TargetIGImage, MediaMeta{Format: FormatPNG, Bytes: 100, Width: 640, Height: 480}, "format"},
		{"png_threads_image_ok", TargetThreadsImage, MediaMeta{Format: FormatPNG, Bytes: 100, Width: 640, Height: 480}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMeta(tc.target, tc.meta)
			if tc.wantConstraint == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeMediaInvalid || de.Details["constraint"] != tc.wantConstraint {
				t.Fatalf("got %v, want media_invalid{constraint=%s}", err, tc.wantConstraint)
			}
		})
	}
}

// T-06-01-5
// FR-051 AC2
func TestValidate_WireErrorShape(t *testing.T) {
	testkit.NoNetwork(t)

	err := ValidateMeta(TargetThreadsImage, MediaMeta{
		Format: FormatGIF,
		Bytes:  1024,
		Width:  640,
		Height: 480,
	})
	wire := errs.Wire(err)
	body := wire.Structured.Error
	if body.Kind != errs.CodeMediaInvalid {
		t.Errorf("wire.kind = %q, want %q", body.Kind, errs.CodeMediaInvalid)
	}
	if body.Retryable {
		t.Errorf("wire.retryable = true, want false")
	}
	for _, k := range []string{"constraint", "limit", "actual"} {
		if _, ok := body.Details[k]; !ok {
			t.Errorf("wire.details missing %q: %+v", k, body.Details)
		}
	}
	if !strings.Contains(strings.ToLower(body.Hint), "not transcoded") {
		t.Errorf("wire.hint = %q, want substring %q", body.Hint, "not transcoded")
	}

	// Verify Validate ignores misleading filename extension (png_named.jpg -> image/png).
	raw, readErr := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "png_named.jpg"))
	if readErr != nil {
		t.Fatalf("read fixture: %v", readErr)
	}
	vm, valErr := Validate("", "png_named.jpg", raw, MediaMeta{})
	if valErr != nil {
		t.Fatalf("Validate(png_named.jpg) = %v, want nil", valErr)
	}
	if vm.Meta.Format != FormatPNG || vm.Meta.ContentType != "image/png" || vm.Ext != "png" {
		t.Fatalf("got %+v, want PNG", vm)
	}
}
