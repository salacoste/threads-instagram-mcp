package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// MaxPostTextLen is the maximum allowed post text length under TextLen.
	MaxPostTextLen = 500
	// MaxPostLinks is the maximum allowed number of unique links in a post.
	MaxPostLinks = 5
	// MaxMediaItems is the maximum number of media items in a single post or carousel.
	MaxMediaItems = 20
	// MaxTopicTagLen is the maximum allowed length of a topic_tag under TextLen.
	MaxTopicTagLen = 50
	// MinPollOptions is the minimum number of options in a poll.
	MinPollOptions = 2
	// MaxPollOptions is the maximum number of options in a poll.
	MaxPollOptions = 4
	// MaxTextAttachmentLen is the maximum allowed length of text_attachment.plaintext under TextLen.
	MaxTextAttachmentLen = 10000
	// MaxAllowlistedCountryCodes is the maximum number of ISO 3166-1 alpha-2 country codes for geo-gating.
	MaxAllowlistedCountryCodes = 50
)

const (
	topicTagArraySentinel   = "\x00topic_tag_array"
	topicTagInvalidSentinel = "\x00topic_tag_invalid"
)

// TopicTagField represents a topic_tag input value. It accepts a JSON string and
// records non-string JSON values (such as arrays) so ParsePost can reject them
// with invalid_argument and details.field="topic_tag".
type TopicTagField string

// UnmarshalJSON decodes a topic_tag JSON value, marking arrays or other non-string
// types for validation in ParsePost.
func (t *TopicTagField) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*t = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		*t = TopicTagField(s)
		return nil
	}
	if trimmed[0] == '[' {
		*t = topicTagArraySentinel
		return nil
	}
	*t = topicTagInvalidSentinel
	return nil
}

// MediaDTO represents one media item in a tool request.
type MediaDTO struct {
	StagedID string `json:"staged_id,omitempty"`
	URL      string `json:"url,omitempty"`
	Kind     string `json:"kind,omitempty"`
	AltText  string `json:"alt_text,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// PollDTO represents a Threads poll attachment in a tool request.
type PollDTO struct {
	Options         []string `json:"options,omitempty"`
	DurationSeconds int      `json:"duration_seconds,omitempty"`
}

// GIFDTO represents a GIF attachment in a tool request.
type GIFDTO struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id,omitempty"`
}

// TextSpoilerDTO marks a spoiler range in post text.
type TextSpoilerDTO struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
}

// TextStylingDTO marks a styled range inside a TextAttachmentDTO.
type TextStylingDTO struct {
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Style  string `json:"style,omitempty"`
}

// TextAttachmentDTO represents a long-form text attachment in a tool request.
type TextAttachmentDTO struct {
	Plaintext string           `json:"plaintext,omitempty"`
	LinkURL   string           `json:"link_url,omitempty"`
	Styling   []TextStylingDTO `json:"styling,omitempty"`
}

// PostDTO is the wire DTO accepted by threads_post.
type PostDTO struct {
	Text                 string             `json:"text,omitempty"`
	Media                []MediaDTO         `json:"media,omitempty"`
	Carousel             []MediaDTO         `json:"carousel,omitempty"`
	LinkAttachment       string             `json:"link_attachment,omitempty"`
	QuotePostID          string             `json:"quote_post_id,omitempty"`
	ReplyTo              string             `json:"reply_to,omitempty"`
	AltText              string             `json:"alt_text,omitempty"`
	ReplyControl         string             `json:"reply_control,omitempty"`
	TopicTag             TopicTagField      `json:"topic_tag,omitempty"`
	Poll                 *PollDTO           `json:"poll,omitempty"`
	PollAttachment       json.RawMessage    `json:"poll_attachment,omitempty"`
	GIF                  *GIFDTO            `json:"gif,omitempty"`
	GIFAttachment        json.RawMessage    `json:"gif_attachment,omitempty"`
	Ghost                bool               `json:"ghost,omitempty"`
	SpoilerMedia         bool               `json:"spoiler_media,omitempty"`
	TextSpoilers         []TextSpoilerDTO   `json:"text_spoilers,omitempty"`
	TextAttachment       *TextAttachmentDTO `json:"text_attachment,omitempty"`
	IsMadeWithAI             bool               `json:"is_made_with_ai,omitempty"`
	LocationID               string             `json:"location_id,omitempty"`
	EnableReplyApprovals     bool               `json:"enable_reply_approvals,omitempty"`
	CrossreshareToIG         bool               `json:"crossreshare_to_ig,omitempty"`
	CrossreshareToIGDarkMode bool               `json:"crossreshare_to_ig_dark_mode,omitempty"`
	AllowlistedCountryCodes  []string           `json:"allowlisted_country_codes,omitempty"`
	GeoGating                json.RawMessage    `json:"geo_gating,omitempty"`
	Account                  string             `json:"account,omitempty"`
	DryRun                   bool               `json:"dry_run,omitempty"`
}

