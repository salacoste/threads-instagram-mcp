package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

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
	// MaxIGAltTextLen is the maximum Instagram alt text length (STORY-21-01 / FR-201).
	MaxIGAltTextLen = 1000
	// MaxIGCollaborators is the maximum number of collaborator handles on ig_publish (STORY-21-01 / FR-201).
	MaxIGCollaborators = 3
	// MaxIGUserTags is the maximum number of user tags per Instagram image item (STORY-21-01 / FR-201).
	MaxIGUserTags = 20
	// MaxIGBrandedSponsors is the maximum number of branded content sponsor IDs (STORY-21-01 / FR-202).
	MaxIGBrandedSponsors = 2
	// MinIGScheduleLead is the minimum lead time for scheduled Instagram publishes (STORY-21-02 / FR-203).
	MinIGScheduleLead = 2 * time.Minute
	// MaxIGScheduleHorizon is the maximum future horizon for scheduled Instagram publishes (STORY-21-02 / FR-203).
	MaxIGScheduleHorizon = 90 * 24 * time.Hour
	// MaxIGFirstCommentLen is the maximum rune length for an atomic first comment on ig_publish (STORY-30-03).
	MaxIGFirstCommentLen = 2200
	// DefaultIGAudioSearchLimit is the default limit for ig_search_audio (STORY-30-03).
	DefaultIGAudioSearchLimit = 10
	// MaxIGAudioSearchLimit is the maximum limit for ig_search_audio (STORY-30-03).
	MaxIGAudioSearchLimit = 25
)

var (
	igHashtagPattern = regexp.MustCompile(`#[\p{L}\p{N}_]+`)
	igMentionPattern = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_.])@[\p{L}\p{N}_](?:[\p{L}\p{N}_.]*[\p{L}\p{N}_])?`)
	igHandlePattern  = regexp.MustCompile(`^[A-Za-z0-9._]+$`)
	igIDPattern      = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
)

type igTrialParamsWire struct {
	GraduationStrategy string `json:"graduation_strategy"`
}

type igAudioConfigWire struct {
	AudioID     string `json:"audio_id"`
	AudioVolume *int   `json:"audio_volume,omitempty"`
	VideoVolume *int   `json:"video_volume,omitempty"`
}

type igUserTagWire struct {
	Username string   `json:"username"`
	X        *float64 `json:"x"`
	Y        *float64 `json:"y"`
}

type igPublishWireMedia struct {
	MediaID       string          `json:"media_id,omitempty"`
	StagedMediaID string          `json:"staged_media_id,omitempty"`
	StagedID      string          `json:"staged_id,omitempty"`
	URL           string          `json:"url,omitempty"`
	Path          string          `json:"path,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	AltText       string          `json:"alt_text,omitempty"`
	UserTags      []igUserTagWire `json:"user_tags,omitempty"`
}

type igPublishWireArgs struct {
	Account                  string               `json:"account,omitempty"`
	Kind                     string               `json:"kind"`
	Caption                  string               `json:"caption,omitempty"`
	AltText                  string               `json:"alt_text,omitempty"`
	Media                    []igPublishWireMedia `json:"media"`
	ShareToFeed              *bool                `json:"share_to_feed,omitempty"`
	CoverMediaID             string               `json:"cover_media_id,omitempty"`
	TrialParams              *igTrialParamsWire   `json:"trial_params,omitempty"`
	Collaborators            []string             `json:"collaborators,omitempty"`
	UserTags                 []igUserTagWire      `json:"user_tags,omitempty"`
	LocationID               string               `json:"location_id,omitempty"`
	ThumbOffset              *int                 `json:"thumb_offset,omitempty"`
	IsAIGenerated            bool                 `json:"is_ai_generated,omitempty"`
	IsPaidPartnership        bool                 `json:"is_paid_partnership,omitempty"`
	BrandedContentSponsorIDs []string             `json:"branded_content_sponsor_ids,omitempty"`
	AudioConfiguration       *igAudioConfigWire   `json:"audio_configuration,omitempty"`
	FirstComment             string               `json:"first_comment,omitempty"`
	ScheduleAt               string               `json:"schedule_at,omitempty"`
	DryRun                   bool                 `json:"dry_run,omitempty"`
}

