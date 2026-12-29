package transcode

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func buildTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func TestExtractCover_QualityDowngradeAndClamp(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "reel.mp4")
	_ = os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600)
	probeJSON := mustReadFixture(t, "ffprobe_compliant_reel.json")
	validJPEG := buildTestJPEG(t, 16, 16)

	var seenQualities []string
	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.1\n"), nil, nil
			}
			if slices.Contains(args, "-encoders") {
				return []byte(" V..... libx264 H.264\n A..... aac AAC\n"), nil, nil
			}
			if slices.Contains(args, "-show_streams") {
				return probeJSON, nil, nil
			}
			qIdx := slices.Index(args, "-q:v")
			qVal := ""
			if qIdx >= 0 && qIdx+1 < len(args) {
				qVal = args[qIdx+1]
				seenQualities = append(seenQualities, qVal)
			}
			outPath := args[len(args)-1]
			if qVal == "2" {
				// Simulate oversized JPEG > MaxBytes (1024) on first pass.
				oversized := append(slices.Clone(validJPEG), make([]byte, 2048)...)
				_ = os.WriteFile(outPath, oversized, 0o600)
			} else {
				_ = os.WriteFile(outPath, validJPEG, 0o600)
			}
			return nil, nil, nil
		},
	}

	cli := newConfiguredTestCLI(t, fr)
	res, err := cli.ExtractCover(context.Background(), CoverOptions{
		InputPath: inputPath,
		Strategy:  CoverStrategyOffset,
		Offset:    99 * time.Second, // exceeds 10s duration -> must clamp to 9900ms
		MaxBytes:  1024,
	})
	if err != nil {
		t.Fatalf("ExtractCover: %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if !slices.Equal(seenQualities, []string{"2", "5"}) {
		t.Fatalf("seenQualities = %v, want [2 5]", seenQualities)
	}
	if res.Quality != 5 {
		t.Fatalf("Quality = %d, want 5", res.Quality)
	}
	if res.TimestampMS != 9900 {
		t.Fatalf("TimestampMS = %d, want 9900 (clamped to duration-100ms)", res.TimestampMS)
	}
	if res.Width != 16 || res.Height != 16 {
		t.Fatalf("dims = %dx%d, want 16x16", res.Width, res.Height)
	}
}

func TestResolveCoverOffset_Strategies(t *testing.T) {
	dur := 10 * time.Second
	if got := resolveCoverOffset(CoverStrategyStart, 5*time.Second, dur); got != 0 {
		t.Fatalf("start = %v, want 0", got)
	}
	if got := resolveCoverOffset(CoverStrategyMiddle, 0, dur); got != 5*time.Second {
		t.Fatalf("middle = %v, want 5s", got)
	}
	if got := resolveCoverOffset(CoverStrategyOffset, 20*time.Second, dur); got != 9900*time.Millisecond {
		t.Fatalf("clamped offset = %v, want 9.9s", got)
	}
}