var (
	urlPattern            = regexp.MustCompile(`https?://[^\s<>"{}|\\^\[\]` + "`" + `]+`)
	isoCountryCodePattern = regexp.MustCompile(`^[A-Z]{2}$`)
)

// ParsePost validates dto and converts it into a domain.PostIntent.
// Every error returned is an *errs.Error with CodeInvalidArgument and details.field set.
func ParsePost(dto PostDTO) (domain.PostIntent, error) {
	if hasRawJSONValue(dto.GeoGating) {
		return domain.PostIntent{}, errs.New(
			errs.CodeInvalidArgument,
			"geo_gating is not supported in 1.0",
			errs.WithDetails{"field": "geo_gating"},
			errs.WithHint("not supported in 1.0"),
		)
	}

	if dto.CrossreshareToIGDarkMode && !dto.CrossreshareToIG {
		return domain.PostIntent{}, errs.InvalidArgument(
			"crossreshare_to_ig_dark_mode",
			"crossreshare_to_ig_dark_mode requires crossreshare_to_ig=true",
		)
	}

	allowlistedCountries, err := parseAllowlistedCountryCodes(dto.AllowlistedCountryCodes)
	if err != nil {
		return domain.PostIntent{}, err
	}

	if dto.QuotePostID != "" && dto.ReplyTo != "" {
		return domain.PostIntent{}, errs.InvalidArgument("quote_post_id", "quote_post_id and reply_to are mutually exclusive")
	}
	if len(dto.Media) > 0 && len(dto.Carousel) > 0 {
		return domain.PostIntent{}, errs.InvalidArgument("carousel", "media and carousel are mutually exclusive")
	}

	mediaField := "media"
	mediaInput := dto.Media
	if len(dto.Carousel) > 0 {
		mediaField = "carousel"
		mediaInput = dto.Carousel
		if len(mediaInput) < 2 {
			return domain.PostIntent{}, errs.InvalidArgument("carousel", "carousel requires at least 2 media items")
		}
	}

	if dto.AltText != "" && len(mediaInput) == 0 {
		return domain.PostIntent{}, errs.InvalidArgument("alt_text", "alt_text is only allowed with media")
	}

	textLen := TextLen(dto.Text)
	if textLen > MaxPostTextLen {
		return domain.PostIntent{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("text exceeds %d characters", MaxPostTextLen),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxPostTextLen,
				"actual": textLen,
			},
		)
	}

	if err := validateLinks(dto.Text, dto.LinkAttachment); err != nil {
		return domain.PostIntent{}, err
	}

	mediaRefs, mediaKind, err := parseMediaItems(mediaField, mediaInput)
	if err != nil {
		return domain.PostIntent{}, err
	}

	replyControl, err := parseReplyControl(dto.ReplyControl)
	if err != nil {
		return domain.PostIntent{}, err
	}

	topicTag, err := parseTopicTag(dto.TopicTag)
	if err != nil {
		return domain.PostIntent{}, err
	}

	var pollSpec *domain.PollSpec
	if dto.Poll != nil && hasRawJSONValue(dto.PollAttachment) {
		return domain.PostIntent{}, errs.InvalidArgument("poll_attachment", "cannot specify both poll and poll_attachment")
	}
	if hasRawJSONValue(dto.PollAttachment) {
		pa, paErr := ParsePollAttachment(dto.PollAttachment)
		if paErr != nil {
			return domain.PostIntent{}, paErr
		}
		if pa != nil {
			opts := []string{pa.OptionA, pa.OptionB}
			if pa.OptionC != "" {
				opts = append(opts, pa.OptionC)
			}
			if pa.OptionD != "" {
				opts = append(opts, pa.OptionD)
			}
			pollSpec = &domain.PollSpec{Options: opts}
		}
	} else {
		pollSpec, err = parsePoll(dto.Poll)
		if err != nil {
			return domain.PostIntent{}, err
		}
	}

	var gifRef *domain.GIFRef
	if dto.GIF != nil && hasRawJSONValue(dto.GIFAttachment) {
		return domain.PostIntent{}, errs.InvalidArgument("gif_attachment", "cannot specify both gif and gif_attachment")
	}
	if hasRawJSONValue(dto.GIFAttachment) {
		ga, gaErr := ParseGIFAttachment(dto.GIFAttachment)
		if gaErr != nil {
			return domain.PostIntent{}, gaErr
		}
		if ga != nil {
			gifRef = &domain.GIFRef{
				Provider: ga.Provider,
				ID:       ga.GIFID,
			}
		}
	} else {
		gifRef, err = parseGIF(dto.GIF)
		if err != nil {
			return domain.PostIntent{}, err
		}
	}

	if pollSpec != nil && gifRef != nil {
		return domain.PostIntent{}, errs.InvalidArgument("gif_attachment", "poll_attachment and gif_attachment are mutually exclusive")
	}

	textAttachment, err := parseTextAttachment(dto.TextAttachment)
	if err != nil {
		return domain.PostIntent{}, err
	}

	present := map[string]bool{
		"text":                   textLen > 0,
		"media":                  len(mediaRefs) > 0,
		"reply_to":               dto.ReplyTo != "",
		"poll":                   pollSpec != nil,
		"gif":                    gifRef != nil,
		"ghost":                  dto.Ghost,
		"spoiler_media":          dto.SpoilerMedia,
		"text_spoilers":          len(dto.TextSpoilers) > 0,
		"text_attachment":        textAttachment != nil,
		"enable_reply_approvals": dto.EnableReplyApprovals,
	}
	if err := evalCompat(present); err != nil {
		return domain.PostIntent{}, err
	}

	textSpoilers, err := parseTextSpoilers(dto.TextSpoilers, textLen)
	if err != nil {
		return domain.PostIntent{}, err
	}

	if textLen == 0 && len(mediaRefs) == 0 && gifRef == nil && pollSpec == nil && textAttachment == nil && dto.LinkAttachment == "" && dto.QuotePostID == "" {
		return domain.PostIntent{}, errs.InvalidArgument("text", "post must contain text or an attachment")
	}

	return domain.PostIntent{
		Text:                 dto.Text,
		Media:                mediaRefs,
		MediaKind:            mediaKind,
		LinkAttachment:       dto.LinkAttachment,
		QuotePostID:          dto.QuotePostID,
		ReplyTo:              dto.ReplyTo,
		AltText:              dto.AltText,
		ReplyControl:         replyControl,
		TopicTag:             topicTag,
		Poll:                 pollSpec,
		GIF:                  gifRef,
		Ghost:                dto.Ghost,
		SpoilerMedia:         dto.SpoilerMedia,
		TextSpoilers:         textSpoilers,
		TextAttachment:       textAttachment,
		IsMadeWithAI:             dto.IsMadeWithAI,
		LocationID:               dto.LocationID,
		EnableReplyApprovals:     dto.EnableReplyApprovals,
		CrossreshareToIG:         dto.CrossreshareToIG,
		CrossreshareToIGDarkMode: dto.CrossreshareToIGDarkMode,
		AllowlistedCountryCodes:  allowlistedCountries,
		Account:                  dto.Account,
		DryRun:                   dto.DryRun,
	}, nil
}

