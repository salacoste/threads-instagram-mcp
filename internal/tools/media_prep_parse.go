package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MediaPrepareVideoArgs holds strictly validated arguments for media_prepare_video.
type MediaPrepareVideoArgs struct {
	Path           string
	Target         string // "ig_reel" | "ig_story" | "ig_carousel" | "threads_video"
	AspectMode     string // "crop" | "pad_blur" | "pad_black" | "preserve"
	FastRemux      bool
	AllowHWAccel   bool
	OutputPath     string
	AutoStage      bool
	DryRun         bool
	MaxOutputBytes int64
}

// MediaExtractCoverArgs holds strictly validated arguments for media_extract_cover.
type MediaExtractCoverArgs struct {
	Path              string
	Strategy          string // "offset" | "start" | "middle" | "thumbnail"
	TimestampMS       int64
	MaxWidth          int
	ContactSheetCount int // 0 (single cover) or 4..6 (mutually exclusive with AutoStage)
	OutputPath        string
	AutoStage         bool
	DryRun            bool
}

type rawMediaPrepareVideoArgs struct {
	Path           string `json:"path"`
	Target         string `json:"target"`
	AspectMode     string `json:"aspect_mode"`
	FastRemux      bool   `json:"fast_remux"`
	AllowHWAccel   bool   `json:"allow_hwaccel"`
	OutputPath     string `json:"output_path"`
	AutoStage      bool   `json:"auto_stage"`
	DryRun         bool   `json:"dry_run"`
	MaxOutputBytes *int64 `json:"max_output_bytes"`
}

type rawMediaExtractCoverArgs struct {
	Path              string `json:"path"`
	Strategy          string `json:"strategy"`
	TimestampMS       *int64 `json:"timestamp_ms"`
	MaxWidth          *int   `json:"max_width"`
	ContactSheetCount *int   `json:"contact_sheet_count"`
	OutputPath        string `json:"output_path"`
	AutoStage         bool   `json:"auto_stage"`
	DryRun            bool   `json:"dry_run"`
}

// ParseMediaPrepareVideoArgs strictly decodes and validates media_prepare_video arguments.
// When remoteMode is true, local path/output_path arguments are hard-blocked (NFR-29-2)
// before any filesystem or subprocess operation.
func ParseMediaPrepareVideoArgs(raw json.RawMessage, remoteMode bool) (MediaPrepareVideoArgs, error) {
	var in rawMediaPrepareVideoArgs
	if err := decodeStrictJSON(raw, &in); err != nil {
		return MediaPrepareVideoArgs{}, err
	}

	pathVal := strings.TrimSpace(in.Path)
	outVal := strings.TrimSpace(in.OutputPath)
	if remoteMode {
		if pathVal != "" {
			return MediaPrepareVideoArgs{}, errs.InvalidArgument("path", "local media paths are not allowed in remote mode")
		}
		if outVal != "" {
			return MediaPrepareVideoArgs{}, errs.InvalidArgument("output_path", "local output paths are not allowed in remote mode")
		}
		return MediaPrepareVideoArgs{}, errs.InvalidArgument("path", "local media preparation is not allowed in remote mode")
	}

	if pathVal == "" {
		return MediaPrepareVideoArgs{}, errs.InvalidArgument("path", "path is required")
	}
	if strings.ContainsRune(pathVal, '\x00') {
		return MediaPrepareVideoArgs{}, errs.InvalidArgument("path", "path contains invalid NUL byte")
	}

	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target == "" {
		target = "ig_reel"
	}
	switch target {
	case "ig_reel", "ig_story", "ig_carousel", "threads_video":
	default:
		return MediaPrepareVideoArgs{}, errs.InvalidArgument("target", fmt.Sprintf("unsupported target %q; allowed: ig_reel, ig_story, ig_carousel, threads_video", in.Target))
	}

	aspect := strings.ToLower(strings.TrimSpace(in.AspectMode))
	if aspect == "" {
		switch target {
		case "ig_carousel", "threads_video":
			aspect = "preserve"
		default:
			aspect = "pad_blur"
		}
	}
	switch aspect {
	case "crop", "pad_blur", "pad_black", "preserve":
	default:
		return MediaPrepareVideoArgs{}, errs.InvalidArgument("aspect_mode", fmt.Sprintf("unsupported aspect_mode %q; allowed: crop, pad_blur, pad_black, preserve", in.AspectMode))
	}

	var maxOut int64
	if in.MaxOutputBytes != nil {
		if *in.MaxOutputBytes < 1 {
			return MediaPrepareVideoArgs{}, errs.InvalidArgument("max_output_bytes", "max_output_bytes must be >= 1")
		}
		maxOut = *in.MaxOutputBytes
	}

	return MediaPrepareVideoArgs{
		Path:           pathVal,
		Target:         target,
		AspectMode:     aspect,
		FastRemux:      in.FastRemux,
		AllowHWAccel:   in.AllowHWAccel,
		OutputPath:     outVal,
		AutoStage:      in.AutoStage,
		DryRun:         in.DryRun,
		MaxOutputBytes: maxOut,
	}, nil
}

