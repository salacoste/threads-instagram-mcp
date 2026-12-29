package transcode

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const ffprobeTimeout = 15 * time.Second

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  ffprobeFormat   `json:"format"`
}

type ffprobeStream struct {
	CodecType      string              `json:"codec_type"`
	CodecName      string              `json:"codec_name"`
	Profile        string              `json:"profile"`
	PixFmt         string              `json:"pix_fmt"`
	ColorTransfer  string              `json:"color_transfer"`
	Width          int                 `json:"width"`
	Height         int                 `json:"height"`
	RFrameRate     string              `json:"r_frame_rate"`
	AvgFrameRate   string              `json:"avg_frame_rate"`
	SampleRate     string              `json:"sample_rate"`
	Channels       int                 `json:"channels"`
	Duration       string              `json:"duration"`
	BitRate        string              `json:"bit_rate"`
	Tags           map[string]string   `json:"tags"`
	SideDataList   []ffprobeSideData   `json:"side_data_list"`
}

type ffprobeSideData struct {
	SideDataType string `json:"side_data_type"`
	Rotation     any    `json:"rotation"` // ffprobe emits int or float or string
}

type ffprobeFormat struct {
	FormatName string `json:"format_name"`
	Duration   string `json:"duration"`
	Size       string `json:"size"`
	BitRate    string `json:"bit_rate"`
}

