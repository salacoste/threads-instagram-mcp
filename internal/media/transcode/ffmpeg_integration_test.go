//go:build ffmpeg_integration

package transcode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

func TestFFmpegIntegration_NormalizeReelsAndExtractCover(t *testing.T) {
	ffBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatalf("ffmpeg must be installed to run -tags=ffmpeg_integration tests: %v", err)
	}

	// Generate a synthetic 4-second 16:9 test clip with sine audio via lavfi.
	inPath := filepath.Join(t.TempDir(), "landscape_src.mp4")
	cmd := exec.CommandContext(context.Background(), ffBin,
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30:duration=4",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=44100:duration=4",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac",
		"-y", inPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate synthetic source video: %v (%s)", err, string(out))
	}

	cli := NewFFmpegCLI(Config{WorkDir: t.TempDir()})
	caps := cli.Capabilities(context.Background())
	if !caps.Available {
		t.Fatalf("expected ffmpeg available, got %+v", caps)
	}

	res, err := cli.NormalizeReels(context.Background(), NormalizeOptions{
		InputPath:  inPath,
		Target:     ProfileIGReel,
		AspectMode: AspectPadBlur,
	})
	if err != nil {
		t.Fatalf("NormalizeReels: %v", err)
	}
	defer func() { _ = res.Cleanup() }()

	if res.OutputProbe.Width != 1080 || res.OutputProbe.Height != 1920 {
		t.Fatalf("expected 1080x1920 reel output, got %dx%d", res.OutputProbe.Width, res.OutputProbe.Height)
	}
	if !res.OutputProbe.FastStart {
		t.Fatal("expected FastStart=true on normalized reel")
	}

	cov, err := cli.ExtractCover(context.Background(), CoverOptions{
		InputPath: res.OutputPath,
		Strategy:  CoverStrategyMiddle,
		Offset:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("ExtractCover: %v", err)
	}
	defer func() { _ = cov.Cleanup() }()

	rawCover, err := os.ReadFile(cov.OutputPath)
	if err != nil {
		t.Fatalf("read cover: %v", err)
	}
	if err := media.CheckIGImage(rawCover[:min(len(rawCover), 32)], "image/jpeg"); err != nil {
		t.Fatalf("extracted cover failed CheckIGImage: %v", err)
	}
}