// ParseIGPublish parses and validates ig_publish arguments into a domain.IGPostIntent
// (STORY-16-06, STORY-21-01, STORY-21-02, STORY-21-04). Validation runs strictly before
// staging uploads or Meta calls. For schedule_at time-window enforcement against a
// deterministic clock, call ParseIGPublishAt or ValidateIGScheduleAt.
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

	if err := validateIGTopAltText(igKind, args.AltText); err != nil {
		return domain.IGPostIntent{}, err
	}

	if err := validateIGMediaCount(igKind, len(args.Media)); err != nil {
		return domain.IGPostIntent{}, err
	}

	coverRef, err := parseIGCoverMedia(igKind, args.CoverMediaID, staged)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	thumbOffset, err := parseIGThumbOffset(igKind, args.ThumbOffset, coverRef != nil)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	trialParams, err := parseIGTrialParams(igKind, args.TrialParams)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	collaborators, err := parseIGCollaborators(igKind, args.Collaborators)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	topUserTags, err := parseIGTopUserTags(igKind, args.UserTags)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	locationID, err := parseIGLocationID(args.LocationID)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	sponsorIDs, err := parseIGBrandedSponsors(args.IsPaidPartnership, args.BrandedContentSponsorIDs)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	audioConfig, err := parseIGAudioConfig(igKind, args.AudioConfiguration)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	firstComment, err := parseIGFirstComment(igKind, args.FirstComment)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	scheduleAt, err := parseIGScheduleAtFormat(args.ScheduleAt)
	if err != nil {
		return domain.IGPostIntent{}, err
	}

	items := make([]domain.MediaRef, 0, len(args.Media))
	var itemAltTexts map[int]string
	var itemUserTags map[int][]domain.IGUserTag

	for i, item := range args.Media {
		ref, err := parseIGMediaItem(i, igKind, item, staged)
		if err != nil {
			return domain.IGPostIntent{}, err
		}
		if item.AltText != "" {
			if err := validateIGItemAltText(i, igKind, ref.Kind, item.AltText); err != nil {
				return domain.IGPostIntent{}, err
			}
			if igKind == domain.IGKindCarousel {
				if itemAltTexts == nil {
					itemAltTexts = make(map[int]string)
				}
				itemAltTexts[i] = item.AltText
			}
		}
		if len(item.UserTags) > 0 {
			tags, err := parseIGItemUserTags(i, igKind, ref.Kind, item.UserTags, len(topUserTags) > 0)
			if err != nil {
				return domain.IGPostIntent{}, err
			}
			if igKind == domain.IGKindCarousel {
				if itemUserTags == nil {
					itemUserTags = make(map[int][]domain.IGUserTag)
				}
				itemUserTags[i] = tags
			} else {
				topUserTags = tags
			}
		}
		items = append(items, ref)
	}

	return domain.IGPostIntent{
		IGKind:                   igKind,
		Caption:                  args.Caption,
		AltText:                  args.AltText,
		Items:                    items,
		ShareToFeed:              resolveIGShareToFeed(igKind, args.ShareToFeed),
		Cover:                    coverRef,
		Account:                  strings.TrimSpace(args.Account),
		TrialParams:              trialParams,
		Collaborators:            collaborators,
		UserTags:                 topUserTags,
		ItemAltTexts:             itemAltTexts,
		ItemUserTags:             itemUserTags,
		LocationID:               locationID,
		ThumbOffset:              thumbOffset,
		IsAIGenerated:            args.IsAIGenerated,
		IsPaidPartnership:        args.IsPaidPartnership,
		BrandedContentSponsorIDs: sponsorIDs,
		AudioConfiguration:       audioConfig,
		FirstComment:             firstComment,
		ScheduleAt:               scheduleAt,
		DryRun:                   args.DryRun,
	}, nil
}