func parseAllowlistedCountryCodes(codes []string) ([]string, error) {
	if len(codes) == 0 {
		return nil, nil
	}
	if len(codes) > MaxAllowlistedCountryCodes {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("allowlisted_country_codes exceeds maximum of %d countries", MaxAllowlistedCountryCodes),
			errs.WithDetails{
				"field":  "allowlisted_country_codes",
				"limit":  MaxAllowlistedCountryCodes,
				"actual": len(codes),
			},
		)
	}
	out := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for i, code := range codes {
		if !isoCountryCodePattern.MatchString(code) {
			return nil, errs.InvalidArgument(
				fmt.Sprintf("allowlisted_country_codes[%d]", i),
				fmt.Sprintf("country code %q must be an uppercase ISO 3166-1 alpha-2 code (e.g. US, CA)", code),
			)
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out, nil
}

func hasRawJSONValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func validateLinks(text, linkAttachment string) error {
	unique := make(map[string]struct{})
	for _, match := range urlPattern.FindAllString(text, -1) {
		cleaned := strings.TrimRight(match, ".,;:!?)")
		if norm, ok := normalizeHTTPURL(cleaned); ok {
			unique[norm] = struct{}{}
		}
	}

	if linkAttachment != "" {
		norm, ok := normalizeHTTPURL(linkAttachment)
		if !ok {
			return errs.InvalidArgument("link_attachment", "link_attachment must be a valid http or https URL")
		}
		unique[norm] = struct{}{}
	}

	if len(unique) > MaxPostLinks {
		return errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("post exceeds maximum of %d unique links", MaxPostLinks),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxPostLinks,
				"actual": len(unique),
			},
		)
	}
	return nil
}

func normalizeHTTPURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", false
	}
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	b.WriteString(strings.ToLower(u.Host))
	b.WriteString(u.EscapedPath())
	if u.RawQuery != "" {
		b.WriteByte('?')
		b.WriteString(u.RawQuery)
	}
	if u.Fragment != "" {
		b.WriteByte('#')
		b.WriteString(u.Fragment)
	}
	return b.String(), true
}

func parseMediaItems(field string, items []MediaDTO) ([]domain.MediaRef, domain.MediaKind, error) {
	if len(items) == 0 {
		return nil, domain.MediaKindText, nil
	}
	if len(items) > MaxMediaItems {
		return nil, "", errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("%s exceeds maximum of %d items", field, MaxMediaItems),
			errs.WithDetails{
				"field":  field,
				"limit":  MaxMediaItems,
				"actual": len(items),
			},
		)
	}

	refs := make([]domain.MediaRef, 0, len(items))
	for i, item := range items {
		if item.StagedID == "" && item.URL == "" {
			return nil, "", errs.InvalidArgument(fmt.Sprintf("%s[%d].url", field, i), "media item requires staged_id or url")
		}
		if item.URL != "" {
			if _, ok := normalizeHTTPURL(item.URL); !ok {
				return nil, "", errs.InvalidArgument(fmt.Sprintf("%s[%d].url", field, i), "media item url must be a valid http or https URL")
			}
		}
		kind, err := parseMediaItemKind(field, i, item.Kind, item.URL)
		if err != nil {
			return nil, "", err
		}
		refs = append(refs, domain.MediaRef{
			StagedID: item.StagedID,
			URL:      item.URL,
			Kind:     kind,
			AltText:  item.AltText,
			SHA256:   item.SHA256,
		})
	}

	if len(refs) == 1 {
		return refs, refs[0].Kind, nil
	}
	return refs, domain.MediaKindCarousel, nil
}

func parseMediaItemKind(field string, idx int, rawKind, rawURL string) (domain.MediaKind, error) {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "":
		lower := strings.ToLower(rawURL)
		if strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".mov") {
			return domain.MediaKindVideo, nil
		}
		return domain.MediaKindImage, nil
	case string(domain.MediaKindImage):
		return domain.MediaKindImage, nil
	case string(domain.MediaKindVideo):
		return domain.MediaKindVideo, nil
	default:
		return "", errs.InvalidArgument(fmt.Sprintf("%s[%d].kind", field, idx), "media item kind must be image or video")
	}
}

func parseReplyControl(raw string) (domain.ReplyControl, error) {
	rc, err := ValidateThreadsReplyControl(raw)
	if err != nil {
		return "", err
	}
	return domain.ReplyControl(rc), nil
}

func parseTopicTag(raw TopicTagField) (string, error) {
	s := string(raw)
	if s == "" {
		return "", nil
	}
	if s == topicTagArraySentinel || s == topicTagInvalidSentinel {
		return "", errs.InvalidArgument("topic_tag", "topic_tag must be a single string")
	}
	if strings.TrimSpace(s) == "" {
		return "", errs.InvalidArgument("topic_tag", "topic_tag must not be blank")
	}
	tagLen := TextLen(s)
	if tagLen > MaxTopicTagLen {
		return "", errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("topic_tag exceeds %d characters", MaxTopicTagLen),
			errs.WithDetails{
				"field":  "topic_tag",
				"limit":  MaxTopicTagLen,
				"actual": tagLen,
			},
		)
	}
	if strings.ContainsAny(s, ".&") {
		return "", errs.InvalidArgument("topic_tag", "topic_tag must not contain '.' or '&'")
	}
	return s, nil
}

func parsePoll(dto *PollDTO) (*domain.PollSpec, error) {
	if dto == nil {
		return nil, nil
	}
	if len(dto.Options) < MinPollOptions || len(dto.Options) > MaxPollOptions {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("poll.options must have between %d and %d options", MinPollOptions, MaxPollOptions),
			errs.WithDetails{
				"field":  "poll.options",
				"limit":  MaxPollOptions,
				"actual": len(dto.Options),
			},
		)
	}
	opts := make([]string, len(dto.Options))
	for i, opt := range dto.Options {
		if strings.TrimSpace(opt) == "" {
			return nil, errs.InvalidArgument(fmt.Sprintf("poll.options[%d]", i), "poll option must not be empty")
		}
		opts[i] = opt
	}
	if dto.DurationSeconds < 0 {
		return nil, errs.InvalidArgument("poll.duration_seconds", "poll duration_seconds must be non-negative")
	}
	return &domain.PollSpec{
		Options:         opts,
		DurationSeconds: dto.DurationSeconds,
	}, nil
}

