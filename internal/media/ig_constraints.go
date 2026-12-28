package media

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// IGRole identifies the Instagram placement role used for video constraints
// (STORY-16-07).
type IGRole string

const (
	IGRoleSingle       IGRole = "single"
	IGRoleCarouselItem IGRole = "carousel_item"
	IGRoleStory        IGRole = "story"
)

const (
	// MaxIGReelVideoBytes is the 1 GiB size limit for IG single video / reel (STORY-16-07).
	MaxIGReelVideoBytes int64 = MaxVideoBytes
	// MaxIGStoryCarouselVideoBytes is the 100 MiB size limit for IG story / carousel video (STORY-16-07).
	MaxIGStoryCarouselVideoBytes int64 = 100 << 20
)

// VideoProbe carries container, codec, duration, and byte-size metadata for
// Instagram video constraint validation (STORY-16-07).
type VideoProbe struct {
	Container  string
	VideoCodec string
	AudioCodec string
	Duration   time.Duration
	Size       int64
}

// LookupInfo describes a resolved staged media item or probed remote URL
// inspected before publishing (STORY-16-06, STORY-16-07).
type LookupInfo struct {
	ID          string
	URL         string
	ContentType string
	Head        []byte
	SHA256      string
	Bytes       int64
	Width       int
	Height      int
	Format      string
	VideoCodec  string
	AudioCodec  string
	Duration    time.Duration
}

// Lookup resolves staged media IDs and probes remote URLs during pre-publish
// argument parsing without uploading to MediaHost (STORY-16-06, STORY-16-07).
type Lookup interface {
	LookupStaged(id string) (LookupInfo, error)
	LookupURL(rawURL string) (LookupInfo, error)
}

// CheckIGImage enforces Instagram's JPEG-only image requirement (STORY-16-06 AC3).
// When head bytes are provided, magic bytes FF D8 FF are strictly required (ignoring
// any spoofed Content-Type). When head is empty (e.g. a remote URL probe result),
// Content-Type must normalize to "image/jpeg".
func CheckIGImage(head []byte, contentType string) error {
	if len(head) > 0 {
		if len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF {
			return nil
		}
		return igJPEGOnlyError(sniffIGImageKind(head))
	}

	ct := normalizeMediaType(contentType)
	if ct == "image/jpeg" {
		return nil
	}
	if ct == "" {
		ct = "missing"
	}
	return igJPEGOnlyError(ct)
}

func sniffIGImageKind(head []byte) string {
	switch {
	case len(head) < 3:
		return "truncated"
	case len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}):
		return "image/png"
	case len(head) >= 6 && (bytes.Equal(head[:6], []byte("GIF87a")) || bytes.Equal(head[:6], []byte("GIF89a"))):
		return "image/gif"
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return "unknown"
	}
}

func igJPEGOnlyError(actual string) *errs.Error {
	return errs.New(
		errs.CodeMediaInvalid,
		fmt.Sprintf("Instagram image must be JPEG (got %s)", actual),
		errs.WithDetails{
			"reason": "jpeg_only",
			"actual": actual,
		},
		errs.WithHint("Instagram only accepts JPEG images; convert the image to JPEG before publishing because media is not transcoded."),
	)
}

// CheckIGVideo enforces Instagram's container, video/audio codec, duration, and size
// constraints per placement role (STORY-16-07 AC4).
func CheckIGVideo(kind domain.IGKind, role IGRole, p VideoProbe) error {
	effRole, err := resolveIGVideoRole(kind, role)
	if err != nil {
		return err
	}

	container, err := checkIGVideoContainer(p.Container)
	if err != nil {
		return err
	}
	_ = container

	if err := checkIGVideoCodecs(p.VideoCodec, p.AudioCodec); err != nil {
		return err
	}

	minDur, maxDur := igVideoDurationBounds(effRole)
	if p.Duration < minDur || p.Duration > maxDur {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram %s video duration %s outside allowed range %s..%s", effRole, p.Duration, minDur, maxDur),
			errs.WithDetails{
				"reason":     "duration",
				"constraint": "duration",
				"limit":      fmt.Sprintf("%s..%s", minDur, maxDur),
				"actual":     p.Duration.String(),
			},
			errs.WithHint("Trim the video to fit Instagram's duration limits because media is not transcoded."),
		)
	}

	maxSize := igVideoMaxBytes(effRole)
	if p.Size < 0 || p.Size > maxSize {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram %s video size %d bytes exceeds limit %d bytes", effRole, p.Size, maxSize),
			errs.WithDetails{
				"reason":     "size",
				"constraint": "bytes",
				"limit":      maxSize,
				"actual":     p.Size,
			},
			errs.WithHint("Compress the video to fit Instagram's file size limits because media is not transcoded."),
		)
	}
	return nil
}

