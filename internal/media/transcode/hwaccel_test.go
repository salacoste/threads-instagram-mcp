package transcode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestParseHWAccelMode(t *testing.T) {
	tests := []struct {
		in      string
		want    HWAccelMode
		wantErr bool
	}{
		{"", HWAccelNone, false},
		{"none", HWAccelNone, false},
		{"NONE", HWAccelNone, false},
		{"auto", HWAccelAuto, false},
		{" Auto ", HWAccelAuto, false},
		{"vaapi", "", true},
		{"cuda", "", true},
	}

	for _, tc := range tests {
		got, err := ParseHWAccelMode(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseHWAccelMode(%q): expected error, got %q", tc.in, got)
			}
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeInvalidArgument {
				t.Errorf("ParseHWAccelMode(%q): expected CodeInvalidArgument, got %v", tc.in, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseHWAccelMode(%q): unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseHWAccelMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSelectVideoEncoder(t *testing.T) {
	allCaps := Capabilities{
		Available:     true,
		VideoEncoders: []string{"libx264", "h264_videotoolbox", "h264_nvenc"},
		HasAAC:        true,
	}
	cpuOnlyCaps := Capabilities{
		Available:     true,
		VideoEncoders: []string{"libx264"},
		HasAAC:        true,
	}

	tests := []struct {
		name string
		goos string
		mode HWAccelMode
		caps Capabilities
		want string
	}{
		{"default none on darwin uses libx264", "darwin", HWAccelNone, allCaps, "libx264"},
		{"default none on linux uses libx264", "linux", HWAccelNone, allCaps, "libx264"},
		{"empty mode uses libx264", "darwin", "", allCaps, "libx264"},
		{"auto on darwin selects videotoolbox", "darwin", HWAccelAuto, allCaps, "h264_videotoolbox"},
		{"auto on linux selects nvenc", "linux", HWAccelAuto, allCaps, "h264_nvenc"},
		{"auto on windows selects nvenc", "windows", HWAccelAuto, allCaps, "h264_nvenc"},
		{"auto on darwin without hw falls back to libx264", "darwin", HWAccelAuto, cpuOnlyCaps, "libx264"},
		{"auto on linux without hw falls back to libx264", "linux", HWAccelAuto, cpuOnlyCaps, "libx264"},
		{"auto on unknown os uses libx264", "freebsd", HWAccelAuto, allCaps, "libx264"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectVideoEncoder(tc.goos, tc.mode, tc.caps); got != tc.want {
				t.Fatalf("SelectVideoEncoder(%q, %q) = %q, want %q", tc.goos, tc.mode, got, tc.want)
			}
		})
	}
}

func TestRunNormalizeWithHWFallback_DefaultNoneUsesLibx264(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "in.mp4")
	if err := os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_android_vfr.json")

	var seenEncoders []string
	var seenArgs []string
	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.1\n"), nil, nil
			}
			if slices.Contains(args, "-encoders") {
				return []byte(" V..... libx264 H.264\n V..... h264_videotoolbox VT\n V..... h264_nvenc NV\n A..... aac AAC\n"), nil, nil
			}
			if slices.Contains(args, "-show_streams") {
				return probeJSON, nil, nil
			}
			if idx := slices.Index(args, "-c:v"); idx >= 0 && idx+1 < len(args) {
				seenEncoders = append(seenEncoders, args[idx+1])
			}
			seenArgs = slices.Clone(args)
			outPath := args[len(args)-1]
			_ = os.WriteFile(outPath, buildMinimalMP4(true, false, 10), 0o600)
			return nil, nil, nil
		},
	}

	cli := newConfiguredTestCLI(t, fr)
	res, err := cli.runNormalizeWithHWFallback(context.Background(), NormalizeOptions{
		InputPath: inputPath,
		Target:    ProfileIGReel,
	}, HWAccelNone, "darwin")
	if err != nil {
		t.Fatalf("runNormalizeWithHWFallback: %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if !slices.Equal(seenEncoders, []string{"libx264"}) {
		t.Fatalf("seenEncoders = %v, want [libx264]", seenEncoders)
	}
	if res.EncoderUsed != "libx264" {
		t.Fatalf("EncoderUsed = %q, want libx264", res.EncoderUsed)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %v", res.Warnings)
	}
	if !strings.Contains(strings.Join(seenArgs, " "), "-protocol_whitelist file") {
		t.Fatalf("missing -protocol_whitelist file in argv: %v", seenArgs)
	}
}

