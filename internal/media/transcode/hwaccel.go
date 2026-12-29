package transcode

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

// HWAccelMode controls optional hardware H.264 encoder selection (--ffmpeg-hwaccel).
type HWAccelMode string

const (
	// HWAccelNone forces deterministic software libx264 encoding (default).
	HWAccelNone HWAccelMode = "none"
	// HWAccelAuto selects an OS-appropriate hardware H.264 encoder when available,
	// with automatic single-retry fallback to libx264 on any non-zero exit.
	HWAccelAuto HWAccelMode = "auto"
)

// PrepareResult extends NormalizeResult with non-fatal warnings (for example,
// hardware encoder fallback notices).
type PrepareResult struct {
	NormalizeResult
	Warnings []string `json:"warnings,omitempty"`
}

// ParseHWAccelMode validates a --ffmpeg-hwaccel flag value ("none" or "auto").
// Empty input defaults to HWAccelNone.
func ParseHWAccelMode(raw string) (HWAccelMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(HWAccelNone):
		return HWAccelNone, nil
	case string(HWAccelAuto):
		return HWAccelAuto, nil
	default:
		return "", errs.InvalidArgument("ffmpeg_hwaccel", fmt.Sprintf("unsupported ffmpeg_hwaccel %q; allowed: none, auto", raw))
	}
}

// SelectVideoEncoder chooses the H.264 video encoder for the target OS, mode,
// and detected ffmpeg Capabilities.
//
// When mode is HWAccelAuto:
//   - "darwin" selects "h264_videotoolbox" if present in caps.VideoEncoders.
//   - "linux" or "windows" selects "h264_nvenc" if present in caps.VideoEncoders.
//
// In all other cases (including HWAccelNone or missing HW encoder), it returns "libx264".
func SelectVideoEncoder(goos string, mode HWAccelMode, caps Capabilities) string {
	if mode == HWAccelAuto {
		switch strings.ToLower(strings.TrimSpace(goos)) {
		case "darwin":
			if slices.Contains(caps.VideoEncoders, "h264_videotoolbox") {
				return "h264_videotoolbox"
			}
		case "linux", "windows":
			if slices.Contains(caps.VideoEncoders, "h264_nvenc") {
				return "h264_nvenc"
			}
		}
	}
	return "libx264"
}

// RunNormalizeWithHWFallback runs video normalization using tc with explicit
// HWAccelMode selection and automatic single-retry fallback to libx264 on any
// non-zero hardware encoder exit code.
func RunNormalizeWithHWFallback(ctx context.Context, tc Transcoder, opts NormalizeOptions, mode HWAccelMode) (PrepareResult, error) {
	if tc == nil {
		return PrepareResult{}, ffmpegUnavailableErr("not_found", FFmpegCommandHint(opts.InputPath, opts.Target, opts.AspectMode))
	}
	if cli, ok := tc.(*FFmpegCLI); ok {
		return cli.RunNormalizeWithHWFallback(ctx, opts, mode)
	}
	if mode == HWAccelAuto {
		opts.AllowHWAccel = true
	}
	res, err := tc.NormalizeReels(ctx, opts)
	if err != nil {
		return PrepareResult{}, err
	}
	return PrepareResult{NormalizeResult: res}, nil
}

// RunNormalizeWithHWFallback probes, normalizes, and verifies a local video file
// using SelectVideoEncoder(runtime.GOOS, mode, caps). If a hardware encoder fails
// with any non-zero exit code, it retries once with libx264 and records
// EncoderUsed="libx264" along with a non-fatal warning in PrepareResult.Warnings.
func (f *FFmpegCLI) RunNormalizeWithHWFallback(ctx context.Context, opts NormalizeOptions, mode HWAccelMode) (PrepareResult, error) {
	return f.runNormalizeWithHWFallback(ctx, opts, mode, runtime.GOOS)
}

