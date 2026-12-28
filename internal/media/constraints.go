// Package media implements media format validation, hosting (S3, self, mem),
// reachability probing, doctor checks, and SQLite-backed staging/lifecycle
// management (EPIC-06, architecture section 11.4).
package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// Target names a platform media slot in the frozen Constraints table.
type Target string

const (
	TargetThreadsImage Target = "threads_image"
	TargetThreadsVideo Target = "threads_video"
	TargetIGImage      Target = "ig_image"
)

// Canonical format identifiers returned by Inspect.
const (
	FormatJPEG = "jpeg"
	FormatPNG  = "png"
	FormatWebP = "webp"
	FormatGIF  = "gif"
	FormatHEIC = "heic"
	FormatMP4  = "mp4"
	FormatMOV  = "mov"
)

// Canonical video codec identifiers returned by Inspect.
const (
	CodecH264 = "h264"
	CodecHEVC = "hevc"
	CodecVP9  = "vp9"
	CodecAV1  = "av1"
	CodecAAC  = "aac"
)

const (
	// MaxImageBytes is the 8 MiB image cap (FR-051).
	MaxImageBytes int64 = 8 << 20
	// MaxVideoBytes is the 1 GiB video cap (FR-051).
	MaxVideoBytes int64 = 1 << 30
)

// ConstraintSpec describes the validation rules for one media Target.
type ConstraintSpec struct {
	Target         Target   `json:"target"`
	Formats        []string `json:"formats"`
	ContentTypes   []string `json:"content_types"`
	Codecs         []string `json:"codecs,omitempty"`
	MaxBytes       int64    `json:"max_bytes,omitempty"`
	MinWidth       int      `json:"min_width,omitempty"`
	MaxWidth       int      `json:"max_width,omitempty"`
	MaxAspectRatio float64  `json:"max_aspect_ratio,omitempty"`
	MaxDurationSec float64  `json:"max_duration_s,omitempty"`
}

// Constraints is the frozen format constraints table (STORY-06-01, FR-051).
var Constraints = map[Target]ConstraintSpec{
	TargetThreadsImage: {
		Target:         TargetThreadsImage,
		Formats:        []string{FormatJPEG, FormatPNG},
		ContentTypes:   []string{"image/jpeg", "image/png"},
		MaxBytes:       MaxImageBytes,
		MinWidth:       320,
		MaxWidth:       4096,
		MaxAspectRatio: 10.0,
	},
	TargetThreadsVideo: {
		Target:         TargetThreadsVideo,
		Formats:        []string{FormatMOV, FormatMP4},
		ContentTypes:   []string{"video/quicktime", "video/mp4"},
		Codecs:         []string{CodecH264, CodecHEVC},
		MaxBytes:       MaxVideoBytes,
		MaxWidth:       1920,
		MaxDurationSec: 300.0,
	},
	TargetIGImage: {
		Target:       TargetIGImage,
		Formats:      []string{FormatJPEG},
		ContentTypes: []string{"image/jpeg"},
		MaxBytes:     MaxImageBytes,
	},
}

// orderedTargets ensures deterministic JSON rendering of Constraints.
var orderedTargets = []Target{
	TargetThreadsImage,
	TargetThreadsVideo,
	TargetIGImage,
}

