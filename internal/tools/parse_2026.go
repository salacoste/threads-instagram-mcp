package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// MinChainLinks is the minimum number of links in a post chain.
	MinChainLinks = 2
	// MaxChainLinks is the maximum number of links in a post chain.
	MaxChainLinks = 20
)

// CompatKind describes the relationship enforced by a CompatRule.
type CompatKind string

const (
	// CompatConflict forbids First and Second from being set together.
	CompatConflict CompatKind = "conflict"
	// CompatRequires requires First to be set whenever Second is set.
	CompatRequires CompatKind = "requires"
)

// CompatRule is one row of the frozen feature compatibility table.
// When violated, ParsePost returns invalid_argument with details.field set to Second.
type CompatRule struct {
	First  string     `json:"first"`
	Second string     `json:"second"`
	Kind   CompatKind `json:"kind"`
	Reason string     `json:"reason"`
}

// compatRules is the single frozen compatibility table (data only).
var compatRules = []CompatRule{
	{
		First:  "text_attachment",
		Second: "poll",
		Kind:   CompatConflict,
		Reason: "text_attachment cannot be combined with poll",
	},
	{
		First:  "gif",
		Second: "media",
		Kind:   CompatConflict,
		Reason: "gif cannot be combined with media",
	},
	{
		First:  "poll",
		Second: "media",
		Kind:   CompatConflict,
		Reason: "poll cannot be combined with media",
	},
	{
		First:  "ghost",
		Second: "poll",
		Kind:   CompatConflict,
		Reason: "ghost post cannot include a poll",
	},
	{
		First:  "ghost",
		Second: "reply_to",
		Kind:   CompatConflict,
		Reason: "ghost post cannot be a reply",
	},
	{
		First:  "media",
		Second: "spoiler_media",
		Kind:   CompatRequires,
		Reason: "spoiler_media requires media",
	},
	{
		First:  "text",
		Second: "text_spoilers",
		Kind:   CompatRequires,
		Reason: "text_spoilers requires text",
	},
}

// CompatRules returns a copy of the frozen compatibility rules table.
func CompatRules() []CompatRule {
	out := make([]CompatRule, len(compatRules))
	copy(out, compatRules)
	return out
}

func evalCompat(present map[string]bool) error {
	for _, rule := range compatRules {
		switch rule.Kind {
		case CompatConflict:
			if present[rule.First] && present[rule.Second] {
				return errs.InvalidArgument(rule.Second, rule.Reason)
			}
		case CompatRequires:
			if present[rule.Second] && !present[rule.First] {
				return errs.InvalidArgument(rule.Second, rule.Reason)
			}
		}
	}
	return nil
}

// ReplyDTO is the wire DTO accepted by threads_reply.
type ReplyDTO struct {
	ReplyTo              string             `json:"reply_to"`
	Text                 string             `json:"text,omitempty"`
	Media                []MediaDTO         `json:"media,omitempty"`
	Carousel             []MediaDTO         `json:"carousel,omitempty"`
	LinkAttachment       string             `json:"link_attachment,omitempty"`
	AltText              string             `json:"alt_text,omitempty"`
	ReplyControl         string             `json:"reply_control,omitempty"`
	TopicTag             TopicTagField      `json:"topic_tag,omitempty"`
	Poll                 *PollDTO           `json:"poll,omitempty"`
	GIF                  *GIFDTO            `json:"gif,omitempty"`
	Ghost                bool               `json:"ghost,omitempty"`
	SpoilerMedia         bool               `json:"spoiler_media,omitempty"`
	TextSpoilers         []TextSpoilerDTO   `json:"text_spoilers,omitempty"`
	TextAttachment       *TextAttachmentDTO `json:"text_attachment,omitempty"`
	IsMadeWithAI         bool               `json:"is_made_with_ai,omitempty"`
	LocationID           string             `json:"location_id,omitempty"`
	EnableReplyApprovals bool               `json:"enable_reply_approvals,omitempty"`
	GeoGating            json.RawMessage    `json:"geo_gating,omitempty"`
	Account              string             `json:"account,omitempty"`
	DryRun               bool               `json:"dry_run,omitempty"`
}