// CheckIGVideoRemote validates container and byte size for remote video URLs whose
// HTTP HEAD probe does not carry codec or duration metadata.
func CheckIGVideoRemote(kind domain.IGKind, role IGRole, container string, size int64) error {
	effRole, err := resolveIGVideoRole(kind, role)
	if err != nil {
		return err
	}
	if _, err := checkIGVideoContainer(container); err != nil {
		return err
	}
	maxSize := igVideoMaxBytes(effRole)
	if size < 0 || size > maxSize {
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram %s video size %d bytes exceeds limit %d bytes", effRole, size, maxSize),
			errs.WithDetails{
				"reason":     "size",
				"constraint": "bytes",
				"limit":      maxSize,
				"actual":     size,
			},
			errs.WithHint("Compress the video to fit Instagram's file size limits because media is not transcoded."),
		)
	}
	return nil
}

func resolveIGVideoRole(kind domain.IGKind, role IGRole) (IGRole, error) {
	if role == "" {
		switch kind {
		case domain.IGKindStory:
			return IGRoleStory, nil
		case domain.IGKindCarousel:
			return IGRoleCarouselItem, nil
		case domain.IGKindImage, domain.IGKindVideo, domain.IGKindReel:
			return IGRoleSingle, nil
		default:
			return IGRoleSingle, nil
		}
	}
	switch role {
	case IGRoleSingle, IGRoleCarouselItem, IGRoleStory:
		return role, nil
	default:
		return "", errs.InvalidArgument("role", fmt.Sprintf("unknown IG video role %q", role))
	}
}

func checkIGVideoContainer(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	switch c {
	case FormatMP4, "video/mp4":
		return FormatMP4, nil
	case FormatMOV, "video/quicktime":
		return FormatMOV, nil
	default:
		actual := c
		if actual == "" {
			actual = "missing"
		}
		return "", errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram video container must be MP4 or MOV (got %s)", actual),
			errs.WithDetails{
				"reason":     "container",
				"constraint": "format",
				"limit":      "mp4|mov",
				"actual":     actual,
			},
			errs.WithHint("Re-mux the video into an MP4 or MOV container because media is not transcoded."),
		)
	}
}

func checkIGVideoCodecs(videoCodec, audioCodec string) error {
	vc := strings.ToLower(strings.TrimSpace(videoCodec))
	switch vc {
	case CodecH264, "h.264", "avc1", "avc", CodecHEVC, "h265", "h.265", "hvc1", "hev1":
	default:
		actual := vc
		if actual == "" {
			actual = "missing"
		}
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram video codec must be H.264 or HEVC (got %s)", actual),
			errs.WithDetails{
				"reason":     "codec",
				"constraint": "codec",
				"limit":      "h264|hevc",
				"actual":     actual,
			},
			errs.WithHint("Re-encode the video stream using H.264 or HEVC because media is not transcoded."),
		)
	}

	ac := strings.ToLower(strings.TrimSpace(audioCodec))
	switch ac {
	case CodecAAC, "mp4a":
		return nil
	default:
		actual := ac
		if actual == "" {
			actual = "missing"
		}
		return errs.New(
			errs.CodeMediaInvalid,
			fmt.Sprintf("Instagram audio codec must be AAC (got %s)", actual),
			errs.WithDetails{
				"reason":     "codec",
				"constraint": "codec",
				"limit":      "aac",
				"actual":     actual,
			},
			errs.WithHint("Re-encode the audio stream using AAC because media is not transcoded."),
		)
	}
}