// ParseIGPublishAt parses ig_publish arguments and validates schedule_at against now
// within [now+2m, now+90d] when provided (STORY-21-02 / FR-203).
func ParseIGPublishAt(raw json.RawMessage, staged media.Lookup, now time.Time) (domain.IGPostIntent, error) {
	intent, err := ParseIGPublish(raw, staged)
	if err != nil {
		return domain.IGPostIntent{}, err
	}
	if intent.ScheduleAt != nil {
		if err := ValidateIGScheduleAt(now, *intent.ScheduleAt); err != nil {
			return domain.IGPostIntent{}, err
		}
	}
	return intent, nil
}

// ValidateIGScheduleAt verifies runAt is within [now+2m, now+90d] (STORY-21-02 / FR-203).
func ValidateIGScheduleAt(now, runAt time.Time) error {
	if runAt.IsZero() {
		return errs.New(
			errs.CodeInvalidArgument,
			"schedule_at must be a valid RFC 3339 timestamp",
			errs.WithDetails{"field": "schedule_at", "reason": "format"},
		)
	}
	nowUTC := now.UTC()
	runUTC := runAt.UTC()
	minAt := nowUTC.Add(MinIGScheduleLead)
	if runUTC.Before(minAt) {
		return errs.New(
			errs.CodeInvalidArgument,
			"schedule_at must be at least 2 minutes in the future",
			errs.WithDetails{
				"field":  "schedule_at",
				"reason": "too_soon",
				"min":    minAt.Format(time.RFC3339),
			},
		)
	}
	maxAt := nowUTC.Add(MaxIGScheduleHorizon)
	if runUTC.After(maxAt) {
		return errs.New(
			errs.CodeInvalidArgument,
			"schedule_at exceeds 90-day scheduling horizon",
			errs.WithDetails{
				"field":  "schedule_at",
				"reason": "beyond_horizon",
				"max":    maxAt.Format(time.RFC3339),
			},
		)
	}
	return nil
}

func parseIGScheduleAtFormat(raw string) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u, nil
		}
	}
	return nil, errs.New(
		errs.CodeInvalidArgument,
		"schedule_at must be a valid RFC 3339 timestamp with timezone offset",
		errs.WithDetails{"field": "schedule_at", "reason": "format"},
	)
}

func validateIGTopAltText(igKind domain.IGKind, altText string) error {
	if altText == "" {
		return nil
	}
	if igKind != domain.IGKindImage {
		return errs.InvalidArgument("alt_text", fmt.Sprintf("top-level alt_text is only supported for image publishing (use media[].alt_text for carousel images); not valid for %s", igKind))
	}
	if n := TextLen(altText); n > MaxIGAltTextLen {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("alt_text exceeds %d characters", MaxIGAltTextLen),
			errs.WithDetails{"field": "alt_text", "limit": MaxIGAltTextLen, "actual": n},
		)
	}
	return nil
}

func validateIGItemAltText(idx int, igKind domain.IGKind, mediaKind domain.MediaKind, altText string) error {
	if igKind == domain.IGKindStory || mediaKind != domain.MediaKindImage {
		return errs.InvalidArgument("media", fmt.Sprintf("media[%d].alt_text is only supported on image items (not stories or videos)", idx))
	}
	if n := TextLen(altText); n > MaxIGAltTextLen {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("media[%d].alt_text exceeds %d characters", idx, MaxIGAltTextLen),
			errs.WithDetails{"field": "media.alt_text", "item_index": idx, "limit": MaxIGAltTextLen, "actual": n},
		)
	}
	return nil
}

func parseIGTrialParams(igKind domain.IGKind, raw *igTrialParamsWire) (*domain.IGTrialParams, error) {
	if raw == nil {
		return nil, nil
	}
	if igKind != domain.IGKindReel {
		return nil, errs.InvalidArgument("trial_params", fmt.Sprintf("trial_params is only supported for reel publishing, not %s", igKind))
	}
	strat := strings.TrimSpace(raw.GraduationStrategy)
	switch strat {
	case "MANUAL", "SS_PERFORMANCE":
		return &domain.IGTrialParams{GraduationStrategy: strat}, nil
	default:
		return nil, errs.InvalidArgument("trial_params.graduation_strategy", fmt.Sprintf("invalid graduation_strategy %q (expected MANUAL or SS_PERFORMANCE)", raw.GraduationStrategy))
	}
}