func (f *FFmpegCLI) runNormalizeWithHWFallback(ctx context.Context, opts NormalizeOptions, mode HWAccelMode, goos string) (PrepareResult, error) {
	started := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}

	effectiveMode := mode
	if effectiveMode == "" {
		if opts.AllowHWAccel || f.cfg.AllowHWAccel {
			effectiveMode = HWAccelAuto
		} else {
			effectiveMode = HWAccelNone
		}
	} else {
		parsed, err := ParseHWAccelMode(string(effectiveMode))
		if err != nil {
			return PrepareResult{}, err
		}
		effectiveMode = parsed
	}

	target := opts.Target
	if target == "" {
		target = ProfileIGReel
	}
	aspect := opts.AspectMode
	if aspect == "" {
		aspect = defaultAspectForTarget(target)
	}
	if err := validateTargetAndAspect(target, aspect); err != nil {
		return PrepareResult{}, err
	}

	abs, _, err := validateLocalRegularFile(opts.InputPath, media.MaxVideoBytes)
	if err != nil {
		return PrepareResult{}, err
	}

	caps := f.Capabilities(ctx)
	if !caps.Available {
		return PrepareResult{}, ffmpegUnavailableErr(caps.DisabledReason, FFmpegCommandHint(abs, target, aspect))
	}

	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-ctx.Done():
		return PrepareResult{}, ctx.Err()
	}

	tracker := newProgressTracker(ctx, 0, opts.OnProgress, time.Now)
	tracker.EmitPhase(0, 100, "probing input video")

	inProbe, err := f.Probe(ctx, abs)
	if err != nil {
		return PrepareResult{}, err
	}
	if err := checkInputBombGuards(inProbe); err != nil {
		return PrepareResult{}, err
	}

	maxOutBytes := opts.MaxOutputBytes
	if maxOutBytes <= 0 {
		maxOutBytes = defaultMaxBytesForTarget(target)
	}

	jobDir, err := newConfinedJobDir(f.cfg.WorkDir)
	if err != nil {
		return PrepareResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create transcode scratch directory: %v", err))
	}
	success := false
	defer func() {
		if !success {
			_ = jobDir.Cleanup()
		}
	}()

	outPath := jobDir.Path("out.mp4")
	tracker.totalDur = inProbe.Duration

	timeout := computeTranscodeTimeout(inProbe.Duration)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	action := "transcoded"
	encoderUsed := SelectVideoEncoder(goos, effectiveMode, caps)
	var warnings []string

	if opts.AllowRemuxOnly && canFastRemux(inProbe, target, aspect, maxOutBytes) {
		action = "remuxed"
		encoderUsed = "copy"
		args := buildRemuxArgs(abs, outPath)
		tracker.EmitPhase(5, 100, "fast-remuxing compliant stream")
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		if runErr != nil {
			return PrepareResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg remux failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
			)
		}
	} else {
		args := buildTranscodeArgs(abs, outPath, inProbe, target, aspect, encoderUsed)
		tracker.EmitPhase(5, 100, fmt.Sprintf("transcoding with %s", encoderUsed))
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		if runErr != nil && encoderUsed != "libx264" && slices.Contains(caps.VideoEncoders, "libx264") {
			failedEnc := encoderUsed
			reason := strings.TrimSpace(string(stderr))
			if reason == "" {
				reason = runErr.Error()
			}
			warnings = append(warnings, fmt.Sprintf("hardware encoder %s failed (%s); automatically retried with libx264", failedEnc, reason))

			encoderUsed = "libx264"
			args = buildTranscodeArgs(abs, outPath, inProbe, target, aspect, encoderUsed)
			tracker.EmitPhase(5, 100, "hardware encoder failed; retrying with libx264")
			_, stderr, runErr = f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		}
		if runErr != nil {
			return PrepareResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg transcode failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
			)
		}
	}

	tracker.EmitPhase(98, 100, "verifying output against Meta constraints")

	outFile, outRoot, err := jobDir.OpenConfined("out.mp4")
	if err != nil {
		return PrepareResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("transcode produced no output file: %v", err))
	}
	outStat, statErr := outFile.Stat()
	if statErr != nil {
		_ = outFile.Close()
		_ = outRoot.Close()
		return PrepareResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to stat transcoded output: %v", statErr))
	}
	outSize := outStat.Size()

	meta, inspectErr := media.Inspect(outFile, outSize)
	fastStart, hasEditList := scanBMFFReader(outFile, outSize)
	_ = outFile.Close()
	_ = outRoot.Close()
	if inspectErr != nil {
		return PrepareResult{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("transcoded output failed pure-Go media inspection: %v", inspectErr))
	}

	if err := verifyNormalizedOutput(target, meta, outSize, maxOutBytes); err != nil {
		return PrepareResult{}, err
	}

	outProbe := ProbeInfo{
		Container:     meta.Format,
		VideoCodec:    meta.Codec,
		AudioCodec:    meta.AudioCodec,
		Width:         meta.Width,
		Height:        meta.Height,
		DisplayWidth:  meta.Width,
		DisplayHeight: meta.Height,
		Duration:      meta.Duration,
		SizeBytes:     outSize,
		FastStart:     fastStart,
		HasEditList:   hasEditList,
		Source:        "bmff_fallback",
	}

	tracker.EmitPhase(100, 100, "done")
	success = true

	return PrepareResult{
		NormalizeResult: NormalizeResult{
			OutputPath:  outPath,
			Action:      action,
			EncoderUsed: encoderUsed,
			InputProbe:  inProbe,
			OutputProbe: outProbe,
			SizeBytes:   outSize,
			Elapsed:     time.Since(started),
			Cleanup:     jobDir.Cleanup,
		},
		Warnings: warnings,
	}, nil
}
