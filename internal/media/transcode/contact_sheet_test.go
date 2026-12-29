package transcode

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

func TestExtractContactSheet_4Frame2x2And6Frame3x2(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "reel.mp4")
	if err := os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_compliant_reel.json") // 10s duration
	frameJPEG := buildTestJPEG(t, 160, 280)

	tests := []struct {
		name      string
		count     int
		wantCols  int
		wantRows  int
		wantLabel []string
	}{
		{
			name:      "4-frame 2x2 grid",
			count:     4,
			wantCols:  2,
			wantRows:  2,
			wantLabel: []string{"00:02", "00:04", "00:06", "00:08"},
		},
		{
			name:      "6-frame 3x2 grid",
			count:     6,
			wantCols:  3,
			wantRows:  2,
			wantLabel: []string{"00:01", "00:02", "00:04", "00:05", "00:07", "00:08"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var frameCalls int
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
					if !strings.Contains(strings.Join(args, " "), "-protocol_whitelist file") {
						t.Errorf("frame argv missing -protocol_whitelist file: %v", args)
					}
					frameCalls++
					outPath := args[len(args)-1]
					if err := os.WriteFile(outPath, frameJPEG, 0o600); err != nil {
						return nil, nil, err
					}
					return nil, nil, nil
				},
			}

			cli := newConfiguredTestCLI(t, fr)
			res, err := cli.ExtractContactSheet(context.Background(), ContactSheetRequest{
				InputPath: inputPath,
				Count:     tc.count,
				TileWidth: 160,
			})
			if err != nil {
				t.Fatalf("ExtractContactSheet(%d): %v", tc.count, err)
			}
			defer func() { _ = res.Cleanup() }()

			if frameCalls != tc.count {
				t.Fatalf("frameCalls = %d, want %d", frameCalls, tc.count)
			}
			if res.Columns != tc.wantCols || res.Rows != tc.wantRows || res.Count != tc.count {
				t.Fatalf("grid = %dx%d (count=%d), want %dx%d (count=%d)", res.Columns, res.Rows, res.Count, tc.wantCols, tc.wantRows, tc.count)
			}
			wantW := tc.wantCols*160 + (tc.wantCols+1)*contactSheetPadding
			wantH := tc.wantRows*280 + (tc.wantRows+1)*contactSheetPadding
			if res.Width != wantW || res.Height != wantH {
				t.Fatalf("dims = %dx%d, want %dx%d", res.Width, res.Height, wantW, wantH)
			}
			if res.SizeBytes <= 0 || res.SizeBytes > media.MaxImageBytes {
				t.Fatalf("SizeBytes = %d, want in (0, %d]", res.SizeBytes, media.MaxImageBytes)
			}

			rawOut, err := os.ReadFile(res.OutputPath)
			if err != nil {
				t.Fatalf("read contact sheet: %v", err)
			}
			if err := media.CheckIGImage(rawOut[:min(len(rawOut), 32)], "image/jpeg"); err != nil {
				t.Fatalf("CheckIGImage failed: %v", err)
			}
			decoded, err := jpeg.Decode(bytes.NewReader(rawOut))
			if err != nil {
				t.Fatalf("decode contact sheet jpeg: %v", err)
			}
			if decoded.Bounds().Dx() != wantW || decoded.Bounds().Dy() != wantH {
				t.Fatalf("decoded bounds = %v, want %dx%d", decoded.Bounds(), wantW, wantH)
			}

			if len(res.Tiles) != tc.count {
				t.Fatalf("tiles len = %d, want %d", len(res.Tiles), tc.count)
			}
			for i, tile := range res.Tiles {
				if tile.Label != tc.wantLabel[i] {
					t.Errorf("tile[%d].Label = %q, want %q", i, tile.Label, tc.wantLabel[i])
				}
				col := i % tc.wantCols
				row := i / tc.wantCols
				expX := contactSheetPadding + col*(160+contactSheetPadding)
				expY := contactSheetPadding + row*(280+contactSheetPadding)
				if tile.X != expX || tile.Y != expY {
					t.Errorf("tile[%d] pos = (%d,%d), want (%d,%d)", i, tile.X, tile.Y, expX, expY)
				}
				if tile.LabelX < tile.X || tile.LabelX >= tile.X+tile.Width {
					t.Errorf("tile[%d].LabelX=%d outside tile [%d,%d)", i, tile.LabelX, tile.X, tile.X+tile.Width)
				}
				if tile.LabelY < tile.Y || tile.LabelY >= tile.Y+tile.Height {
					t.Errorf("tile[%d].LabelY=%d outside tile [%d,%d)", i, tile.LabelY, tile.Y, tile.Y+tile.Height)
				}
			}
		})
	}
}

func TestExtractContactSheet_RejectsRemoteModeAndInvalidCount(t *testing.T) {
	cli := NewFFmpegCLI(Config{Mode: "remote"})
	_, err := cli.ExtractContactSheet(context.Background(), ContactSheetRequest{
		InputPath: "/tmp/nonexistent.mp4",
		Count:     4,
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument in remote mode, got %v", err)
	}

	_, err = ExtractContactSheet(context.Background(), NewNoopTranscoder("not_found"), ContactSheetRequest{
		InputPath: "/tmp/nonexistent.mp4",
		Count:     4,
		Mode:      "remote",
	})
	e, ok = errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument when req.Mode=remote, got %v", err)
	}

	for _, badCount := range []int{0, 1, 3, 7, 10} {
		_, err := cli.ExtractContactSheet(context.Background(), ContactSheetRequest{
			InputPath: "/tmp/nonexistent.mp4",
			Count:     badCount,
			Mode:      "local",
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("count=%d: expected CodeInvalidArgument, got %v", badCount, err)
		}
	}
}

func TestExtractContactSheet_EnforcesMaxBytesLimit(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 160, 160))
	_, _, err := encodeContactSheetJPEG(img, 10) // impossibly tiny limit
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeMediaInvalid {
		t.Fatalf("expected CodeMediaInvalid when exceeding maxBytes, got %v", err)
	}
}

func TestComputeContactSheetTimestamps(t *testing.T) {
	got := ComputeContactSheetTimestamps(10*time.Second, 4)
	want := []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second, 8 * time.Second}
	if !slices.Equal(got, want) {
		t.Fatalf("timestamps = %v, want %v", got, want)
	}
}