func parseIGCollaborators(igKind domain.IGKind, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if igKind == domain.IGKindStory {
		return nil, errs.InvalidArgument("collaborators", "collaborators are not supported for story publishing")
	}
	if len(raw) > MaxIGCollaborators {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("collaborators allows at most %d handles, got %d", MaxIGCollaborators, len(raw)),
			errs.WithDetails{"field": "collaborators", "max": MaxIGCollaborators, "actual": len(raw)},
		)
	}
	out := make([]string, 0, len(raw))
	for i, h := range raw {
		cleaned := strings.TrimLeft(strings.TrimSpace(h), "@")
		if cleaned == "" || !igHandlePattern.MatchString(cleaned) {
			return nil, errs.InvalidArgument("collaborators", fmt.Sprintf("collaborators[%d] %q is not a valid Instagram handle", i, h))
		}
		out = append(out, cleaned)
	}
	return out, nil
}

func parseIGUserTagList(field string, raw []igUserTagWire) ([]domain.IGUserTag, error) {
	if len(raw) > MaxIGUserTags {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("%s allows at most %d user tags, got %d", field, MaxIGUserTags, len(raw)),
			errs.WithDetails{"field": field, "max": MaxIGUserTags, "actual": len(raw)},
		)
	}
	out := make([]domain.IGUserTag, 0, len(raw))
	for i, tag := range raw {
		username := strings.TrimLeft(strings.TrimSpace(tag.Username), "@")
		if username == "" || !igHandlePattern.MatchString(username) {
			return nil, errs.InvalidArgument(field, fmt.Sprintf("%s[%d].username %q is not a valid Instagram handle", field, i, tag.Username))
		}
		if tag.X == nil || tag.Y == nil {
			return nil, errs.InvalidArgument(field, fmt.Sprintf("%s[%d] requires both x and y coordinates in [0.0, 1.0]", field, i))
		}
		x, y := *tag.X, *tag.Y
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0.0 || x > 1.0 {
			return nil, errs.InvalidArgument(field, fmt.Sprintf("%s[%d].x must be in [0.0, 1.0]", field, i))
		}
		if math.IsNaN(y) || math.IsInf(y, 0) || y < 0.0 || y > 1.0 {
			return nil, errs.InvalidArgument(field, fmt.Sprintf("%s[%d].y must be in [0.0, 1.0]", field, i))
		}
		out = append(out, domain.IGUserTag{
			Username: username,
			X:        x,
			Y:        y,
		})
	}
	return out, nil
}

func parseIGTopUserTags(igKind domain.IGKind, raw []igUserTagWire) ([]domain.IGUserTag, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if igKind != domain.IGKindImage {
		return nil, errs.InvalidArgument("user_tags", fmt.Sprintf("top-level user_tags is only supported for image publishing (use media[].user_tags for carousel images); not valid for %s", igKind))
	}
	return parseIGUserTagList("user_tags", raw)
}

func parseIGItemUserTags(idx int, igKind domain.IGKind, mediaKind domain.MediaKind, raw []igUserTagWire, hasTopTags bool) ([]domain.IGUserTag, error) {
	if igKind == domain.IGKindStory || mediaKind != domain.MediaKindImage {
		return nil, errs.InvalidArgument("media", fmt.Sprintf("media[%d].user_tags is only supported on image items (not stories or videos)", idx))
	}
	if igKind == domain.IGKindImage && hasTopTags {
		return nil, errs.InvalidArgument("user_tags", "specify user_tags either at top level or on media[0], not both")
	}
	return parseIGUserTagList(fmt.Sprintf("media[%d].user_tags", idx), raw)
}

func parseIGLocationID(raw string) (string, error) {
	loc := strings.TrimSpace(raw)
	if loc == "" {
		return "", nil
	}
	if !igIDPattern.MatchString(loc) {
		return "", errs.InvalidArgument("location_id", fmt.Sprintf("invalid location_id %q", raw))
	}
	return loc, nil
}