func igVideoDurationBounds(role IGRole) (time.Duration, time.Duration) {
	switch role {
	case IGRoleStory:
		return 1 * time.Second, 60 * time.Second
	case IGRoleCarouselItem:
		return 3 * time.Second, 60 * time.Second
	case IGRoleSingle:
		return 3 * time.Second, 15 * time.Minute
	default:
		return 3 * time.Second, 15 * time.Minute
	}
}

func igVideoMaxBytes(role IGRole) int64 {
	switch role {
	case IGRoleStory, IGRoleCarouselItem:
		return MaxIGStoryCarouselVideoBytes
	case IGRoleSingle:
		return MaxIGReelVideoBytes
	default:
		return MaxIGReelVideoBytes
	}
}

type stagerLookup struct {
	ctx       context.Context
	principal string
	stager    *Stager
}

// LookupFor returns a request-scoped Lookup backed by s for principalID.
func (s *Stager) LookupFor(ctx context.Context, principalID string) Lookup {
	return stagerLookup{
		ctx:       ctx,
		principal: principalID,
		stager:    s,
	}
}

func (l stagerLookup) LookupStaged(id string) (LookupInfo, error) {
	if l.stager == nil {
		return LookupInfo{}, errs.New(errs.CodeNotFound, "staged media not found", errs.WithDetails{"staged_media_id": id})
	}
	sm, err := l.stager.Get(l.ctx, l.principal, id)
	if err != nil {
		return LookupInfo{}, err
	}
	if sm.State == StateReleased {
		return LookupInfo{}, errs.New(errs.CodeConflict, "staged media has already been released")
	}
	format := sm.Format
	if format == "" {
		format = formatFromContentType(sm.ContentType)
	}
	return LookupInfo{
		ID:          sm.ID,
		URL:         sm.URL,
		ContentType: sm.ContentType,
		Head:        append([]byte(nil), sm.Head...),
		SHA256:      sm.SHA256,
		Bytes:       sm.Bytes,
		Width:       sm.Width,
		Height:      sm.Height,
		Format:      format,
		VideoCodec:  sm.VideoCodec,
		AudioCodec:  sm.AudioCodec,
		Duration:    sm.Duration,
	}, nil
}

func (l stagerLookup) LookupURL(rawURL string) (LookupInfo, error) {
	if l.stager == nil {
		return LookupInfo{URL: rawURL}, nil
	}
	res, err := l.stager.ProbeRemoteURL(l.ctx, rawURL)
	if err != nil {
		return LookupInfo{}, err
	}
	return LookupInfo{
		URL:         rawURL,
		ContentType: res.ContentType,
		Bytes:       res.Bytes,
		Format:      formatFromContentType(res.ContentType),
	}, nil
}

// ProbeRemoteURL probes an external or hosted URL without uploading to MediaHost.
func (s *Stager) ProbeRemoteURL(ctx context.Context, rawURL string) (ProbeResult, error) {
	rawURL = strings.TrimSpace(rawURL)
	if s.prober != nil {
		res, err := s.prober.Probe(ctx, rawURL, "")
		if err == nil {
			return res, nil
		}
		// When running with an in-memory MediaHost double whose Prober only serves
		// mem.media.test URLs, fall back to probing external URLs through netClient
		// (e.g. allowlisted test HTTPS servers) without uploading to MediaHost.
		if s.host != nil && s.host.Name() == "mem" && s.netClient != nil && res.Status == 404 {
			remoteProber := NewProber(s.netClient.Transport, s.clk)
			return remoteProber.Probe(ctx, rawURL, "")
		}
		return res, err
	}
	if s.netClient != nil {
		remoteProber := NewProber(s.netClient.Transport, s.clk)
		return remoteProber.Probe(ctx, rawURL, "")
	}
	return ProbeResult{}, errs.New(errs.CodeInternal, "media prober is not configured")
}
