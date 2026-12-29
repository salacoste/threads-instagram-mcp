package threads

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// MaxPollOptionRunes is Meta's maximum UTF-8 rune length for each Threads poll option.
	MaxPollOptionRunes = 25

	// GIFProviderTenor is the canonical Meta Threads API GIF provider name for Tenor.
	GIFProviderTenor = "TENOR"
	// GIFProviderGiphy is the canonical Meta Threads API GIF provider name for GIPHY.
	GIFProviderGiphy = "GIPHY"
)

// AllowedReplyControls is the set of official Meta Threads API reply_control values.
var AllowedReplyControls = map[string]bool{
	"everyone":                true,
	"accounts_you_follow":     true,
	"mentioned_only":          true,
	"parent_post_author_only": true,
	"followers_only":          true,
}

// ValidateReplyControl validates and normalizes a Meta Threads API reply_control value.
// An empty string is allowed (omitted).
func ValidateReplyControl(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return "", nil
	}
	if !AllowedReplyControls[v] {
		return "", errs.InvalidArgument(
			"reply_control",
			fmt.Sprintf("invalid reply_control %q; allowed: everyone, accounts_you_follow, mentioned_only, parent_post_author_only, followers_only", raw),
		)
	}
	return v, nil
}

// PollAttachment represents Meta's official Threads poll_attachment JSON parameter.
// OptionA and OptionB are required; OptionC and OptionD are optional with no gap
// (OptionD requires OptionC). Each non-empty option must be at most 25 UTF-8 runes.
type PollAttachment struct {
	OptionA string `json:"option_a"`
	OptionB string `json:"option_b"`
	OptionC string `json:"option_c,omitempty"`
	OptionD string `json:"option_d,omitempty"`
}

func (p *PollAttachment) normalized() (PollAttachment, error) {
	if p == nil {
		return PollAttachment{}, errs.InvalidArgument("poll_attachment", "poll_attachment is required")
	}
	norm := PollAttachment{
		OptionA: strings.TrimSpace(p.OptionA),
		OptionB: strings.TrimSpace(p.OptionB),
		OptionC: strings.TrimSpace(p.OptionC),
		OptionD: strings.TrimSpace(p.OptionD),
	}
	if norm.OptionA == "" {
		return PollAttachment{}, errs.InvalidArgument("poll_attachment.option_a", "poll option_a is required")
	}
	if norm.OptionB == "" {
		return PollAttachment{}, errs.InvalidArgument("poll_attachment.option_b", "poll option_b is required")
	}
	if norm.OptionD != "" && norm.OptionC == "" {
		return PollAttachment{}, errs.InvalidArgument("poll_attachment.option_d", "poll option_d requires option_c")
	}

	checks := []struct {
		field string
		value string
	}{
		{field: "option_a", value: norm.OptionA},
		{field: "option_b", value: norm.OptionB},
		{field: "option_c", value: norm.OptionC},
		{field: "option_d", value: norm.OptionD},
	}
	for _, c := range checks {
		if c.value == "" {
			continue
		}
		if n := utf8.RuneCountInString(c.value); n > MaxPollOptionRunes {
			return PollAttachment{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("poll %s exceeds %d characters", c.field, MaxPollOptionRunes),
				errs.WithDetails{
					"field":  "poll_attachment." + c.field,
					"limit":  MaxPollOptionRunes,
					"actual": n,
				},
			)
		}
	}
	return norm, nil
}

// Validate checks PollAttachment against Meta Threads API constraints.
func (p *PollAttachment) Validate() error {
	_, err := p.normalized()
	return err
}

// MarshalMetaJSON validates p and encodes it as Meta's poll_attachment JSON string
// ({"option_a":...,"option_b":...} with optional option_c/option_d).
func (p *PollAttachment) MarshalMetaJSON() (string, error) {
	norm, err := p.normalized()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("encode poll_attachment: %w", err)
	}
	return string(b), nil
}

// GIFAttachment represents Meta's official Threads gif_attachment JSON parameter.
// GIFID must be non-empty and Provider must be TENOR or GIPHY (case-normalized uppercase).
type GIFAttachment struct {
	GIFID    string `json:"gif_id"`
	Provider string `json:"provider"`
}

func (g *GIFAttachment) normalized() (GIFAttachment, error) {
	if g == nil {
		return GIFAttachment{}, errs.InvalidArgument("gif_attachment", "gif_attachment is required")
	}
	id := strings.TrimSpace(g.GIFID)
	if id == "" {
		return GIFAttachment{}, errs.InvalidArgument("gif_attachment.gif_id", "gif_id is required")
	}
	prov := strings.ToUpper(strings.TrimSpace(g.Provider))
	switch prov {
	case GIFProviderTenor, GIFProviderGiphy:
	default:
		return GIFAttachment{}, errs.InvalidArgument(
			"gif_attachment.provider",
			fmt.Sprintf("gif provider must be %s or %s", GIFProviderTenor, GIFProviderGiphy),
		)
	}
	return GIFAttachment{
		GIFID:    id,
		Provider: prov,
	}, nil
}

// Validate checks GIFAttachment against Meta Threads API constraints.
func (g *GIFAttachment) Validate() error {
	_, err := g.normalized()
	return err
}

// MarshalMetaJSON validates g and encodes it as Meta's gif_attachment JSON string
// ({"gif_id":...,"provider":...}).
func (g *GIFAttachment) MarshalMetaJSON() (string, error) {
	norm, err := g.normalized()
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("encode gif_attachment: %w", err)
	}
	return string(b), nil
}