func parseGIF(dto *GIFDTO) (*domain.GIFRef, error) {
	if dto == nil {
		return nil, nil
	}
	if dto.Provider != "giphy" {
		return nil, errs.InvalidArgument("gif.provider", "gif provider must be \"giphy\"")
	}
	if strings.TrimSpace(dto.ID) == "" {
		return nil, errs.InvalidArgument("gif.id", "gif id is required")
	}
	return &domain.GIFRef{
		Provider: dto.Provider,
		ID:       dto.ID,
	}, nil
}

func parseTextSpoilers(dtos []TextSpoilerDTO, textLen int) ([]domain.TextSpoiler, error) {
	if len(dtos) == 0 {
		return nil, nil
	}
	out := make([]domain.TextSpoiler, 0, len(dtos))
	for i, s := range dtos {
		if s.Offset < 0 {
			return nil, errs.InvalidArgument(fmt.Sprintf("text_spoilers[%d].offset", i), "text spoiler offset must be non-negative")
		}
		if s.Length <= 0 {
			return nil, errs.InvalidArgument(fmt.Sprintf("text_spoilers[%d].length", i), "text spoiler length must be positive")
		}
		if s.Offset > textLen || s.Length > textLen-s.Offset {
			return nil, errs.InvalidArgument(fmt.Sprintf("text_spoilers[%d]", i), "text spoiler range exceeds text length")
		}
		out = append(out, domain.TextSpoiler{
			Offset: s.Offset,
			Length: s.Length,
		})
	}

	sorted := make([]domain.TextSpoiler, len(out))
	copy(sorted, out)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Offset == sorted[j].Offset {
			return sorted[i].Length < sorted[j].Length
		}
		return sorted[i].Offset < sorted[j].Offset
	})
	for i := 1; i < len(sorted); i++ {
		if sorted[i-1].Offset+sorted[i-1].Length > sorted[i].Offset {
			return nil, errs.InvalidArgument("text_spoilers", "text spoilers must not overlap")
		}
	}
	return out, nil
}

func parseTextAttachment(dto *TextAttachmentDTO) (*domain.TextAttachment, error) {
	if dto == nil {
		return nil, nil
	}
	plainLen := TextLen(dto.Plaintext)
	if plainLen == 0 {
		return nil, errs.InvalidArgument("text_attachment.plaintext", "text_attachment.plaintext is required")
	}
	if plainLen > MaxTextAttachmentLen {
		return nil, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("text_attachment.plaintext exceeds %d characters", MaxTextAttachmentLen),
			errs.WithDetails{
				"field":  "text_attachment.plaintext",
				"limit":  MaxTextAttachmentLen,
				"actual": plainLen,
			},
		)
	}
	if dto.LinkURL != "" {
		if _, ok := normalizeHTTPURL(dto.LinkURL); !ok {
			return nil, errs.InvalidArgument("text_attachment.link_url", "text_attachment.link_url must be a valid http or https URL")
		}
	}
	var styling []domain.TextStyling
	if len(dto.Styling) > 0 {
		styling = make([]domain.TextStyling, 0, len(dto.Styling))
		for i, st := range dto.Styling {
			if st.Offset < 0 {
				return nil, errs.InvalidArgument(fmt.Sprintf("text_attachment.styling[%d].offset", i), "styling offset must be non-negative")
			}
			if st.Length <= 0 {
				return nil, errs.InvalidArgument(fmt.Sprintf("text_attachment.styling[%d].length", i), "styling length must be positive")
			}
			if st.Offset > plainLen || st.Length > plainLen-st.Offset {
				return nil, errs.InvalidArgument(fmt.Sprintf("text_attachment.styling[%d]", i), "styling range exceeds plaintext length")
			}
			if strings.TrimSpace(st.Style) == "" {
				return nil, errs.InvalidArgument(fmt.Sprintf("text_attachment.styling[%d].style", i), "styling style is required")
			}
			styling = append(styling, domain.TextStyling{
				Offset: st.Offset,
				Length: st.Length,
				Style:  st.Style,
			})
		}
	}
	return &domain.TextAttachment{
		Plaintext: dto.Plaintext,
		LinkURL:   dto.LinkURL,
		Styling:   styling,
	}, nil
}
