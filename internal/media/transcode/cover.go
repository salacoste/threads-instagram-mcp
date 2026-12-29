package transcode

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const coverTimeout = 30 * time.Second

// ExtractCover extracts a single baseline JPEG cover frame from a local video file,
// clamping the timestamp to [0, max(0, duration-100ms)], downgrading JPEG quality
// (2 -> 5 -> 8) if needed to fit <= MaxBytes (default 8 MiB), and verifying with
// media.CheckIGImage.
func (f *FFmpegCLI) ExtractCover(ctx context.Context, opts CoverOptions) (CoverResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	abs, _, err := validateLocalRegularFile(opts.InputPath, media.MaxVideoBytes)
	if err != nil {
		return CoverResult{}, err
	}

	strategy := opts.Strategy
	if strategy == "" {
		strategy = CoverStrategyOffset
	}
	switch strategy {
	case CoverStrategyOffset, CoverStrategyStart, CoverStrategyMiddle, CoverStrategyThumbnail:
	default:
		return CoverResult{}, errs.InvalidArgument("strategy", fmt.Sprintf("unsupported cover strategy %q", strategy))
	}

	maxWidth := opts.MaxWidth
	if maxWidth <= 0 {
		maxWidth = 1080
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = media.MaxImageBytes
	}

	caps := f.Capabilities(ctx)
	if !caps.Available {
		return CoverResult{}, ffmpegUnavailableErr(caps.DisabledReason, "Use ig_publish thumb_offset (ms) for Reels cover selection without ffmpeg.")
	}

	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-ctx.Done():
		return CoverResult{}, ctx.Err()
	}

	inProbe, err := f.Probe(ctx, abs)
	if err != nil {
		return CoverResult{}, err
	}

	clampedOffset := resolveCoverOffset(strategy, opts.Offset, inProbe.Duration)

	jobDir, err := newConfinedJobDir(f.cfg.WorkDir)
	if err != nil {
		return CoverResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create cover scratch directory: %v", err))
	}
	success := false
	defer func() {
		if !success {
			_ = jobDir.Cleanup()
		}
	}()

	outPath := jobDir.Path("cover.jpg")
	runCtx, cancel := context.WithTimeout(ctx, coverTimeout)
	defer cancel()

	qualities := []int{2, 5, 8}
	var (
		usedQ    int
		meta     media.MediaMeta
		outBytes int64
	)

	for _, q := range qualities {
		args := buildCoverArgs(abs, outPath, strategy, clampedOffset, maxWidth, q)
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, nil)
		if runErr != nil {
			return CoverResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg cover extraction failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
			)
		}

		fOut, root, oErr := jobDir.OpenConfined("cover.jpg")
		if oErr != nil {
			return CoverResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("cover extraction produced no output: %v", oErr))
		}
		fi, sErr := fOut.Stat()
		if sErr != nil {
			_ = fOut.Close()
			_ = root.Close()
			return CoverResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to stat extracted cover: %v", sErr))
		}
		outBytes = fi.Size()

		if outBytes > maxBytes {
			_ = fOut.Close()
			_ = root.Close()
			usedQ = q
			continue
		}

		head := make([]byte, min(outBytes, 32))
		_, _ = fOut.ReadAt(head, 0)
		if cErr := media.CheckIGImage(head, "image/jpeg"); cErr != nil {
			_ = fOut.Close()
			_ = root.Close()
			return CoverResult{}, cErr
		}
		m, iErr := media.Inspect(fOut, outBytes)
		_ = fOut.Close()
		_ = root.Close()
		if iErr != nil {
			return CoverResult{}, iErr
		}
		usedQ = q
		meta = m
		break
	}

	if outBytes > maxBytes {
		return CoverResult{}, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("extracted cover JPEG (%d bytes) exceeds limit %d bytes even at lowest quality", outBytes, maxBytes),
			errs.WithDetails{"constraint": "bytes", "limit": maxBytes, "actual": outBytes},
		)
	}

	success = true
	return CoverResult{
		OutputPath:  outPath,
		Width:       meta.Width,
		Height:      meta.Height,
		SizeBytes:   outBytes,
		Quality:     usedQ,
		TimestampMS: clampedOffset.Milliseconds(),
		Cleanup:     jobDir.Cleanup,
	}, nil
}

func resolveCoverOffset(strategy CoverStrategy, offset, duration time.Duration) time.Duration {
	switch strategy {
	case CoverStrategyStart:
		return 0
	case CoverStrategyMiddle:
		if duration > 0 {
			offset = duration / 2
		} else {
			offset = 0
		}
	case CoverStrategyThumbnail:
		if offset < 0 {
			offset = 0
		}
	case CoverStrategyOffset:
		if offset < 0 {
			offset = 0
		}
	}
	return clampCoverOffset(offset, duration)
}

func clampCoverOffset(offset, duration time.Duration) time.Duration {
	if offset < 0 {
		offset = 0
	}
	if duration <= 0 {
		return offset
	}
	maxOff := max(duration-100*time.Millisecond, 0)
	if offset > maxOff {
		return maxOff
	}
	return offset
}

func buildCoverArgs(absInput, outPath string, strategy CoverStrategy, offset time.Duration, maxWidth, quality int) []string {
	vf := fmt.Sprintf("scale='min(%d,iw)':-2,setsar=1", maxWidth)
	if strategy == CoverStrategyThumbnail {
		vf = "thumbnail=n=100," + vf
	}
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
	}
	if strategy != CoverStrategyThumbnail {
		args = append(args, "-ss", fmt.Sprintf("%.3f", offset.Seconds()))
	}
	args = append(args,
		"-protocol_whitelist", "file",
		"-i", fileInputArg(absInput),
		"-frames:v", "1",
		"-vf", vf,
		"-q:v", strconv.Itoa(quality),
		"-f", "image2",
		"-vcodec", "mjpeg",
		"-y", outPath,
	)
	return args
}