// ConstraintsJSON renders the frozen Constraints table in deterministic JSON order.
func ConstraintsJSON() ([]byte, error) {
	rows := make([]ConstraintSpec, 0, len(orderedTargets))
	for _, t := range orderedTargets {
		if spec, ok := Constraints[t]; ok {
			rows = append(rows, spec)
		}
	}
	b, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// MediaMeta holds inspected media properties (never trusted from filename or headers).
type MediaMeta struct {
	Format      string        `json:"format"`
	ContentType string        `json:"content_type"`
	Codec       string        `json:"codec,omitempty"`
	AudioCodec  string        `json:"audio_codec,omitempty"`
	Bytes       int64         `json:"bytes"`
	Width       int           `json:"width"`
	Height      int           `json:"height"`
	Duration    time.Duration `json:"duration,omitempty"`
}

// ValidatedMedia is returned by Validate on compliant input.
type ValidatedMedia struct {
	Target Target    `json:"target"`
	Meta   MediaMeta `json:"meta"`
	Ext    string    `json:"ext"`
}

// ValidateMeta validates inspected MediaMeta against the Constraints row for target.
func ValidateMeta(target Target, m MediaMeta) error {
	spec, ok := Constraints[target]
	if !ok {
		return errs.InvalidArgument("target", fmt.Sprintf("unknown media target %q", target))
	}

	format := strings.ToLower(strings.TrimSpace(m.Format))
	if format == "" || !slices.Contains(spec.Formats, format) {
		return mediaInvalid(
			"format",
			strings.Join(spec.Formats, "|"),
			format,
			fmt.Sprintf("unsupported media format %q for %s (allowed: %s); media is not transcoded", format, target, strings.Join(spec.Formats, ", ")),
		)
	}

	if len(spec.Codecs) > 0 {
		codec := strings.ToLower(strings.TrimSpace(m.Codec))
		if codec == "" || !slices.Contains(spec.Codecs, codec) {
			return mediaInvalid(
				"codec",
				strings.Join(spec.Codecs, "|"),
				codec,
				fmt.Sprintf("unsupported video codec %q for %s (allowed: %s); re-encode before staging because media is not transcoded", codec, target, strings.Join(spec.Codecs, ", ")),
			)
		}
	}

	if spec.MaxBytes > 0 && (m.Bytes <= 0 || m.Bytes > spec.MaxBytes) {
		return mediaInvalid(
			"bytes",
			spec.MaxBytes,
			m.Bytes,
			fmt.Sprintf("media size %d bytes exceeds limit %d bytes for %s; compress before staging because media is not transcoded", m.Bytes, spec.MaxBytes, target),
		)
	}

	if spec.MinWidth > 0 && m.Width < spec.MinWidth {
		return mediaInvalid(
			"width",
			fmt.Sprintf("%d..%d", spec.MinWidth, spec.MaxWidth),
			m.Width,
			fmt.Sprintf("media width %d px is below minimum %d px for %s; resize before staging because media is not transcoded", m.Width, spec.MinWidth, target),
		)
	}
	if spec.MaxWidth > 0 && (m.Width <= 0 || m.Width > spec.MaxWidth) {
		limitStr := fmt.Sprintf("<=%d", spec.MaxWidth)
		if spec.MinWidth > 0 {
			limitStr = fmt.Sprintf("%d..%d", spec.MinWidth, spec.MaxWidth)
		}
		return mediaInvalid(
			"width",
			limitStr,
			m.Width,
			fmt.Sprintf("media width %d px exceeds maximum %d px for %s; resize before staging because media is not transcoded", m.Width, spec.MaxWidth, target),
		)
	}

	if spec.MaxAspectRatio > 0 {
		if m.Width <= 0 || m.Height <= 0 {
			return mediaInvalid(
				"aspect_ratio",
				fmt.Sprintf("<=%.2f:1", spec.MaxAspectRatio),
				"0:0",
				fmt.Sprintf("invalid media dimensions %dx%d for %s; media is not transcoded", m.Width, m.Height, target),
			)
		}
		w := float64(m.Width)
		h := float64(m.Height)
		if w > spec.MaxAspectRatio*h || h > spec.MaxAspectRatio*w {
			actualRatio := math.Max(w/h, h/w)
			return mediaInvalid(
				"aspect_ratio",
				fmt.Sprintf("<=%.2f:1", spec.MaxAspectRatio),
				fmt.Sprintf("%.2f:1", actualRatio),
				fmt.Sprintf("media aspect ratio %.2f:1 exceeds %.0f:1 limit for %s; crop before staging because media is not transcoded", actualRatio, spec.MaxAspectRatio, target),
			)
		}
	}

	if spec.MaxDurationSec > 0 {
		maxDur := time.Duration(spec.MaxDurationSec * float64(time.Second))
		if m.Duration <= 0 || m.Duration > maxDur {
			return mediaInvalid(
				"duration",
				fmt.Sprintf("<=%.0fs", spec.MaxDurationSec),
				fmt.Sprintf("%.3fs", m.Duration.Seconds()),
				fmt.Sprintf("video duration %.3fs exceeds maximum %.0fs for %s; trim before staging because media is not transcoded", m.Duration.Seconds(), spec.MaxDurationSec, target),
			)
		}
	}

	return nil
}

// Validate sniffs data by magic bytes (ignoring filename extension), merges any
// caller-supplied fallback metadata for fields not present in a header, resolves
// the target from mediaType (or infers image vs video when empty), and checks
// every constraint in Constraints.
func Validate(mediaType, _ string, data []byte, meta MediaMeta) (ValidatedMedia, error) {
	var inspected MediaMeta
	if len(data) > 0 {
		var err error
		inspected, err = Inspect(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return ValidatedMedia{}, err
		}
		if inspected.Codec == "" && meta.Codec != "" {
			inspected.Codec = meta.Codec
		}
		if inspected.AudioCodec == "" && meta.AudioCodec != "" {
			inspected.AudioCodec = meta.AudioCodec
		}
		if inspected.Width == 0 && meta.Width > 0 {
			inspected.Width = meta.Width
		}
		if inspected.Height == 0 && meta.Height > 0 {
			inspected.Height = meta.Height
		}
		if inspected.Duration == 0 && meta.Duration > 0 {
			inspected.Duration = meta.Duration
		}
		if meta.Bytes > 0 {
			inspected.Bytes = meta.Bytes
		}
	} else {
		inspected = meta
	}

	target, err := resolveTarget(mediaType, inspected.Format)
	if err != nil {
		return ValidatedMedia{}, err
	}
	if err := ValidateMeta(target, inspected); err != nil {
		return ValidatedMedia{}, err
	}

	return ValidatedMedia{
		Target: target,
		Meta:   inspected,
		Ext:    ExtForFormat(inspected.Format),
	}, nil
}

func resolveTarget(mediaType, format string) (Target, error) {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "", "auto":
		switch strings.ToLower(strings.TrimSpace(format)) {
		case FormatMP4, FormatMOV:
			return TargetThreadsVideo, nil
		default:
			return TargetThreadsImage, nil
		}
	case string(TargetThreadsImage), "image", "image/jpeg", "image/png", "image/webp":
		return TargetThreadsImage, nil
	case string(TargetThreadsVideo), "video", "video/mp4", "video/quicktime":
		return TargetThreadsVideo, nil
	case string(TargetIGImage):
		return TargetIGImage, nil
	default:
		return "", errs.InvalidArgument("media_type", fmt.Sprintf("unknown media type %q", mediaType))
	}
}

func mediaInvalid(constraint string, limit, actual any, hint string) *errs.Error {
	return errs.New(
		errs.CodeMediaInvalid,
		fmt.Sprintf("media constraint %q failed", constraint),
		errs.WithDetails{
			"constraint": constraint,
			"limit":      limit,
			"actual":     actual,
		},
		errs.WithHint(hint),
	)
}
