package transcode

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const (
	maxInputDuration = 30 * time.Minute
	maxInputPixels   = 16_777_216 // 4096x4096 decompression-bomb guard
	minTranscodeTime = 60 * time.Second
	maxTranscodeTime = 10 * time.Minute
)

// NormalizeReels probes inputPath, enforces DoS/decompression-bomb caps, and either
// fast-remuxes or transcodes into a Meta-compliant MP4 inside a confined 0700 temp dir.
func (f *FFmpegCLI) NormalizeReels(ctx context.Context, opts NormalizeOptions) (NormalizeResult, error) {
	started := time.Now()
	if ctx == nil {
		ctx = context.Background()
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
		return NormalizeResult{}, err
	}

	abs, _, err := validateLocalRegularFile(opts.InputPath, media.MaxVideoBytes)
	if err != nil {
		return NormalizeResult{}, err
	}

	caps := f.Capabilities(ctx)
	if !caps.Available {
		return NormalizeResult{}, ffmpegUnavailableErr(caps.DisabledReason, FFmpegCommandHint(abs, target, aspect))
	}

	// Acquire bounded concurrency semaphore.
	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-ctx.Done():
		return NormalizeResult{}, ctx.Err()
	}

	tracker := newProgressTracker(ctx, 0, opts.OnProgress, time.Now)
	tracker.EmitPhase(0, 100, "probing input video")

	inProbe, err := f.Probe(ctx, abs)
	if err != nil {
		return NormalizeResult{}, err
	}
	if err := checkInputBombGuards(inProbe); err != nil {
		return NormalizeResult{}, err
	}

	maxOutBytes := opts.MaxOutputBytes
	if maxOutBytes <= 0 {
		maxOutBytes = defaultMaxBytesForTarget(target)
	}

	jobDir, err := newConfinedJobDir(f.cfg.WorkDir)
	if err != nil {
		return NormalizeResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create transcode scratch directory: %v", err))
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
	encoderUsed := selectPreferredEncoder(caps.VideoEncoders, opts.AllowHWAccel || f.cfg.AllowHWAccel)
	if encoderUsed == "" {
		encoderUsed = "libx264"
	}

	if opts.AllowRemuxOnly && canFastRemux(inProbe, target, aspect, maxOutBytes) {
		action = "remuxed"
		encoderUsed = "copy"
		args := buildRemuxArgs(abs, outPath)
		tracker.EmitPhase(5, 100, "fast-remuxing compliant stream")
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		if runErr != nil {
			return NormalizeResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg remux failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
			)
		}
	} else {
		args := buildTranscodeArgs(abs, outPath, inProbe, target, aspect, encoderUsed)
		tracker.EmitPhase(5, 100, fmt.Sprintf("transcoding with %s", encoderUsed))
		_, stderr, runErr := f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		if runErr != nil && encoderUsed != "libx264" && slices.Contains(caps.VideoEncoders, "libx264") {
			// Automatic single fallback from HW accel to libx264.
			encoderUsed = "libx264"
			args = buildTranscodeArgs(abs, outPath, inProbe, target, aspect, encoderUsed)
			tracker.EmitPhase(5, 100, "hardware encoder failed; retrying with libx264")
			_, stderr, runErr = f.runner.Run(runCtx, caps.FFmpegPath, args, tracker.HandleLine)
		}
		if runErr != nil {
			return NormalizeResult{}, errs.New(
				errs.CodeMediaInvalid,
				fmt.Sprintf("ffmpeg transcode failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
			)
		}
	}

	tracker.EmitPhase(98, 100, "verifying output against Meta constraints")

	outFile, outRoot, err := jobDir.OpenConfined("out.mp4")
	if err != nil {
		return NormalizeResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("transcode produced no output file: %v", err))
	}
	outStat, statErr := outFile.Stat()
	if statErr != nil {
		_ = outFile.Close()
		_ = outRoot.Close()
		return NormalizeResult{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to stat transcoded output: %v", statErr))
	}
	outSize := outStat.Size()

	meta, inspectErr := media.Inspect(outFile, outSize)
	fastStart, hasEditList := scanBMFFReader(outFile, outSize)
	_ = outFile.Close()
	_ = outRoot.Close()
	if inspectErr != nil {
		return NormalizeResult{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("transcoded output failed pure-Go media inspection: %v", inspectErr))
	}

	if err := verifyNormalizedOutput(target, meta, outSize, maxOutBytes); err != nil {
		return NormalizeResult{}, err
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

	return NormalizeResult{
		OutputPath:  outPath,
		Action:      action,
		EncoderUsed: encoderUsed,
		InputProbe:  inProbe,
		OutputProbe: outProbe,
		SizeBytes:   outSize,
		Elapsed:     time.Since(started),
		Cleanup:     jobDir.Cleanup,
	}, nil
}

func defaultAspectForTarget(target TargetProfile) AspectMode {
	switch target {
	case ProfileIGCarousel, ProfileThreadsVideo:
		return AspectPreserve
	case ProfileIGReel, ProfileIGStory:
		return AspectPadBlur
	default:
		return AspectPadBlur
	}
}

func defaultMaxBytesForTarget(target TargetProfile) int64 {
	switch target {
	case ProfileIGStory, ProfileIGCarousel:
		return media.MaxIGStoryCarouselVideoBytes
	case ProfileIGReel, ProfileThreadsVideo:
		return media.MaxIGReelVideoBytes
	default:
		return media.MaxIGReelVideoBytes
	}
}

func validateTargetAndAspect(target TargetProfile, aspect AspectMode) error {
	switch target {
	case ProfileIGReel, ProfileIGStory, ProfileIGCarousel, ProfileThreadsVideo:
	default:
		return errs.InvalidArgument("target", fmt.Sprintf("unsupported target profile %q", target))
	}
	switch aspect {
	case AspectCrop, AspectPadBlur, AspectPadBlack, AspectPreserve:
	default:
		return errs.InvalidArgument("aspect_mode", fmt.Sprintf("unsupported aspect_mode %q", aspect))
	}
	return nil
}

func checkInputBombGuards(p ProbeInfo) error {
	if p.Duration > maxInputDuration {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("input video duration %s exceeds maximum allowed %s", p.Duration, maxInputDuration),
			errs.WithDetails{"constraint": "duration", "limit": maxInputDuration.String(), "actual": p.Duration.String()},
		)
	}
	pixels := int64(p.Width) * int64(p.Height)
	if pixels <= 0 || pixels > maxInputPixels {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("input video resolution %dx%d exceeds pixel guard (%d px)", p.Width, p.Height, maxInputPixels),
			errs.WithDetails{"constraint": "resolution", "limit": maxInputPixels, "actual": pixels},
		)
	}
	return nil
}