// ParseReply validates dto using PostDTO rules with reply_to required.
func ParseReply(dto ReplyDTO) (domain.ReplyIntent, error) {
	if strings.TrimSpace(dto.ReplyTo) == "" {
		return domain.ReplyIntent{}, errs.InvalidArgument("reply_to", "reply_to is required")
	}

	post, err := ParsePost(PostDTO{
		ReplyTo:              dto.ReplyTo,
		Text:                 dto.Text,
		Media:                dto.Media,
		Carousel:             dto.Carousel,
		LinkAttachment:       dto.LinkAttachment,
		AltText:              dto.AltText,
		ReplyControl:         dto.ReplyControl,
		TopicTag:             dto.TopicTag,
		Poll:                 dto.Poll,
		GIF:                  dto.GIF,
		Ghost:                dto.Ghost,
		SpoilerMedia:         dto.SpoilerMedia,
		TextSpoilers:         dto.TextSpoilers,
		TextAttachment:       dto.TextAttachment,
		IsMadeWithAI:         dto.IsMadeWithAI,
		LocationID:           dto.LocationID,
		EnableReplyApprovals: dto.EnableReplyApprovals,
		GeoGating:            dto.GeoGating,
		Account:              dto.Account,
		DryRun:               dto.DryRun,
	})
	if err != nil {
		return domain.ReplyIntent{}, err
	}

	return domain.ReplyIntent{
		ReplyTo:              post.ReplyTo,
		Text:                 post.Text,
		Media:                post.Media,
		MediaKind:            post.MediaKind,
		LinkAttachment:       post.LinkAttachment,
		AltText:              post.AltText,
		ReplyControl:         post.ReplyControl,
		TopicTag:             post.TopicTag,
		Poll:                 post.Poll,
		GIF:                  post.GIF,
		SpoilerMedia:         post.SpoilerMedia,
		TextSpoilers:         post.TextSpoilers,
		TextAttachment:       post.TextAttachment,
		IsMadeWithAI:         post.IsMadeWithAI,
		LocationID:           post.LocationID,
		EnableReplyApprovals: post.EnableReplyApprovals,
		Account:              post.Account,
		DryRun:               post.DryRun,
	}, nil
}

// RepostDTO is the wire DTO accepted by threads_repost.
type RepostDTO struct {
	PostID  string     `json:"post_id"`
	Text    string     `json:"text,omitempty"`
	Media   []MediaDTO `json:"media,omitempty"`
	Account string     `json:"account,omitempty"`
	DryRun  bool       `json:"dry_run,omitempty"`
}

// ParseRepost validates dto and converts it into a domain.RepostIntent.
// Text and media are rejected.
func ParseRepost(dto RepostDTO) (domain.RepostIntent, error) {
	if strings.TrimSpace(dto.PostID) == "" {
		return domain.RepostIntent{}, errs.InvalidArgument("post_id", "post_id is required")
	}
	if TextLen(dto.Text) > 0 {
		return domain.RepostIntent{}, errs.InvalidArgument("text", "repost does not accept text")
	}
	if len(dto.Media) > 0 {
		return domain.RepostIntent{}, errs.InvalidArgument("media", "repost does not accept media")
	}
	return domain.RepostIntent{
		PostID:  strings.TrimSpace(dto.PostID),
		Account: dto.Account,
		DryRun:  dto.DryRun,
	}, nil
}

// ChainDTO is the wire DTO accepted by threads_post_chain.
type ChainDTO struct {
	Links   []PostDTO `json:"links"`
	Account string    `json:"account,omitempty"`
	DryRun  bool      `json:"dry_run,omitempty"`
}

// ParseChain validates every link in dto.Links before returning a single domain.ChainIntent.
// Link errors carry field="links[k].<field>". Links 2..N must not set reply_to or quote_post_id.
func ParseChain(dto ChainDTO) (domain.ChainIntent, error) {
	if len(dto.Links) < MinChainLinks {
		return domain.ChainIntent{}, errs.InvalidArgument("links", fmt.Sprintf("chain requires at least %d links", MinChainLinks))
	}
	if len(dto.Links) > MaxChainLinks {
		return domain.ChainIntent{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("chain exceeds maximum of %d links", MaxChainLinks),
			errs.WithDetails{
				"field":  "links",
				"limit":  MaxChainLinks,
				"actual": len(dto.Links),
			},
		)
	}

	parsed := make([]domain.PostIntent, 0, len(dto.Links))
	for i, link := range dto.Links {
		if i > 0 {
			if link.ReplyTo != "" {
				return domain.ChainIntent{}, errs.InvalidArgument(
					fmt.Sprintf("links[%d].reply_to", i),
					"only the first link in a chain may set reply_to",
				)
			}
			if link.QuotePostID != "" {
				return domain.ChainIntent{}, errs.InvalidArgument(
					fmt.Sprintf("links[%d].quote_post_id", i),
					"only the first link in a chain may set quote_post_id",
				)
			}
		}

		intent, err := ParsePost(link)
		if err != nil {
			return domain.ChainIntent{}, prefixFieldError(err, fmt.Sprintf("links[%d]", i))
		}
		parsed = append(parsed, intent)
	}

	return domain.ChainIntent{
		Links:   parsed,
		Account: dto.Account,
		DryRun:  dto.DryRun,
	}, nil
}

func prefixFieldError(err error, prefix string) error {
	e, ok := errs.As(err)
	if !ok {
		return errs.InvalidArgument(prefix, err.Error())
	}
	details := make(map[string]any, len(e.Details)+1)
	for k, v := range e.Details {
		details[k] = v
	}
	if f, ok := details["field"].(string); ok && f != "" {
		details["field"] = prefix + "." + f
	} else {
		details["field"] = prefix
	}
	opts := []errs.Option{errs.WithDetails(details)}
	if e.Hint != "" {
		opts = append(opts, errs.WithHint(e.Hint))
	}
	return errs.New(e.Code, e.Error(), opts...)
}
