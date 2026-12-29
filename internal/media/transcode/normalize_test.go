package transcode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func mustReadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func newConfiguredTestCLI(t *testing.T, fr *fakeRunner) *FFmpegCLI {
	t.Helper()
	binDir := t.TempDir()
	ffBin := writeFakeExec(t, binDir, "ffmpeg")
	_ = writeFakeExec(t, binDir, "ffprobe")
	cli := NewFFmpegCLI(Config{
		FFmpegPath:   ffBin,
		AllowHWAccel: true,
		WorkDir:      t.TempDir(),
	})
	cli.runner = fr
	return cli
}

func TestParseFFprobeJSON_Fixtures(t *testing.T) {
	t.Run("iphone 10bit HDR rotated -90", func(t *testing.T) {
		info, err := parseFFprobeJSON(mustReadFixture(t, "ffprobe_iphone_hdr_rot90.json"))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if !info.IsHDR || info.PixFmt != "yuv420p10le" || info.ColorTransfer != "arib-std-b67" {
			t.Fatalf("expected HDR metadata, got %+v", info)
		}
		if info.RotationDeg != 270 {
			t.Fatalf("RotationDeg = %d, want 270", info.RotationDeg)
		}
		if info.DisplayWidth != 2160 || info.DisplayHeight != 3840 {
			t.Fatalf("Display = %dx%d, want 2160x3840", info.DisplayWidth, info.DisplayHeight)
		}
	})

	t.Run("android VFR + opus", func(t *testing.T) {
		info, err := parseFFprobeJSON(mustReadFixture(t, "ffprobe_android_vfr.json"))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if !info.IsVFR {
			t.Fatalf("expected IsVFR=true, got %+v", info)
		}
		if info.AudioCodec != "opus" {
			t.Fatalf("AudioCodec = %q, want opus", info.AudioCodec)
		}
	})
}

func TestNormalizeReels_AllAspectModesAndSecurityArgs(t *testing.T) {
	modes := []struct {
		aspect    AspectMode
		wantToken string
	}{
		{AspectCrop, "crop=1080:1920"},
		{AspectPadBlur, "boxblur=20:5"},
		{AspectPadBlack, "color=black"},
		{AspectPreserve, "scale='min(1080,iw)':-2"},
	}

	inputPath := filepath.Join(t.TempDir(), "input.mov")
	if err := os.WriteFile(inputPath, buildMinimalMP4(false, true, 12), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_android_vfr.json")

	for _, tc := range modes {
		t.Run(string(tc.aspect), func(t *testing.T) {
			var transcodeArgs []string
			fr := &fakeRunner{
				fn: func(_ context.Context, _ string, args []string, onLine func(string)) ([]byte, []byte, error) {
					if slices.Contains(args, "-version") {
						return []byte("ffmpeg version 7.1\n"), nil, nil
					}
					if slices.Contains(args, "-encoders") {
						return []byte(" V..... libx264 H.264\n A..... aac AAC\n"), nil, nil
					}
					if slices.Contains(args, "-show_streams") {
						return probeJSON, nil, nil
					}
					transcodeArgs = slices.Clone(args)
					outPath := args[len(args)-1]
					if err := os.WriteFile(outPath, buildMinimalMP4(true, false, 12), 0o600); err != nil {
						return nil, nil, err
					}
					if onLine != nil {
						onLine("out_time_us=6000000")
						onLine("speed=2.1x")
						onLine("progress=continue")
						onLine("out_time_us=12000000")
						onLine("progress=end")
					}
					return nil, nil, nil
				},
			}

			cli := newConfiguredTestCLI(t, fr)
			var progressCalls int
			res, err := cli.NormalizeReels(context.Background(), NormalizeOptions{
				InputPath:  inputPath,
				Target:     ProfileIGReel,
				AspectMode: tc.aspect,
				OnProgress: func(_ context.Context, _, _ float64, _ string) {
					progressCalls++
				},
			})
			if err != nil {
				t.Fatalf("NormalizeReels(%s): %v", tc.aspect, err)
			}
			defer func() { _ = res.Cleanup() }()

			if res.Action != "transcoded" || res.EncoderUsed != "libx264" {
				t.Fatalf("unexpected result: action=%q enc=%q", res.Action, res.EncoderUsed)
			}
			if progressCalls < 2 {
				t.Fatalf("expected progress callbacks, got %d", progressCalls)
			}

			joined := strings.Join(transcodeArgs, " ")
			for _, req := range []string{
				"-nostdin",
				"-protocol_whitelist file",
				"-i file:",
				tc.wantToken,
				"-pix_fmt yuv420p",
				"-flags +cgop",
				"-movflags +faststart",
				"-use_editlist 0",
				"rotate=0",
			} {
				if !strings.Contains(joined, req) {
					t.Errorf("argv missing %q: %s", req, joined)
				}
			}
		})
	}
}

func TestNormalizeReels_FastRemuxPath(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "compliant.mp4")
	if err := os.WriteFile(inputPath, buildMinimalMP4(false, false, 10), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}
	probeJSON := mustReadFixture(t, "ffprobe_compliant_reel.json")

	var remuxArgs []string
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
			remuxArgs = slices.Clone(args)
			outPath := args[len(args)-1]
			_ = os.WriteFile(outPath, buildMinimalMP4(true, false, 10), 0o600)
			return nil, nil, nil
		},
	}

	cli := newConfiguredTestCLI(t, fr)
	res, err := cli.NormalizeReels(context.Background(), NormalizeOptions{
		InputPath:      inputPath,
		Target:         ProfileIGReel,
		AspectMode:     AspectPadBlur,
		AllowRemuxOnly: true,
	})
	if err != nil {
		t.Fatalf("NormalizeReels fast_remux: %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if res.Action != "remuxed" || res.EncoderUsed != "copy" {
		t.Fatalf("expected remuxed/copy, got %q/%q", res.Action, res.EncoderUsed)
	}
	joined := strings.Join(remuxArgs, " ")
	if !strings.Contains(joined, "-c copy") || !strings.Contains(joined, "-movflags +faststart") {
		t.Fatalf("unexpected remux argv: %s", joined)
	}
}