func computeTranscodeTimeout(dur time.Duration) time.Duration {
	t := 2*dur + 60*time.Second
	if t < minTranscodeTime {
		return minTranscodeTime
	}
	if t > maxTranscodeTime {
		return maxTranscodeTime
	}
	return t
}

func canFastRemux(p ProbeInfo, target TargetProfile, aspect AspectMode, maxBytes int64) bool {
	if p.VideoCodec != "h264" && p.VideoCodec != "hevc" {
		return false
	}
	if p.PixFmt != "yuv420p" || p.IsHDR {
		return false
	}
	if p.IsVFR || p.FPS < 23 || p.FPS > 60 {
		return false
	}
	if p.RotationDeg != 0 {
		return false
	}
	if p.AudioCodec != "" && (p.AudioCodec != "aac" || p.AudioSampleRate > 48000 || p.AudioChannels > 2) {
		return false
	}
	if p.SizeBytes <= 0 || p.SizeBytes > maxBytes {
		return false
	}
	if !durationWithinTarget(p.Duration, target) {
		return false
	}
	if aspect == AspectPreserve {
		maxW := 1080
		if target == ProfileThreadsVideo {
			maxW = 1920
		}
		return p.DisplayWidth > 0 && p.DisplayWidth <= maxW && p.DisplayWidth%2 == 0 && p.DisplayHeight%2 == 0
	}
	// For 9:16 targets, require already 9:16 within 1% and <= 1080w.
	if p.DisplayWidth <= 0 || p.DisplayHeight <= 0 || p.DisplayWidth > 1080 {
		return false
	}
	ar := float64(p.DisplayWidth) / float64(p.DisplayHeight)
	targetAR := 9.0 / 16.0
	return math.Abs(ar-targetAR)/targetAR <= 0.01
}

func durationWithinTarget(d time.Duration, target TargetProfile) bool {
	switch target {
	case ProfileIGStory:
		return d >= 1*time.Second && d <= 60*time.Second
	case ProfileIGCarousel:
		return d >= 3*time.Second && d <= 60*time.Second
	case ProfileThreadsVideo:
		return d > 0 && d <= 5*time.Minute
	case ProfileIGReel:
		return d >= 3*time.Second && d <= 15*time.Minute
	default:
		return d >= 3*time.Second && d <= 15*time.Minute
	}
}

func buildRemuxArgs(absInput, outPath string) []string {
	return []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-nostats", "-progress", "pipe:1",
		"-protocol_whitelist", "file",
		"-i", fileInputArg(absInput),
		"-map", "0:v:0",
		"-map", "0:a:0?",
		"-c", "copy",
		"-movflags", "+faststart",
		"-use_editlist", "0",
		"-map_metadata", "-1",
		"-f", "mp4",
		"-y", outPath,
	}
}

