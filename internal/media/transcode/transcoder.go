// Package transcode provides optional, capability-gated external ffmpeg/ffprobe
// video probing, Meta-compliant Reels/Stories/Threads normalization, and JPEG
// cover frame extraction with safe pure-Go fallback when ffmpeg is unavailable.
package transcode

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ProgressFunc mirrors publish.ProgressFunc without creating an import cycle.
// internal/mcpserver passes publish.ReportProgress directly as the callback.
type ProgressFunc func(ctx context.Context, progress, total float64, message string)

// AspectMode controls how NormalizeReels adapts non-9:16 source videos.
type AspectMode string

const (
	AspectCrop     AspectMode = "crop"      // center-fill 9:16 (1080x1920)
	AspectPadBlur  AspectMode = "pad_blur"  // blurred background + fitted foreground 9:16
	AspectPadBlack AspectMode = "pad_black" // solid black letterbox/pillarbox 9:16
	AspectPreserve AspectMode = "preserve"  // keep source AR, enforce even dims & max width
)

// TargetProfile selects Meta platform limits for normalization.
type TargetProfile string

const (
	ProfileIGReel       TargetProfile = "ig_reel"       // 1080x1920, 3s..15m, <=1 GiB
	ProfileIGStory      TargetProfile = "ig_story"      // 1080x1920, 1s..60s, <=100 MiB
	ProfileIGCarousel   TargetProfile = "ig_carousel"   // max 1080w, 3s..60s, <=100 MiB
	ProfileThreadsVideo TargetProfile = "threads_video" // max 1920w, <=5m, <=1 GiB
)

// CoverStrategy selects how ExtractCover picks a frame timestamp.
type CoverStrategy string

const (
	CoverStrategyOffset    CoverStrategy = "offset"
	CoverStrategyStart     CoverStrategy = "start"
	CoverStrategyMiddle    CoverStrategy = "middle"
	CoverStrategyThumbnail CoverStrategy = "thumbnail"
)

// Capabilities describes detected external ffmpeg/ffprobe availability and encoders.
type Capabilities struct {
	Available        bool     `json:"available"`
	DisabledReason   string   `json:"disabled_reason,omitempty"` // "not_found" | "disabled_by_config" | "remote_mode_disabled" | "missing_encoders"
	FFmpegPath       string   `json:"ffmpeg_path,omitempty"`
	FFprobePath      string   `json:"ffprobe_path,omitempty"`
	FFmpegVersion    string   `json:"ffmpeg_version,omitempty"`
	VideoEncoders    []string `json:"video_encoders,omitempty"` // subset of ["libx264","h264_videotoolbox","h264_nvenc"]
	HasAAC           bool     `json:"has_aac"`
	PreferredEncoder string   `json:"preferred_encoder,omitempty"`
}

// ProbeInfo holds normalized media stream and container metadata.
type ProbeInfo struct {
	Container       string        `json:"container"`         // "mp4" | "mov" | "webm" | "matroska" | ...
	VideoCodec      string        `json:"video_codec"`       // "h264" | "hevc" | "vp9" | "av1" | ...
	VideoProfile    string        `json:"video_profile"`     // "High" | "Main" | ...
	PixFmt          string        `json:"pix_fmt"`           // "yuv420p" | "yuv420p10le" | ...
	ColorTransfer   string        `json:"color_transfer"`    // "bt709" | "smpte2084" | "arib-std-b67"
	IsHDR           bool          `json:"is_hdr"`            // 10-bit or PQ/HLG transfer
	Width           int           `json:"width"`             // raw coded width
	Height          int           `json:"height"`            // raw coded height
	DisplayWidth    int           `json:"display_width"`     // post-rotation effective width
	DisplayHeight   int           `json:"display_height"`    // post-rotation effective height
	RotationDeg     int           `json:"rotation_deg"`      // normalized 0, 90, 180, 270
	FPS             float64       `json:"fps"`
	IsVFR           bool          `json:"is_vfr"`
	AudioCodec      string        `json:"audio_codec"` // "aac" | "opus" | "" (no audio)
	AudioSampleRate int           `json:"audio_sample_rate"`
	AudioChannels   int           `json:"audio_channels"`
	Duration        time.Duration `json:"duration"`
	BitrateBPS      int64         `json:"bitrate_bps"`
	SizeBytes       int64         `json:"size_bytes"`
	HasEditList     bool          `json:"has_edit_list"`
	FastStart       bool          `json:"fast_start"` // moov precedes mdat (checked via pure-Go BMFF scan)
	Source          string        `json:"source"`     // "ffprobe" | "bmff_fallback"
}

// NormalizeOptions configures NormalizeReels.
type NormalizeOptions struct {
	InputPath      string
	Target         TargetProfile
	AspectMode     AspectMode   // default: AspectPadBlur for Reels/Story, AspectPreserve for Threads/Carousel
	AllowRemuxOnly bool         // if true and probe proves strict compliance, stream-copy + faststart
	AllowHWAccel   bool         // opt-in hardware H.264 encoder with automatic libx264 fallback
	MaxOutputBytes int64        // defaults to target platform limit
	OnProgress     ProgressFunc // optional; nil-safe
}

// NormalizeResult holds the output path and metadata from NormalizeReels.
type NormalizeResult struct {
	OutputPath  string        // caller must consume/stage and call Cleanup()
	Action      string        // "remuxed" | "transcoded" | "passthrough"
	EncoderUsed string        // "copy" | "libx264" | "h264_videotoolbox" | "h264_nvenc"
	InputProbe  ProbeInfo
	OutputProbe ProbeInfo
	SizeBytes   int64
	Elapsed     time.Duration
	Cleanup     func() error // removes confined 0700 job temp dir
}

