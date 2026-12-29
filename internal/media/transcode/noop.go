package transcode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

// NoopTranscoder is the safe fallback when ffmpeg/ffprobe is absent, disabled,
// or running in --mode=remote.
type NoopTranscoder struct {
	reason string
}

// NewNoopTranscoder returns a NoopTranscoder reporting the given disabled reason.
func NewNoopTranscoder(reason string) *NoopTranscoder {
	if reason == "" {
		reason = "not_found"
	}
	return &NoopTranscoder{reason: reason}
}

// Capabilities reports Available=false and the disabled reason.
func (n *NoopTranscoder) Capabilities(_ context.Context) Capabilities {
	return Capabilities{
		Available:      false,
		DisabledReason: n.reason,
	}
}

// Probe degrades gracefully to pure-Go media.Inspect + ISO-BMFF box scanning.
func (n *NoopTranscoder) Probe(_ context.Context, inputPath string) (ProbeInfo, error) {
	return probeBMFFFallback(inputPath)
}

// NormalizeReels fails closed with errs.CodeUnavailable and an OS-specific install hint.
func (n *NoopTranscoder) NormalizeReels(_ context.Context, opts NormalizeOptions) (NormalizeResult, error) {
	return NormalizeResult{}, ffmpegUnavailableErr(n.reason, FFmpegCommandHint(opts.InputPath, opts.Target, opts.AspectMode))
}

// ExtractCover fails closed with errs.CodeUnavailable and an OS-specific install hint.
func (n *NoopTranscoder) ExtractCover(_ context.Context, _ CoverOptions) (CoverResult, error) {
	return CoverResult{}, ffmpegUnavailableErr(n.reason, "Use ig_publish thumb_offset (ms) for Reels cover selection without ffmpeg.")
}

func probeBMFFFallback(inputPath string) (ProbeInfo, error) {
	abs, fi, err := validateLocalRegularFile(inputPath, media.MaxVideoBytes)
	if err != nil {
		return ProbeInfo{}, err
	}
	// #nosec G304 -- abs is validated as a clean regular file path.
	f, err := os.Open(abs)
	if err != nil {
		return ProbeInfo{}, errs.New(errs.CodeNotFound, fmt.Sprintf("unable to open media file: %v", err))
	}
	defer func() { _ = f.Close() }()

	meta, err := media.Inspect(f, fi.Size())
	if err != nil {
		return ProbeInfo{}, err
	}
	fastStart, hasEditList := scanBMFFReader(f, fi.Size())

	return ProbeInfo{
		Container:     meta.Format,
		VideoCodec:    meta.Codec,
		AudioCodec:    meta.AudioCodec,
		Width:         meta.Width,
		Height:        meta.Height,
		DisplayWidth:  meta.Width,
		DisplayHeight: meta.Height,
		Duration:      meta.Duration,
		SizeBytes:     fi.Size(),
		FastStart:     fastStart,
		HasEditList:   hasEditList,
		Source:        "bmff_fallback",
	}, nil
}

func validateLocalRegularFile(inputPath string, maxBytes int64) (string, os.FileInfo, error) {
	if inputPath == "" {
		return "", nil, errs.InvalidArgument("path", "input media path is required")
	}
	abs, err := filepath.Abs(inputPath)
	if err != nil {
		return "", nil, errs.InvalidArgument("path", fmt.Sprintf("invalid path: %v", err))
	}
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, errs.New(errs.CodeNotFound, "input media file not found")
		}
		return "", nil, errs.New(errs.CodeInvalidArgument, fmt.Sprintf("unable to stat input media file: %v", err))
	}
	if fi.IsDir() || !fi.Mode().IsRegular() {
		return "", nil, errs.InvalidArgument("path", "input media path must be a regular file")
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return "", nil, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("input media size %d bytes exceeds limit %d bytes", fi.Size(), maxBytes),
			errs.WithDetails{"constraint": "bytes", "limit": maxBytes, "actual": fi.Size()},
		)
	}
	return filepath.Clean(abs), fi, nil
}

func ffmpegUnavailableErr(reason, cmdHint string) *errs.Error {
	details := errs.WithDetails{
		"reason":     "ffmpeg_unavailable",
		"capability": "transcode",
	}
	if reason != "" {
		details["disabled_reason"] = reason
	}
	if cmdHint != "" {
		details["ffmpeg_command_hint"] = cmdHint
	}
	return errs.New(
		errs.CodeUnavailable,
		"ffmpeg/ffprobe transcoding is unavailable",
		details,
		errs.WithHint(installFFmpegHint()),
	)
}

func installFFmpegHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "Install ffmpeg with `brew install ffmpeg` (or configure --ffmpeg-path)."
	case "windows":
		return "Install ffmpeg with `winget install Gyan.FFmpeg` (or configure --ffmpeg-path)."
	default:
		return "Install ffmpeg with `apt install ffmpeg` (or configure --ffmpeg-path)."
	}
}