func TestRunNormalizeWithHWFallback_AutoSelectsHWAndFallsBackWithWarning(t *testing.T) {
	tests := []struct {
		name      string
		goos      string
		wantHWEnc string
	}{
		{"darwin videotoolbox fallback", "darwin", "h264_videotoolbox"},
		{"linux nvenc fallback", "linux", "h264_nvenc"},
	}

	inputPath := filepath.Join(t.TempDir(), "in.mp4")
	if err := os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_android_vfr.json")

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var attempted []string
			fr := &fakeRunner{
				fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
					if slices.Contains(args, "-version") {
						return []byte("ffmpeg version 7.1\n"), nil, nil
					}
					if slices.Contains(args, "-encoders") {
						return []byte(" V..... libx264 H.264\n V..... h264_videotoolbox VT\n V..... h264_nvenc NV\n A..... aac AAC\n"), nil, nil
					}
					if slices.Contains(args, "-show_streams") {
						return probeJSON, nil, nil
					}
					enc := ""
					if idx := slices.Index(args, "-c:v"); idx >= 0 && idx+1 < len(args) {
						enc = args[idx+1]
						attempted = append(attempted, enc)
					}
					if enc == tc.wantHWEnc {
						return nil, []byte("simulated hw encoder init failure"), errors.New("exit status 1")
					}
					outPath := args[len(args)-1]
					_ = os.WriteFile(outPath, buildMinimalMP4(true, false, 10), 0o600)
					return nil, nil, nil
				},
			}

			cli := newConfiguredTestCLI(t, fr)
			res, err := cli.runNormalizeWithHWFallback(context.Background(), NormalizeOptions{
				InputPath: inputPath,
				Target:    ProfileIGReel,
			}, HWAccelAuto, tc.goos)
			if err != nil {
				t.Fatalf("expected HW fallback to succeed, got %v", err)
			}
			defer func() { _ = res.Cleanup() }()

			if !slices.Equal(attempted, []string{tc.wantHWEnc, "libx264"}) {
				t.Fatalf("attempted = %v, want [%s libx264]", attempted, tc.wantHWEnc)
			}
			if res.EncoderUsed != "libx264" {
				t.Fatalf("EncoderUsed = %q, want libx264", res.EncoderUsed)
			}
			if len(res.Warnings) != 1 {
				t.Fatalf("expected 1 warning, got %v", res.Warnings)
			}
			if !strings.Contains(res.Warnings[0], tc.wantHWEnc) || !strings.Contains(res.Warnings[0], "libx264") {
				t.Fatalf("warning should mention %s and libx264, got %q", tc.wantHWEnc, res.Warnings[0])
			}
		})
	}
}

func TestRunNormalizeWithHWFallback_AutoHappyPath(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "in.mp4")
	if err := os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_android_vfr.json")

	var attempted []string
	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.1\n"), nil, nil
			}
			if slices.Contains(args, "-encoders") {
				return []byte(" V..... libx264 H.264\n V..... h264_nvenc NV\n A..... aac AAC\n"), nil, nil
			}
			if slices.Contains(args, "-show_streams") {
				return probeJSON, nil, nil
			}
			if idx := slices.Index(args, "-c:v"); idx >= 0 && idx+1 < len(args) {
				attempted = append(attempted, args[idx+1])
			}
			outPath := args[len(args)-1]
			_ = os.WriteFile(outPath, buildMinimalMP4(true, false, 10), 0o600)
			return nil, nil, nil
		},
	}

	cli := newConfiguredTestCLI(t, fr)
	res, err := cli.runNormalizeWithHWFallback(context.Background(), NormalizeOptions{
		InputPath: inputPath,
		Target:    ProfileIGReel,
	}, HWAccelAuto, "linux")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if !slices.Equal(attempted, []string{"h264_nvenc"}) {
		t.Fatalf("attempted = %v, want [h264_nvenc]", attempted)
	}
	if res.EncoderUsed != "h264_nvenc" {
		t.Fatalf("EncoderUsed = %q, want h264_nvenc", res.EncoderUsed)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %v", res.Warnings)
	}
}