func TestNormalizeReels_HWAccelFallbackToLibx264(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "in.mp4")
	_ = os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600)
	probeJSON := mustReadFixture(t, "ffprobe_android_vfr.json")

	attempts := 0
	fr := &fakeRunner{
		fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
			if slices.Contains(args, "-version") {
				return []byte("ffmpeg version 7.1\n"), nil, nil
			}
			if slices.Contains(args, "-encoders") {
				return []byte(" V..... libx264 H.264\n V..... h264_videotoolbox VT\n A..... aac AAC\n"), nil, nil
			}
			if slices.Contains(args, "-show_streams") {
				return probeJSON, nil, nil
			}
			attempts++
			if slices.Contains(args, "h264_videotoolbox") {
				return nil, []byte("hw init failed"), errors.New("exit status 1")
			}
			outPath := args[len(args)-1]
			_ = os.WriteFile(outPath, buildMinimalMP4(true, false, 10), 0o600)
			return nil, nil, nil
		},
	}

	cli := newConfiguredTestCLI(t, fr)
	res, err := cli.NormalizeReels(context.Background(), NormalizeOptions{
		InputPath:    inputPath,
		Target:       ProfileIGReel,
		AllowHWAccel: true,
	})
	if err != nil {
		t.Fatalf("expected fallback to libx264 to succeed, got %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if attempts != 2 || res.EncoderUsed != "libx264" {
		t.Fatalf("expected 2 attempts and libx264 fallback, got attempts=%d enc=%q", attempts, res.EncoderUsed)
	}
}

func TestNormalizeReels_RejectsDurationAndResolutionBombs(t *testing.T) {
	inputPath := filepath.Join(t.TempDir(), "bomb.mp4")
	_ = os.WriteFile(inputPath, buildMinimalMP4(true, false, 10), 0o600)

	for _, fixture := range []string{"ffprobe_duration_bomb.json", "ffprobe_res_bomb.json"} {
		t.Run(fixture, func(t *testing.T) {
			probeJSON := mustReadFixture(t, fixture)
			fr := &fakeRunner{
				fn: func(_ context.Context, _ string, args []string, _ func(string)) ([]byte, []byte, error) {
					if slices.Contains(args, "-version") {
						return []byte("ffmpeg version 7.1\n"), nil, nil
					}
					if slices.Contains(args, "-encoders") {
						return []byte(" V..... libx264 H.264\n A..... aac AAC\n"), nil, nil
					}
					return probeJSON, nil, nil
				},
			}
			cli := newConfiguredTestCLI(t, fr)
			_, err := cli.NormalizeReels(context.Background(), NormalizeOptions{InputPath: inputPath})
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeMediaInvalid {
				t.Fatalf("expected CodeMediaInvalid for %s, got %v", fixture, err)
			}
		})
	}
}

func TestProgressTracker_ThrottlingAndMonotonicity(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var events []float64
	tr := newProgressTracker(context.Background(), 100*time.Second, func(_ context.Context, prog, _ float64, _ string) {
		events = append(events, prog)
	}, func() time.Time { return now })

	// 1% emitted first.
	tr.HandleLine("out_time_us=1000000")
	tr.HandleLine("progress=continue")
	// 1.5% only 100ms later -> throttled!
	now = now.Add(100 * time.Millisecond)
	tr.HandleLine("out_time_us=1500000")
	tr.HandleLine("progress=continue")
	// 4% -> delta >= 2% -> emitted!
	tr.HandleLine("out_time_us=4000000")
	tr.HandleLine("progress=continue")
	// End -> 100% emitted!
	tr.HandleLine("progress=end")

	if len(events) != 3 {
		t.Fatalf("expected 3 throttled emissions, got %v", events)
	}
	if events[0] != 1 || events[1] != 4 || events[2] != 100 {
		t.Fatalf("unexpected progress events: %v", events)
	}
}

func TestSweepOrphans_RemovesStaleDirsOnly(t *testing.T) {
	base := t.TempDir()
	stale := filepath.Join(base, jobDirPrefix+"stale")
	fresh := filepath.Join(base, jobDirPrefix+"fresh")
	other := filepath.Join(base, "keep-me")
	for _, d := range []string{stale, fresh, other} {
		_ = os.MkdirAll(d, 0o700)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(stale, oldTime, oldTime)
	_ = os.Chtimes(other, oldTime, oldTime)

	removed, err := SweepOrphans(base, time.Hour)
	if err != nil {
		t.Fatalf("SweepOrphans: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale dir should be removed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh dir should remain")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unrelated dir should remain")
	}
}