// ParseMediaExtractCoverArgs strictly decodes and validates media_extract_cover arguments.
// When remoteMode is true, local path/output_path arguments are hard-blocked (NFR-29-2).
func ParseMediaExtractCoverArgs(raw json.RawMessage, remoteMode bool) (MediaExtractCoverArgs, error) {
	var in rawMediaExtractCoverArgs
	if err := decodeStrictJSON(raw, &in); err != nil {
		return MediaExtractCoverArgs{}, err
	}

	pathVal := strings.TrimSpace(in.Path)
	outVal := strings.TrimSpace(in.OutputPath)
	if remoteMode {
		if pathVal != "" {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("path", "local media paths are not allowed in remote mode")
		}
		if outVal != "" {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("output_path", "local output paths are not allowed in remote mode")
		}
		return MediaExtractCoverArgs{}, errs.InvalidArgument("path", "local cover extraction is not allowed in remote mode")
	}

	if pathVal == "" {
		return MediaExtractCoverArgs{}, errs.InvalidArgument("path", "path is required")
	}
	if strings.ContainsRune(pathVal, '\x00') {
		return MediaExtractCoverArgs{}, errs.InvalidArgument("path", "path contains invalid NUL byte")
	}

	strategy := strings.ToLower(strings.TrimSpace(in.Strategy))
	if strategy == "" {
		strategy = "offset"
	}
	switch strategy {
	case "offset", "start", "middle", "thumbnail":
	default:
		return MediaExtractCoverArgs{}, errs.InvalidArgument("strategy", fmt.Sprintf("unsupported strategy %q; allowed: offset, start, middle, thumbnail", in.Strategy))
	}

	var tsMS int64
	if in.TimestampMS != nil {
		if *in.TimestampMS < 0 {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("timestamp_ms", "timestamp_ms must be >= 0")
		}
		tsMS = *in.TimestampMS
	}

	maxW := 1080
	if in.MaxWidth != nil {
		if *in.MaxWidth < 160 || *in.MaxWidth > 2048 {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("max_width", "max_width must be between 160 and 2048")
		}
		maxW = *in.MaxWidth
	}

	var contactSheetCount int
	if in.ContactSheetCount != nil {
		if *in.ContactSheetCount < 4 || *in.ContactSheetCount > 6 {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("contact_sheet_count", "contact_sheet_count must be between 4 and 6")
		}
		if in.AutoStage {
			return MediaExtractCoverArgs{}, errs.InvalidArgument("contact_sheet_count", "contact_sheet_count is mutually exclusive with auto_stage: true")
		}
		contactSheetCount = *in.ContactSheetCount
	}

	return MediaExtractCoverArgs{
		Path:              pathVal,
		Strategy:          strategy,
		TimestampMS:       tsMS,
		MaxWidth:          maxW,
		ContactSheetCount: contactSheetCount,
		OutputPath:        outVal,
		AutoStage:         in.AutoStage,
		DryRun:            in.DryRun,
	}, nil
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errs.InvalidArgument("arguments", fmt.Sprintf("invalid arguments: %v", err))
	}
	return nil
}
