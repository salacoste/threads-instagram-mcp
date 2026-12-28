package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

const (
	// MaxIGCaptionLen is the maximum Instagram caption length under TextLen (STORY-16-06).
	MaxIGCaptionLen = 2200
	// MaxIGHashtags is the maximum number of hashtags allowed in an Instagram caption.
	MaxIGHashtags = 30
	// MaxIGMentions is the maximum number of @mentions allowed in an Instagram caption.
	MaxIGMentions = 20
	// MinIGCarouselItems is the minimum number of items in an Instagram carousel.
	MinIGCarouselItems = 2
	// MaxIGCarouselItems is the maximum number of items in an Instagram carousel.
	MaxIGCarouselItems = 20
)

var (
	igHashtagPattern = regexp.MustCompile(`#[\p{L}\p{N}_]+`)
	igMentionPattern = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_.])@[\p{L}\p{N}_](?:[\p{L}\p{N}_.]*[\p{L}\p{N}_])?`)
)

type igPublishWireMedia struct {
	MediaID       string `json:"media_id,omitempty"`
	StagedMediaID string `json:"staged_media_id,omitempty"`
	StagedID      string `json:"staged_id,omitempty"`
	URL           string `json:"url,omitempty"`
	Kind          string `json:"kind,omitempty"`
	AltText       string `json:"alt_text,omitempty"`
}

type igPublishWireArgs struct {
	Account      string               `json:"account,omitempty"`
	Kind         string               `json:"kind"`
	Caption      string               `json:"caption,omitempty"`
	AltText      string               `json:"alt_text,omitempty"`
	Media        []igPublishWireMedia `json:"media"`
	ShareToFeed  *bool                `json:"share_to_feed,omitempty"`
	CoverMediaID string               `json:"cover_media_id,omitempty"`
}

// ParseIGPublish parses and validates ig_publish arguments into a domain.IGPostIntent
// (STORY-16-06). Validation runs strictly before staging uploads or Meta calls.
func ParseIGPublish(raw json.RawMessage, staged media.Lookup) (domain.IGPostIntent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return domain.IGPostIntent{}, errs.InvalidArgument("arguments", "ig_publish arguments object is required")
	}

	var args igPublishWireArgs
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return domain.IGPostIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_publish arguments: %v", err))
	}

	igKind, err := parseIGKind(args.Kind)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	switch igKind {
	case domain.IGKindStory:
		if args.Caption != "" {
			return domain.IGPostIntent{}, errs.InvalidArgument("caption", "Instagram stories do not support captions")
		}
	case domain.IGKindImage, domain.IGKindCarousel, domain.IGKindVideo, domain.IGKindReel:
		if err := validateIGCaption(args.Caption); err != nil {
			return domain.IGPostIntent{}, err
		}
	}

	if err := validateIGMediaCount(igKind, len(args.Media)); err != nil {
		return domain.IGPostIntent{}, err
	}

	coverRef, err := parseIGCoverMedia(igKind, args.CoverMediaID, staged)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	items := make([]domain.MediaRef, 0, len(args.Media))
	for i, item := range args.Media {
		ref, err := parseIGMediaItem(i, igKind, item, staged)
		if err != nil {
			return domain.IGPostIntent{}, err
		}
		items = append(items, ref)
	}

	return domain.IGPostIntent{
		IGKind:      igKind,
		Caption:     args.Caption,
		AltText:     args.AltText,
		Items:       items,
		ShareToFeed: resolveIGShareToFeed(igKind, args.ShareToFeed),
		Cover:       coverRef,
		Account:     strings.TrimSpace(args.Account),
	}, nil
}

func validateIGMediaCount(igKind domain.IGKind, n int) error {
	switch igKind {
	case domain.IGKindImage, domain.IGKindVideo, domain.IGKindReel, domain.IGKindStory:
		if n != 1 {
			return errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("%s publish requires exactly 1 media item, got %d", igKind, n),
				errs.WithDetails{
					"field":  "media",
					"min":    1,
					"max":    1,
					"actual": n,
				},
			)
		}
	case domain.IGKindCarousel:
		if n < MinIGCarouselItems {
			return errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("carousel requires at least %d media items, got %d", MinIGCarouselItems, n),
				errs.WithDetails{
					"field":  "media",
					"min":    MinIGCarouselItems,
					"max":    MaxIGCarouselItems,
					"actual": n,
				},
			)
		}
		if n > MaxIGCarouselItems {
			return errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("carousel allows at most %d media items, got %d", MaxIGCarouselItems, n),
				errs.WithDetails{
					"field":  "media",
					"min":    MinIGCarouselItems,
					"max":    MaxIGCarouselItems,
					"actual": n,
				},
			)
		}
	}
	return nil
}

func resolveIGShareToFeed(igKind domain.IGKind, raw *bool) *bool {
	switch igKind {
	case domain.IGKindVideo:
		v := true
		return &v
	case domain.IGKindReel:
		v := true
		if raw != nil {
			v = *raw
		}
		return &v
	case domain.IGKindImage, domain.IGKindCarousel, domain.IGKindStory:
		return raw
	default:
		return raw
	}
}

func parseIGCoverMedia(igKind domain.IGKind, rawID string, staged media.Lookup) (*domain.MediaRef, error) {
	coverID := strings.TrimSpace(rawID)
	if coverID == "" {
		return nil, nil
	}
	if igKind != domain.IGKindReel && igKind != domain.IGKindVideo {
		return nil, errs.InvalidArgument("cover_media_id", fmt.Sprintf("cover_media_id is not supported for %s publishing", igKind))
	}
	if staged == nil {
		return nil, errs.New(
			errs.CodeNotFound,
			fmt.Sprintf("staged cover media %q not found", coverID),
			errs.WithDetails{"staged_media_id": coverID},
		)
	}
	info, err := staged.LookupStaged(coverID)
	if err != nil {
		return nil, err
	}
	if err := media.CheckIGImage(info.Head, info.ContentType); err != nil {
		return nil, err
	}
	return &domain.MediaRef{
		StagedID: coverID,
		URL:      info.URL,
		Kind:     domain.MediaKindImage,
		SHA256:   info.SHA256,
	}, nil
}

func parseIGKind(raw string) (domain.IGKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "image":
		return domain.IGKindImage, nil
	case "carousel":
		return domain.IGKindCarousel, nil
	case "video":
		return domain.IGKindVideo, nil
	case "reel", "reels":
		return domain.IGKindReel, nil
	case "story", "stories":
		return domain.IGKindStory, nil
	default:
		return "", errs.InvalidArgument("kind", fmt.Sprintf("invalid ig_publish kind %q (expected image, carousel, video, reel, or story)", raw))
	}
}

func validateIGCaption(caption string) error {
	if caption == "" {
		return nil
	}
	if n := TextLen(caption); n > MaxIGCaptionLen {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("caption exceeds %d characters", MaxIGCaptionLen),
			errs.WithDetails{
				"field":  "caption",
				"limit":  MaxIGCaptionLen,
				"actual": n,
			},
		)
	}

	stripped := urlPattern.ReplaceAllString(caption, " ")
	if tags := len(igHashtagPattern.FindAllString(stripped, -1)); tags > MaxIGHashtags {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("caption exceeds maximum of %d hashtags", MaxIGHashtags),
			errs.WithDetails{
				"field":  "caption",
				"reason": "hashtags",
				"limit":  MaxIGHashtags,
				"actual": tags,
			},
		)
	}
	if mentions := len(igMentionPattern.FindAllString(stripped, -1)); mentions > MaxIGMentions {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("caption exceeds maximum of %d mentions", MaxIGMentions),
			errs.WithDetails{
				"field":  "caption",
				"reason": "mentions",
				"limit":  MaxIGMentions,
				"actual": mentions,
			},
		)
	}
	return nil
}

func parseIGMediaItem(idx int, igKind domain.IGKind, item igPublishWireMedia, staged media.Lookup) (domain.MediaRef, error) {
	itemKind := strings.ToLower(strings.TrimSpace(item.Kind))
	switch itemKind {
	case "", "image", "video":
	default:
		return domain.MediaRef{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d] kind %q is not supported (expected image or video)", idx, item.Kind),
		)
	}

	if igKind == domain.IGKindImage && itemKind == "video" {
		return domain.MediaRef{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d] kind %q is not supported for image publishing", idx, item.Kind),
		)
	}
	if (igKind == domain.IGKindVideo || igKind == domain.IGKindReel) && itemKind == "image" {
		return domain.MediaRef{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d] kind %q is not supported for %s publishing", idx, item.Kind, igKind),
		)
	}

	stagedID, rawURL, info, err := resolveIGMediaItemInfo(idx, item, staged)
	if err != nil {
		return domain.MediaRef{}, err
	}

	isVideo := false
	switch igKind {
	case domain.IGKindImage:
		isVideo = false
	case domain.IGKindVideo, domain.IGKindReel:
		isVideo = true
	case domain.IGKindStory, domain.IGKindCarousel:
		switch itemKind {
		case "video":
			isVideo = true
		case "image":
			isVideo = false
		default:
			isVideo = looksLikeVideoInfo(info)
		}
	}

	mediaKind := domain.MediaKindImage
	if isVideo {
		role := igVideoRoleForKind(igKind)
		if err := validateIGVideoLookupInfo(igKind, role, stagedID != "", info); err != nil {
			return domain.MediaRef{}, err
		}
		mediaKind = domain.MediaKindVideo
	} else {
		if err := media.CheckIGImage(info.Head, info.ContentType); err != nil {
			return domain.MediaRef{}, err
		}
	}

	refURL := rawURL
	if stagedID != "" {
		refURL = info.URL
	}
	return domain.MediaRef{
		StagedID: stagedID,
		URL:      refURL,
		Kind:     mediaKind,
		AltText:  item.AltText,
		SHA256:   info.SHA256,
	}, nil
}

func resolveIGMediaItemInfo(idx int, item igPublishWireMedia, staged media.Lookup) (stagedID, rawURL string, info media.LookupInfo, err error) {
	stagedID = strings.TrimSpace(item.StagedMediaID)
	if stagedID == "" {
		stagedID = strings.TrimSpace(item.MediaID)
	}
	if stagedID == "" {
		stagedID = strings.TrimSpace(item.StagedID)
	}
	rawURL = strings.TrimSpace(item.URL)

	if (stagedID == "") == (rawURL == "") {
		return "", "", media.LookupInfo{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d] must specify exactly one of staged_media_id/media_id or url", idx),
		)
	}

	if stagedID != "" {
		if staged == nil {
			return "", "", media.LookupInfo{}, errs.New(
				errs.CodeNotFound,
				fmt.Sprintf("staged media %q not found", stagedID),
				errs.WithDetails{"staged_media_id": stagedID},
			)
		}
		info, err = staged.LookupStaged(stagedID)
		if err != nil {
			return "", "", media.LookupInfo{}, err
		}
		return stagedID, "", info, nil
	}

	u, uErr := url.Parse(rawURL)
	if uErr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "", media.LookupInfo{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d].url must be a valid http or https URL", idx),
		)
	}

	if staged != nil {
		info, err = staged.LookupURL(rawURL)
		if err != nil {
			return "", "", media.LookupInfo{}, err
		}
	}
	return "", rawURL, info, nil
}

func igVideoRoleForKind(igKind domain.IGKind) media.IGRole {
	switch igKind {
	case domain.IGKindStory:
		return media.IGRoleStory
	case domain.IGKindCarousel:
		return media.IGRoleCarouselItem
	case domain.IGKindImage, domain.IGKindVideo, domain.IGKindReel:
		return media.IGRoleSingle
	default:
		return media.IGRoleSingle
	}
}

func validateIGVideoLookupInfo(igKind domain.IGKind, role media.IGRole, isStaged bool, info media.LookupInfo) error {
	container := strings.TrimSpace(info.Format)
	if container == "" {
		container = info.ContentType
	}
	if isStaged || info.VideoCodec != "" || info.AudioCodec != "" || info.Duration > 0 {
		return media.CheckIGVideo(igKind, role, media.VideoProbe{
			Container:  container,
			VideoCodec: info.VideoCodec,
			AudioCodec: info.AudioCodec,
			Duration:   info.Duration,
			Size:       info.Bytes,
		})
	}
	return media.CheckIGVideoRemote(igKind, role, container, info.Bytes)
}

func looksLikeVideoInfo(info media.LookupInfo) bool {
	ct := strings.ToLower(strings.TrimSpace(info.ContentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if strings.HasPrefix(ct, "video/") {
		return true
	}
	if info.VideoCodec != "" || info.AudioCodec != "" || info.Duration > 0 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(info.Format)) {
	case "", media.FormatJPEG, media.FormatPNG, media.FormatGIF, media.FormatWebP, media.FormatHEIC:
		return false
	default:
		return true
	}
}