// Probe runs ffprobe on inputPath (or degrades to pure-Go media.Inspect when ffmpeg/ffprobe
// is unavailable) and augments with pure-Go ISO-BMFF faststart/elst detection.
func (f *FFmpegCLI) Probe(ctx context.Context, inputPath string) (ProbeInfo, error) {
	abs, fi, err := validateLocalRegularFile(inputPath, media.MaxVideoBytes)
	if err != nil {
		return ProbeInfo{}, err
	}

	caps := f.Capabilities(ctx)
	if !caps.Available || caps.FFprobePath == "" {
		return probeBMFFFallback(abs)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	pCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()

	args := []string{
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		"-protocol_whitelist", "file",
		"-i", fileInputArg(abs),
	}
	stdout, stderr, runErr := f.runner.Run(pCtx, caps.FFprobePath, args, nil)
	if runErr != nil {
		return ProbeInfo{}, errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("ffprobe failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
		)
	}

	info, err := parseFFprobeJSON(stdout)
	if err != nil {
		return ProbeInfo{}, err
	}
	if info.SizeBytes <= 0 {
		info.SizeBytes = fi.Size()
	}
	if info.Container == "mp4" || info.Container == "mov" {
		info.FastStart, info.HasEditList = scanBMFF(abs)
	}
	return info, nil
}

func fileInputArg(absPath string) string {
	if runtime.GOOS == "windows" {
		// On Windows, "file:C:\..." works with forward slashes as "file:///C:/..."
		return "file:///" + strings.ReplaceAll(absPath, "\\", "/")
	}
	return "file:" + absPath
}

func parseFFprobeJSON(data []byte) (ProbeInfo, error) {
	var raw ffprobeOutput
	if err := json.Unmarshal(data, &raw); err != nil {
		return ProbeInfo{}, errs.New(errs.CodeMediaInvalid, fmt.Sprintf("unable to parse ffprobe JSON output: %v", err))
	}

	info := ProbeInfo{
		Container: normalizeContainerName(raw.Format.FormatName),
		Source:    "ffprobe",
	}

	if durSec, ok := parseFloat(raw.Format.Duration); ok && durSec > 0 {
		info.Duration = time.Duration(durSec * float64(time.Second))
	}
	if sz, err := strconv.ParseInt(strings.TrimSpace(raw.Format.Size), 10, 64); err == nil && sz > 0 {
		info.SizeBytes = sz
	}
	if br, err := strconv.ParseInt(strings.TrimSpace(raw.Format.BitRate), 10, 64); err == nil && br > 0 {
		info.BitrateBPS = br
	}

	var foundVideo, foundAudio bool
	for _, st := range raw.Streams {
		switch st.CodecType {
		case "video":
			if foundVideo {
				continue
			}
			foundVideo = true
			info.VideoCodec = strings.ToLower(strings.TrimSpace(st.CodecName))
			info.VideoProfile = strings.TrimSpace(st.Profile)
			info.PixFmt = strings.ToLower(strings.TrimSpace(st.PixFmt))
			info.ColorTransfer = strings.ToLower(strings.TrimSpace(st.ColorTransfer))
			info.IsHDR = isHDRStream(info.PixFmt, info.ColorTransfer)
			info.Width = st.Width
			info.Height = st.Height
			info.RotationDeg = extractRotation(st)
			if info.RotationDeg == 90 || info.RotationDeg == 270 {
				info.DisplayWidth = st.Height
				info.DisplayHeight = st.Width
			} else {
				info.DisplayWidth = st.Width
				info.DisplayHeight = st.Height
			}

			rFPS := parseRational(st.RFrameRate)
			avgFPS := parseRational(st.AvgFrameRate)
			if avgFPS > 0 {
				info.FPS = avgFPS
			} else {
				info.FPS = rFPS
			}
			if rFPS > 0 && avgFPS > 0 {
				diff := math.Abs(rFPS-avgFPS) / math.Max(rFPS, avgFPS)
				if diff > 0.01 {
					info.IsVFR = true
				}
			}

			if info.Duration == 0 {
				if durSec, ok := parseFloat(st.Duration); ok && durSec > 0 {
					info.Duration = time.Duration(durSec * float64(time.Second))
				}
			}
		case "audio":
			if foundAudio {
				continue
			}
			foundAudio = true
			info.AudioCodec = strings.ToLower(strings.TrimSpace(st.CodecName))
			if sr, err := strconv.Atoi(strings.TrimSpace(st.SampleRate)); err == nil && sr > 0 {
				info.AudioSampleRate = sr
			}
			info.AudioChannels = st.Channels
		}
	}

	if !foundVideo {
		return ProbeInfo{}, errs.New(
			errs.CodeMediaInvalid,
			"input file contains no video stream",
			errs.WithDetails{"constraint": "stream", "limit": "video"},
		)
	}
	return info, nil
}

func normalizeContainerName(formatName string) string {
	lower := strings.ToLower(strings.TrimSpace(formatName))
	if lower == "" {
		return "unknown"
	}
	parts := strings.Split(lower, ",")
	hasMP4 := false
	hasMOV := false
	for _, p := range parts {
		switch strings.TrimSpace(p) {
		case "mp4":
			hasMP4 = true
		case "mov":
			hasMOV = true
		case "webm":
			return "webm"
		case "matroska":
			return "matroska"
		}
	}
	if hasMP4 {
		return "mp4"
	}
	if hasMOV {
		return "mov"
	}
	return strings.TrimSpace(parts[0])
}

func isHDRStream(pixFmt, colorTransfer string) bool {
	if strings.Contains(pixFmt, "10") || strings.Contains(pixFmt, "12") || strings.Contains(pixFmt, "16") {
		return true
	}
	switch colorTransfer {
	case "smpte2084", "arib-std-b67", "smpte428":
		return true
	default:
		return false
	}
}

func extractRotation(st ffprobeStream) int {
	for _, sd := range st.SideDataList {
		if sd.Rotation == nil {
			continue
		}
		if deg, ok := parseAnyFloat(sd.Rotation); ok {
			return normalizeRotation(int(math.Round(deg)))
		}
	}
	if st.Tags != nil {
		if raw, ok := st.Tags["rotate"]; ok {
			if deg, ok := parseFloat(raw); ok {
				return normalizeRotation(int(math.Round(deg)))
			}
		}
	}
	return 0
}

func normalizeRotation(deg int) int {
	// Normalize arbitrary signed degrees (e.g. -90 -> 270, 450 -> 90) to {0, 90, 180, 270}.
	d := ((deg % 360) + 360) % 360
	switch {
	case d >= 45 && d < 135:
		return 90
	case d >= 135 && d < 225:
		return 180
	case d >= 225 && d < 315:
		return 270
	default:
		return 0
	}
}

func parseRational(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "0/0" {
		return 0
	}
	numStr, denStr, ok := strings.Cut(s, "/")
	if !ok {
		v, _ := parseFloat(s)
		return v
	}
	num, ok1 := parseFloat(numStr)
	den, ok2 := parseFloat(denStr)
	if !ok1 || !ok2 || den == 0 {
		return 0
	}
	return num / den
}

func parseFloat(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "N/A" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func parseAnyFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case int:
		return float64(x), true
	case string:
		return parseFloat(x)
	default:
		return 0, false
	}
}
