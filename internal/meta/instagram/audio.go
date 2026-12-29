package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// AudioTypeMusic selects licensed music tracks in Reels audio search (STORY-30-03).
	AudioTypeMusic = "music"
	// AudioTypeOriginalSound selects original sound tracks in Reels audio search (STORY-30-03).
	AudioTypeOriginalSound = "original_sound"
	// DefaultAudioSearchLimit is the default page size for ig_search_audio.
	DefaultAudioSearchLimit = 10
	// MaxAudioSearchLimit is the maximum page size for ig_search_audio.
	MaxAudioSearchLimit = 25
)

// AudioTrack represents a single Reels audio track returned by GET /{v}/ig_audio (STORY-30-03).
type AudioTrack struct {
	ID         string `json:"id"`
	Title      string `json:"title,omitempty"`
	ArtistName string `json:"artist_name,omitempty"`
	AudioType  string `json:"audio_type,omitempty"`
	DurationMs int    `json:"duration_ms,omitempty"`
	IsTrending bool   `json:"is_trending,omitempty"`
	Explicit   bool   `json:"explicit,omitempty"`
	PreviewURL string `json:"preview_url,omitempty"`
}

// AudioSearchResult is the decoded response of GET /{v}/ig_audio (STORY-30-03).
type AudioSearchResult struct {
	Tracks     []AudioTrack `json:"tracks"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// AudioConfig configures a Reels audio track overlay serialized as the audio_configuration
// JSON parameter on POST /{v}/{ig-user-id}/media (STORY-30-03).
type AudioConfig struct {
	AudioID     string `json:"audio_id"`
	AudioVolume *int   `json:"audio_volume,omitempty"`
	VideoVolume *int   `json:"video_volume,omitempty"`
}

// AudioSearchClient searches the Instagram Reels audio library (STORY-30-03).
type AudioSearchClient interface {
	SearchAudio(ctx context.Context, token, audioType, searchQuery string, limit int) (AudioSearchResult, error)
}

// AudioContainerPublisher creates Instagram Reel containers with an audio_configuration
// JSON parameter (STORY-30-03).
type AudioContainerPublisher interface {
	CreateContainerWithAudio(ctx context.Context, s ContainerSpec, audio *AudioConfig) (string, error)
	CreateResumableContainerWithAudio(ctx context.Context, s ContainerSpec, audio *AudioConfig) (string, error)
}

var (
	_ AudioSearchClient       = (*HTTPClient)(nil)
	_ AudioContainerPublisher = (*HTTPClient)(nil)
)

type rawAudioSearchResp struct {
	Data   []AudioTrack `json:"data"`
	Paging *rawPaging   `json:"paging,omitempty"`
}

// SearchAudio queries GET /{v}/ig_audio?audio_type={music|original_sound}&limit={limit}
// (and &search_query=... when non-empty) to search or browse trending Reels audio tracks.
func (c *HTTPClient) SearchAudio(ctx context.Context, token, audioType, searchQuery string, limit int) (AudioSearchResult, error) {
	at := strings.ToLower(strings.TrimSpace(audioType))
	if at == "" {
		at = AudioTypeMusic
	}
	switch at {
	case AudioTypeMusic, AudioTypeOriginalSound:
	default:
		return AudioSearchResult{}, errs.InvalidArgument(
			"audio_type",
			fmt.Sprintf("invalid audio_type %q (expected music or original_sound)", audioType),
		)
	}

	if limit == 0 {
		limit = DefaultAudioSearchLimit
	}
	if limit < 1 || limit > MaxAudioSearchLimit {
		return AudioSearchResult{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("limit must be between 1 and %d, got %d", MaxAudioSearchLimit, limit),
			errs.WithDetails{"field": "limit", "min": 1, "max": MaxAudioSearchLimit, "actual": limit},
		)
	}

	tok := strings.TrimSpace(token)
	if tok == "" {
		tok = c.token
	}

	q := url.Values{}
	q.Set("audio_type", at)
	q.Set("limit", strconv.Itoa(limit))
	if sq := strings.TrimSpace(searchQuery); sq != "" {
		q.Set("search_query", sq)
	}

	var raw json.RawMessage
	if err := c.graph.Get(ctx, "ig_audio", tok, q, &raw); err != nil {
		return AudioSearchResult{}, mapIGPersonalError(err)
	}

	var resp rawAudioSearchResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return AudioSearchResult{}, fmt.Errorf("instagram: decode audio search: %w", err)
	}

	tracks := resp.Data
	if tracks == nil {
		tracks = []AudioTrack{}
	}
	nextCursor := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		nextCursor = strings.TrimSpace(resp.Paging.Cursors.After)
	}
	return AudioSearchResult{
		Tracks:     tracks,
		NextCursor: nextCursor,
	}, nil
}

// CreateContainerWithAudio sends POST /{v}/{ig-user-id}/media with optional audio_configuration.
func (c *HTTPClient) CreateContainerWithAudio(ctx context.Context, s ContainerSpec, audio *AudioConfig) (string, error) {
	if audio == nil {
		return c.CreateContainer(ctx, s)
	}
	form, err := buildContainerFormWithAudio(s, false, audio)
	if err != nil {
		return "", err
	}
	return c.postContainerForm(ctx, form)
}

// CreateResumableContainerWithAudio sends POST /{v}/{ig-user-id}/media with upload_type=resumable
// and optional audio_configuration.
func (c *HTTPClient) CreateResumableContainerWithAudio(ctx context.Context, s ContainerSpec, audio *AudioConfig) (string, error) {
	if audio == nil {
		return c.CreateResumableContainer(ctx, s)
	}
	form, err := buildContainerFormWithAudio(s, true, audio)
	if err != nil {
		return "", err
	}
	return c.postContainerForm(ctx, form)
}

func (c *HTTPClient) postContainerForm(ctx context.Context, form url.Values) (string, error) {
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.graph.Post(ctx, c.userSegment()+"/media", c.token, nil, form, &resp); err != nil {
		return "", mapIGPersonalError(err)
	}
	id := strings.TrimSpace(resp.ID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram container create response missing id")
	}
	return id, nil
}

func buildContainerFormWithAudio(s ContainerSpec, resumable bool, audio *AudioConfig) (url.Values, error) {
	form := url.Values{}
	if mt := strings.TrimSpace(s.MediaType); mt != "" {
		form.Set("media_type", mt)
	}
	if resumable {
		form.Set("upload_type", "resumable")
	} else {
		if u := strings.TrimSpace(s.ImageURL); u != "" {
			form.Set("image_url", u)
		}
		if u := strings.TrimSpace(s.VideoURL); u != "" {
			form.Set("video_url", u)
		}
	}
	if s.Caption != "" {
		form.Set("caption", s.Caption)
	}
	if s.AltText != "" {
		form.Set("alt_text", s.AltText)
	}
	if u := strings.TrimSpace(s.CoverURL); u != "" {
		form.Set("cover_url", u)
	}
	if s.IsCarouselItem {
		form.Set("is_carousel_item", "true")
	}
	if len(s.Children) > 0 {
		form.Set("children", strings.Join(s.Children, ","))
	}
	if s.ShareToFeed != nil {
		form.Set("share_to_feed", strconv.FormatBool(*s.ShareToFeed))
	}
	if s.TrialParams != nil {
		b, err := json.Marshal(s.TrialParams)
		if err != nil {
			return nil, fmt.Errorf("instagram: marshal trial_params: %w", err)
		}
		form.Set("trial_params", string(b))
	}
	if len(s.Collaborators) > 0 {
		b, err := json.Marshal(s.Collaborators)
		if err != nil {
			return nil, fmt.Errorf("instagram: marshal collaborators: %w", err)
		}
		form.Set("collaborators", string(b))
	}
	if len(s.UserTags) > 0 {
		b, err := json.Marshal(s.UserTags)
		if err != nil {
			return nil, fmt.Errorf("instagram: marshal user_tags: %w", err)
		}
		form.Set("user_tags", string(b))
	}
	if loc := strings.TrimSpace(s.LocationID); loc != "" {
		form.Set("location_id", loc)
	}
	if s.ThumbOffset != nil {
		form.Set("thumb_offset", strconv.Itoa(*s.ThumbOffset))
	}
	if s.IsAIGenerated {
		form.Set("is_ai_generated", "true")
	}
	if s.IsPaidPartnership {
		form.Set("is_paid_partnership", "true")
	}
	if len(s.BrandedContentSponsorIDs) > 0 {
		b, err := json.Marshal(s.BrandedContentSponsorIDs)
		if err != nil {
			return nil, fmt.Errorf("instagram: marshal branded_content_sponsor_ids: %w", err)
		}
		form.Set("branded_content_sponsor_ids", string(b))
	}
	if audio != nil {
		b, err := json.Marshal(audio)
		if err != nil {
			return nil, fmt.Errorf("instagram: marshal audio_configuration: %w", err)
		}
		form.Set("audio_configuration", string(b))
	}
	return form, nil
}