// CoverOptions configures ExtractCover.
type CoverOptions struct {
	InputPath  string
	Strategy   CoverStrategy // default: CoverStrategyOffset
	Offset     time.Duration // clamped to [0, duration-100ms]; default 0
	MaxWidth   int           // default 1080
	MaxBytes   int64         // default media.MaxImageBytes (8 MiB)
	OnProgress ProgressFunc
}

// CoverResult holds the extracted JPEG cover frame and metadata.
type CoverResult struct {
	OutputPath  string
	Width       int
	Height      int
	SizeBytes   int64
	Quality     int // ffmpeg mjpeg -q:v used (2, 5, or 8)
	TimestampMS int64
	Cleanup     func() error
}

// Transcoder is the capability-gated video probe/normalize/cover engine.
type Transcoder interface {
	Capabilities(ctx context.Context) Capabilities
	Probe(ctx context.Context, inputPath string) (ProbeInfo, error)
	NormalizeReels(ctx context.Context, opts NormalizeOptions) (NormalizeResult, error)
	ExtractCover(ctx context.Context, opts CoverOptions) (CoverResult, error)
}

// Config configures NewTranscoder.
type Config struct {
	FFmpegPath    string // "" = auto-detect PATH; "disabled" = force NoopTranscoder
	FFprobePath   string // "" = sibling of FFmpegPath, else PATH
	AllowHWAccel  bool
	WorkDir       string // base directory for 0700 timcp-xc-* scratch dirs; defaults to os.TempDir()
	MaxConcurrent int    // default 1, clamped to [1, 2]
	Mode          string // "local" | "daemon" | "remote"
}

// NewTranscoder builds a capability-gated Transcoder from cfg.
// It never spawns subprocesses at construction time; capability probing is lazy via sync.Once.
func NewTranscoder(cfg Config) Transcoder {
	if strings.EqualFold(strings.TrimSpace(cfg.FFmpegPath), "disabled") {
		return NewNoopTranscoder("disabled_by_config")
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Mode), "remote") {
		return NewNoopTranscoder("remote_mode_disabled")
	}
	return NewFFmpegCLI(cfg)
}

// FFmpegCommandHint builds an advisory, copy-pasteable ffmpeg CLI command for
// dry_run responses or fallback error hints.
func FFmpegCommandHint(inputPath string, target TargetProfile, aspect AspectMode) string {
	if aspect == "" {
		aspect = defaultAspectForTarget(target)
	}
	in := "<input.mp4>"
	if strings.TrimSpace(inputPath) != "" {
		in = fmt.Sprintf("%q", inputPath)
	}
	switch aspect {
	case AspectCrop:
		return fmt.Sprintf(`ffmpeg -i %s -vf "scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,setsar=1,format=yuv420p" -c:v libx264 -profile:v high -level:v 4.1 -pix_fmt yuv420p -r 30 -g 60 -flags +cgop -crf 23 -c:a aac -b:a 128k -ar 48000 -ac 2 -movflags +faststart -use_editlist 0 out.mp4`, in)
	case AspectPadBlack:
		return fmt.Sprintf(`ffmpeg -i %s -vf "scale=1080:1920:force_original_aspect_ratio=decrease,pad=1080:1920:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,format=yuv420p" -c:v libx264 -profile:v high -level:v 4.1 -pix_fmt yuv420p -r 30 -g 60 -flags +cgop -crf 23 -c:a aac -b:a 128k -ar 48000 -ac 2 -movflags +faststart -use_editlist 0 out.mp4`, in)
	case AspectPreserve:
		maxW := 1080
		if target == ProfileThreadsVideo {
			maxW = 1920
		}
		return fmt.Sprintf(`ffmpeg -i %s -vf "scale='min(%d,iw)':-2,setsar=1,format=yuv420p" -c:v libx264 -profile:v high -level:v 4.1 -pix_fmt yuv420p -r 30 -g 60 -flags +cgop -crf 23 -c:a aac -b:a 128k -ar 48000 -ac 2 -movflags +faststart -use_editlist 0 out.mp4`, in, maxW)
	case AspectPadBlur:
		return fmt.Sprintf(`ffmpeg -i %s -filter_complex "[0:v:0]scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,boxblur=20:5,setsar=1[bg];[0:v:0]scale=1080:1920:force_original_aspect_ratio=decrease,setsar=1[fg];[bg][fg]overlay=(W-w)/2:(H-h)/2,format=yuv420p[vout]" -map "[vout]" -map 0:a:0? -c:v libx264 -profile:v high -level:v 4.1 -pix_fmt yuv420p -r 30 -g 60 -flags +cgop -crf 23 -c:a aac -b:a 128k -ar 48000 -ac 2 -movflags +faststart -use_editlist 0 out.mp4`, in)
	default:
		return fmt.Sprintf(`ffmpeg -i %s -filter_complex "[0:v:0]scale=1080:1920:force_original_aspect_ratio=increase,crop=1080:1920,boxblur=20:5,setsar=1[bg];[0:v:0]scale=1080:1920:force_original_aspect_ratio=decrease,setsar=1[fg];[bg][fg]overlay=(W-w)/2:(H-h)/2,format=yuv420p[vout]" -map "[vout]" -map 0:a:0? -c:v libx264 -profile:v high -level:v 4.1 -pix_fmt yuv420p -r 30 -g 60 -flags +cgop -crf 23 -c:a aac -b:a 128k -ar 48000 -ac 2 -movflags +faststart -use_editlist 0 out.mp4`, in)
	}
}