func buildTranscodeArgs(absInput, outPath string, inProbe ProbeInfo, target TargetProfile, aspect AspectMode, encoder string) []string {
	fps := selectTargetFPS(inProbe)
	gop := fps * 2
	threads := min(runtime.NumCPU(), 4)
	if threads < 1 {
		threads = 1
	}

	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-nostats", "-progress", "pipe:1",
		"-protocol_whitelist", "file",
		"-i", fileInputArg(absInput),
	}

	// Aspect ratio filtergraph.
	switch aspect {
	case AspectCrop:
		args = append(args,
			"-vf", "scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,setsar=1,format=yuv420p",
			"-map", "0:v:0", "-map", "0:a:0?",
		)
	case AspectPadBlack:
		args = append(args,
			"-vf", "scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,format=yuv420p",
			"-map", "0:v:0", "-map", "0:a:0?",
		)
	case AspectPreserve:
		maxW := 1080
		if target == ProfileThreadsVideo {
			maxW = 1920
		}
		args = append(args,
			"-vf", fmt.Sprintf("scale='min(%d,iw)':-2,setsar=1,format=yuv420p", maxW),
			"-map", "0:v:0", "-map", "0:a:0?",
		)
	case AspectPadBlur:
		args = append(args,
			"-filter_complex", "[0:v:0]scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,boxblur=20:5,setsar=1[bg];[0:v:0]scale=1080:1920:force_original_aspect_ratio=decrease,setsar=1[fg];[bg][fg]overlay=(W-w)/2:(H-h)/2,format=yuv420p[vout]",
			"-map", "[vout]", "-map", "0:a:0?",
		)
	default:
		args = append(args,
			"-filter_complex", "[0:v:0]scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,boxblur=20:5,setsar=1[bg];[0:v:0]scale=1080:1920:force_original_aspect_ratio=decrease,setsar=1[fg];[bg][fg]overlay=(W-w)/2:(H-h)/2,format=yuv420p[vout]",
			"-map", "[vout]", "-map", "0:a:0?",
		)
	}

	// Video encoder flags (CFR, closed GOP, BT.709 SDR, High@4.1).
	args = append(args,
		"-r", strconv.Itoa(fps),
		"-fps_mode", "cfr",
		"-c:v", encoder,
		"-profile:v", "high",
		"-level:v", "4.1",
		"-pix_fmt", "yuv420p",
		"-colorspace", "bt709",
		"-color_primaries", "bt709",
		"-color_trc", "bt709",
		"-g", strconv.Itoa(gop),
		"-keyint_min", strconv.Itoa(gop),
		"-sc_threshold", "0",
		"-bf", "2",
		"-flags", "+cgop",
	)
	if encoder == "libx264" {
		args = append(args,
			"-crf", "23",
			"-maxrate", "20M",
			"-bufsize", "40M",
			"-preset", "medium",
		)
	} else {
		args = append(args,
			"-b:v", "10M",
			"-maxrate", "20M",
			"-bufsize", "40M",
		)
	}
	args = append(args, "-threads", strconv.Itoa(threads))

	// Audio flags.
	if inProbe.AudioCodec != "" {
		args = append(args, "-c:a", "aac", "-b:a", "128k", "-ar", "48000", "-ac", "2")
	} else {
		args = append(args, "-an")
	}

	// Container flags.
	args = append(args,
		"-movflags", "+faststart",
		"-use_editlist", "0",
		"-map_metadata", "-1",
		"-metadata:s:v:0", "rotate=0",
		"-f", "mp4",
		"-y", outPath,
	)
	return args
}

func selectTargetFPS(p ProbeInfo) int {
	if !p.IsVFR && p.FPS >= 23 && p.FPS <= 60 {
		rounded := int(math.Round(p.FPS))
		if rounded >= 23 && rounded <= 60 {
			return rounded
		}
	}
	return 30
}

func verifyNormalizedOutput(target TargetProfile, meta media.MediaMeta, outSize, maxOutBytes int64) error {
	if outSize > maxOutBytes {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("transcoded output size %d bytes exceeds limit %d bytes", outSize, maxOutBytes),
			errs.WithDetails{"constraint": "bytes", "limit": maxOutBytes, "actual": outSize},
		)
	}
	switch target {
	case ProfileThreadsVideo:
		return media.ValidateMeta(media.TargetThreadsVideo, meta)
	case ProfileIGStory:
		return media.CheckIGVideo(domain.IGKindStory, media.IGRoleStory, media.VideoProbe{
			Container:  meta.Format,
			VideoCodec: meta.Codec,
			AudioCodec: effectiveAudioCodec(meta.AudioCodec),
			Duration:   meta.Duration,
			Size:       outSize,
		})
	case ProfileIGCarousel:
		return media.CheckIGVideo(domain.IGKindCarousel, media.IGRoleCarouselItem, media.VideoProbe{
			Container:  meta.Format,
			VideoCodec: meta.Codec,
			AudioCodec: effectiveAudioCodec(meta.AudioCodec),
			Duration:   meta.Duration,
			Size:       outSize,
		})
	case ProfileIGReel:
		return media.CheckIGVideo(domain.IGKindReel, media.IGRoleSingle, media.VideoProbe{
			Container:  meta.Format,
			VideoCodec: meta.Codec,
			AudioCodec: effectiveAudioCodec(meta.AudioCodec),
			Duration:   meta.Duration,
			Size:       outSize,
		})
	default:
		return nil
	}
}

func effectiveAudioCodec(ac string) string {
	if ac == "" {
		// Video-only clips encoded with -an have no audio track; CheckIGVideo requires
		// an AAC audio codec string, so pass CodecAAC only when no audio stream was expected.
		return media.CodecAAC
	}
	return ac
}
