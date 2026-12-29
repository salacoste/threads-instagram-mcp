package transcode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const capabilityProbeTimeout = 5 * time.Second

// allowlistedVideoEncoders defines the exact H.264 encoders accepted from `ffmpeg -encoders`.
var allowlistedVideoEncoders = []string{
	"libx264",
	"h264_videotoolbox",
	"h264_nvenc",
}

// FFmpegCLI executes external ffmpeg/ffprobe binaries with lazy capability discovery.
type FFmpegCLI struct {
	cfg    Config
	runner cmdRunner
	look   func(file string) (string, error)
	stat   func(name string) (os.FileInfo, error)

	sem chan struct{}

	capOnce sync.Once
	caps    Capabilities
}

// NewFFmpegCLI creates an FFmpegCLI with lazy capability probing and bounded concurrency.
func NewFFmpegCLI(cfg Config) *FFmpegCLI {
	maxConc := cfg.MaxConcurrent
	if maxConc < 1 {
		maxConc = 1
	}
	if maxConc > 2 {
		maxConc = 2
	}
	return &FFmpegCLI{
		cfg:    cfg,
		runner: execCmdRunner{},
		look:   exec.LookPath,
		stat:   os.Stat,
		sem:    make(chan struct{}, maxConc),
	}
}

// Capabilities lazily probes ffmpeg/ffprobe binaries and allowlisted encoders once per process.
func (f *FFmpegCLI) Capabilities(ctx context.Context) Capabilities {
	f.capOnce.Do(func() {
		f.caps = f.detectCapabilities(ctx)
	})
	// Return a copy of slices so callers cannot mutate cached state.
	out := f.caps
	if len(f.caps.VideoEncoders) > 0 {
		out.VideoEncoders = slices.Clone(f.caps.VideoEncoders)
	}
	return out
}

func (f *FFmpegCLI) detectCapabilities(ctx context.Context) Capabilities {
	if strings.EqualFold(strings.TrimSpace(f.cfg.FFmpegPath), "disabled") {
		return Capabilities{Available: false, DisabledReason: "disabled_by_config"}
	}
	if strings.EqualFold(strings.TrimSpace(f.cfg.Mode), "remote") {
		return Capabilities{Available: false, DisabledReason: "remote_mode_disabled"}
	}

	ffmpegBin, ok := f.resolveBinary(f.cfg.FFmpegPath, "ffmpeg")
	if !ok {
		return Capabilities{Available: false, DisabledReason: "not_found"}
	}

	ffprobeBin, ok := f.resolveFFprobe(f.cfg.FFprobePath, ffmpegBin)
	if !ok {
		return Capabilities{
			Available:      false,
			DisabledReason: "not_found",
			FFmpegPath:     ffmpegBin,
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, capabilityProbeTimeout)
	defer cancel()

	verOut, _, verErr := f.runner.Run(probeCtx, ffmpegBin, []string{"-nostdin", "-hide_banner", "-version"}, nil)
	if verErr != nil {
		return Capabilities{
			Available:      false,
			DisabledReason: "not_found",
			FFmpegPath:     ffmpegBin,
			FFprobePath:    ffprobeBin,
		}
	}
	version := parseFFmpegVersion(string(verOut))

	encOut, _, encErr := f.runner.Run(probeCtx, ffmpegBin, []string{"-nostdin", "-hide_banner", "-encoders"}, nil)
	if encErr != nil {
		return Capabilities{
			Available:      false,
			DisabledReason: "missing_encoders",
			FFmpegPath:     ffmpegBin,
			FFprobePath:    ffprobeBin,
			FFmpegVersion:  version,
		}
	}

	videoEncs, hasAAC := parseAllowlistedEncoders(string(encOut))
	preferred := selectPreferredEncoder(videoEncs, f.cfg.AllowHWAccel)

	avail := hasAAC && len(videoEncs) > 0
	reason := ""
	if !avail {
		reason = "missing_encoders"
	}
	return Capabilities{
		Available:        avail,
		DisabledReason:   reason,
		FFmpegPath:       ffmpegBin,
		FFprobePath:      ffprobeBin,
		FFmpegVersion:    version,
		VideoEncoders:    videoEncs,
		HasAAC:           hasAAC,
		PreferredEncoder: preferred,
	}
}

func (f *FFmpegCLI) resolveBinary(explicit, name string) (string, bool) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		// Reject relative CWD paths (must be an absolute path).
		if !filepath.IsAbs(explicit) {
			return "", false
		}
		if f.isRegularExecutable(explicit) {
			return filepath.Clean(explicit), true
		}
		return "", false
	}

	found, err := f.look(name)
	if err != nil || strings.TrimSpace(found) == "" {
		return "", false
	}
	// Reject relative CWD hits even if a custom look function returns one.
	if !filepath.IsAbs(found) {
		return "", false
	}
	if !f.isRegularExecutable(found) {
		return "", false
	}
	return filepath.Clean(found), true
}

func (f *FFmpegCLI) resolveFFprobe(explicit, ffmpegBin string) (string, bool) {
	if strings.TrimSpace(explicit) != "" {
		return f.resolveBinary(explicit, "ffprobe")
	}
	// If ffmpeg was explicitly configured, check sibling ffprobe first.
	if strings.TrimSpace(f.cfg.FFmpegPath) != "" && ffmpegBin != "" {
		siblingName := "ffprobe"
		if runtime.GOOS == "windows" || strings.HasSuffix(strings.ToLower(ffmpegBin), ".exe") {
			siblingName = "ffprobe.exe"
		}
		sibling := filepath.Join(filepath.Dir(ffmpegBin), siblingName)
		if f.isRegularExecutable(sibling) {
			return filepath.Clean(sibling), true
		}
	}
	return f.resolveBinary("", "ffprobe")
}

func (f *FFmpegCLI) isRegularExecutable(path string) bool {
	fi, err := f.stat(path)
	if err != nil || fi == nil || fi.IsDir() || !fi.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return false
	}
	return true
}

func parseFFmpegVersion(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ffmpeg version ") {
			rest := strings.TrimPrefix(line, "ffmpeg version ")
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return ""
}

func parseAllowlistedEncoders(out string) (video []string, hasAAC bool) {
	foundVideo := make(map[string]bool, len(allowlistedVideoEncoders))
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		flags := fields[0]
		name := fields[1]
		if len(flags) < 6 {
			continue
		}
		switch flags[0] {
		case 'V':
			if slices.Contains(allowlistedVideoEncoders, name) {
				foundVideo[name] = true
			}
		case 'A':
			if name == "aac" {
				hasAAC = true
			}
		}
	}
	for _, enc := range allowlistedVideoEncoders {
		if foundVideo[enc] {
			video = append(video, enc)
		}
	}
	return video, hasAAC
}

func selectPreferredEncoder(videoEncs []string, allowHW bool) string {
	if len(videoEncs) == 0 {
		return ""
	}
	if allowHW {
		for _, hw := range []string{"h264_videotoolbox", "h264_nvenc"} {
			if slices.Contains(videoEncs, hw) {
				return hw
			}
		}
	}
	if slices.Contains(videoEncs, "libx264") {
		return "libx264"
	}
	return videoEncs[0]
}