func parseIGThumbOffset(igKind domain.IGKind, raw *int, hasCover bool) (*int, error) {
	if raw == nil {
		return nil, nil
	}
	if igKind != domain.IGKindReel && igKind != domain.IGKindVideo {
		return nil, errs.InvalidArgument("thumb_offset", fmt.Sprintf("thumb_offset is only supported for reel/video publishing, not %s", igKind))
	}
	if *raw < 0 {
		return nil, errs.InvalidArgument("thumb_offset", fmt.Sprintf("thumb_offset must be >= 0, got %d", *raw))
	}
	if hasCover {
		return nil, errs.InvalidArgument("thumb_offset", "thumb_offset and cover_media_id are mutually exclusive")
	}
	v := *raw
	return &v, nil
}

func parseIGBrandedSponsors(isPaidPartnership bool, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if !isPaidPartnership {
		return nil, errs.InvalidArgument("branded_content_sponsor_ids", "branded_content_sponsor_ids requires is_paid_partnership=true")
	}
	if len(raw) > MaxIGBrandedSponsors {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("branded_content_sponsor_ids allows 1 to %d sponsor IDs, got %d", MaxIGBrandedSponsors, len(raw)),
			errs.WithDetails{"field": "branded_content_sponsor_ids", "min": 1, "max": MaxIGBrandedSponsors, "actual": len(raw)},
		)
	}
	out := make([]string, 0, len(raw))
	for i, s := range raw {
		id := strings.TrimSpace(s)
		if id == "" || !igIDPattern.MatchString(id) {
			return nil, errs.InvalidArgument("branded_content_sponsor_ids", fmt.Sprintf("branded_content_sponsor_ids[%d] %q is not a valid sponsor ID", i, s))
		}
		out = append(out, id)
	}
	return out, nil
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

	stagedID, rawURL, info, err := resolveIGMediaItemInfo(idx, igKind, itemKind, item, staged)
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

func isIGLocalPathRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return false
	}
	return strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../")
}

func resolveIGMediaItemInfo(idx int, igKind domain.IGKind, itemKind string, item igPublishWireMedia, staged media.Lookup) (stagedID, rawURL string, info media.LookupInfo, err error) {
	stagedID = strings.TrimSpace(item.StagedMediaID)
	if stagedID == "" {
		stagedID = strings.TrimSpace(item.MediaID)
	}
	if stagedID == "" {
		stagedID = strings.TrimSpace(item.StagedID)
	}
	rawURL = strings.TrimSpace(item.URL)
	rawPath := strings.TrimSpace(item.Path)

	sources := 0
	if stagedID != "" {
		sources++
	}
	if rawURL != "" {
		sources++
	}
	if rawPath != "" {
		sources++
	}
	if sources != 1 {
		return "", "", media.LookupInfo{}, errs.InvalidArgument(
			"media",
			fmt.Sprintf("media[%d] must specify exactly one of staged_media_id/media_id, url, or path", idx),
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

	if rawPath != "" {
		if igKind == domain.IGKindImage || itemKind == "image" {
			return "", "", media.LookupInfo{}, errs.InvalidArgument(
				"path",
				fmt.Sprintf("media[%d].path direct local upload is only supported for video/reel/story video items", idx),
			)
		}
		return "", rawPath, media.LookupInfo{ContentType: "video/mp4"}, nil
	}

	if isIGLocalPathRef(rawURL) && igKind != domain.IGKindImage && itemKind != "image" {
		return "", rawURL, media.LookupInfo{ContentType: "video/mp4"}, nil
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

func parseIGAudioConfig(igKind domain.IGKind, raw *igAudioConfigWire) (*domain.IGAudioConfig, error) {
	if raw == nil {
		return nil, nil
	}
	if igKind != domain.IGKindReel {
		return nil, errs.InvalidArgument(
			"audio_configuration",
			fmt.Sprintf("audio_configuration is only supported for reel publishing, not %s", igKind),
		)
	}
	audioID := strings.TrimSpace(raw.AudioID)
	if audioID == "" {
		return nil, errs.InvalidArgument("audio_configuration.audio_id", "audio_configuration.audio_id is required")
	}
	var audioVol *int
	if raw.AudioVolume != nil {
		v := *raw.AudioVolume
		if v < 0 || v > 100 {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("audio_configuration.audio_volume must be between 0 and 100, got %d", v),
				errs.WithDetails{"field": "audio_configuration.audio_volume", "min": 0, "max": 100, "actual": v},
			)
		}
		audioVol = &v
	}
	var videoVol *int
	if raw.VideoVolume != nil {
		v := *raw.VideoVolume
		if v < 0 || v > 100 {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("audio_configuration.video_volume must be between 0 and 100, got %d", v),
				errs.WithDetails{"field": "audio_configuration.video_volume", "min": 0, "max": 100, "actual": v},
			)
		}
		videoVol = &v
	}
	return &domain.IGAudioConfig{
		AudioID:     audioID,
		AudioVolume: audioVol,
		VideoVolume: videoVol,
	}, nil
}

func parseIGFirstComment(igKind domain.IGKind, raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if igKind == domain.IGKindStory {
		return "", errs.InvalidArgument("first_comment", "first_comment is not supported on stories")
	}
	if strings.TrimSpace(raw) == "" {
		return "", errs.InvalidArgument("first_comment", "first_comment must not be blank")
	}
	if n := utf8.RuneCountInString(raw); n > MaxIGFirstCommentLen {
		return "", errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("first_comment exceeds %d characters", MaxIGFirstCommentLen),
			errs.WithDetails{"field": "first_comment", "limit": MaxIGFirstCommentLen, "actual": n},
		)
	}
	return raw, nil
}

// IGSearchAudioArgs holds validated arguments for ig_search_audio (STORY-30-03).
type IGSearchAudioArgs struct {
	Account     string
	AudioType   string
	SearchQuery string
	Limit       int
}

// ParseIGSearchAudio parses and validates ig_search_audio arguments from a decoded map (STORY-30-03).
func ParseIGSearchAudio(raw map[string]any) (IGSearchAudioArgs, error) {
	out := IGSearchAudioArgs{
		AudioType: "music",
		Limit:     DefaultIGAudioSearchLimit,
	}
	for k, v := range raw {
		switch k {
		case "account":
			if v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return IGSearchAudioArgs{}, errs.InvalidArgument("account", "account must be a string")
			}
			out.Account = strings.TrimSpace(s)
		case "audio_type":
			if v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return IGSearchAudioArgs{}, errs.InvalidArgument("audio_type", "audio_type must be a string")
			}
			at := strings.ToLower(strings.TrimSpace(s))
			if at != "" {
				out.AudioType = at
			}
		case "search_query":
			if v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return IGSearchAudioArgs{}, errs.InvalidArgument("search_query", "search_query must be a string")
			}
			out.SearchQuery = strings.TrimSpace(s)
		case "limit":
			if v == nil {
				continue
			}
			lim, err := parseStrictIntArg("limit", v)
			if err != nil {
				return IGSearchAudioArgs{}, err
			}
			out.Limit = lim
		default:
			return IGSearchAudioArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("unknown field %q in ig_search_audio arguments", k))
		}
	}

	switch out.AudioType {
	case "music", "original_sound":
	default:
		return IGSearchAudioArgs{}, errs.InvalidArgument(
			"audio_type",
			fmt.Sprintf("invalid audio_type %q (expected music or original_sound)", out.AudioType),
		)
	}

	if out.Limit < 1 || out.Limit > MaxIGAudioSearchLimit {
		return IGSearchAudioArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d, got %d", MaxIGAudioSearchLimit, out.Limit),
			errs.WithDetails{"field": "limit", "min": 1, "max": MaxIGAudioSearchLimit, "actual": out.Limit},
		)
	}
	return out, nil
}

func parseStrictIntArg(field string, v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, errs.InvalidArgument(field, fmt.Sprintf("%s must be an integer", field))
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, errs.InvalidArgument(field, fmt.Sprintf("%s must be an integer", field))
		}
		return int(i), nil
	default:
		return 0, errs.InvalidArgument(field, fmt.Sprintf("%s must be an integer", field))
	}
}
