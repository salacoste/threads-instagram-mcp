package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

// ParsePollAttachment parses and validates a Threads poll_attachment input (object with
// option_a..option_d or options[] shorthand, JSON bytes/string, or *threads.PollAttachment).
// Returns (nil, nil) when raw is nil or JSON null.
func ParsePollAttachment(raw any) (*threads.PollAttachment, error) {
	if raw == nil {
		return nil, nil
	}

	switch v := raw.(type) {
	case *threads.PollAttachment:
		if v == nil {
			return nil, nil
		}
		return validateAndNormalizePoll(*v)
	case threads.PollAttachment:
		return validateAndNormalizePoll(v)
	case json.RawMessage:
		return parsePollFromJSONBytes([]byte(v))
	case []byte:
		return parsePollFromJSONBytes(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || trimmed == "null" {
			return nil, nil
		}
		return parsePollFromJSONBytes([]byte(trimmed))
	case map[string]any:
		return parsePollFromMap(v)
	default:
		return nil, errs.InvalidArgument("poll_attachment", "poll_attachment must be an object with option_a and option_b")
	}
}

func parsePollFromJSONBytes(b []byte) (*threads.PollAttachment, error) {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, errs.InvalidArgument("poll_attachment", "poll_attachment must be a valid JSON object")
	}
	return parsePollFromMap(obj)
}

func parsePollFromMap(m map[string]any) (*threads.PollAttachment, error) {
	if m == nil {
		return nil, nil
	}
	hasNamed := false
	hasOptions := false
	for k := range m {
		switch k {
		case "option_a", "option_b", "option_c", "option_d":
			hasNamed = true
		case "options":
			hasOptions = true
		default:
			return nil, errs.InvalidArgument("poll_attachment", fmt.Sprintf("unknown poll_attachment field %q", k))
		}
	}
	if hasNamed && hasOptions {
		return nil, errs.InvalidArgument("poll_attachment", "poll_attachment cannot mix option_a..option_d with options[]")
	}

	var p threads.PollAttachment
	if hasOptions {
		opts, err := extractStringSlice("poll_attachment.options", m["options"])
		if err != nil {
			return nil, err
		}
		if len(opts) > MaxPollOptions {
			return nil, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("poll_attachment.options exceeds maximum of %d options", MaxPollOptions),
				errs.WithDetails{
					"field":  "poll_attachment.options",
					"limit":  MaxPollOptions,
					"actual": len(opts),
				},
			)
		}
		if len(opts) > 0 {
			p.OptionA = opts[0]
		}
		if len(opts) > 1 {
			p.OptionB = opts[1]
		}
		if len(opts) > 2 {
			p.OptionC = opts[2]
		}
		if len(opts) > 3 {
			p.OptionD = opts[3]
		}
		return validateAndNormalizePoll(p)
	}

	var err error
	if p.OptionA, err = extractOptionalString("poll_attachment.option_a", m["option_a"]); err != nil {
		return nil, err
	}
	if p.OptionB, err = extractOptionalString("poll_attachment.option_b", m["option_b"]); err != nil {
		return nil, err
	}
	if p.OptionC, err = extractOptionalString("poll_attachment.option_c", m["option_c"]); err != nil {
		return nil, err
	}
	if p.OptionD, err = extractOptionalString("poll_attachment.option_d", m["option_d"]); err != nil {
		return nil, err
	}
	return validateAndNormalizePoll(p)
}

func validateAndNormalizePoll(in threads.PollAttachment) (*threads.PollAttachment, error) {
	out := &threads.PollAttachment{
		OptionA: strings.TrimSpace(in.OptionA),
		OptionB: strings.TrimSpace(in.OptionB),
		OptionC: strings.TrimSpace(in.OptionC),
		OptionD: strings.TrimSpace(in.OptionD),
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

// ParseGIFAttachment parses and validates a Threads gif_attachment input (object with
// gif_id/id and provider, JSON bytes/string, or *threads.GIFAttachment).
// Provider is case-normalized to uppercase ("TENOR" or "GIPHY").
// Returns (nil, nil) when raw is nil or JSON null.
func ParseGIFAttachment(raw any) (*threads.GIFAttachment, error) {
	if raw == nil {
		return nil, nil
	}

	switch v := raw.(type) {
	case *threads.GIFAttachment:
		if v == nil {
			return nil, nil
		}
		return validateAndNormalizeGIF(*v)
	case threads.GIFAttachment:
		return validateAndNormalizeGIF(v)
	case json.RawMessage:
		return parseGIFFromJSONBytes([]byte(v))
	case []byte:
		return parseGIFFromJSONBytes(v)
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || trimmed == "null" {
			return nil, nil
		}
		return parseGIFFromJSONBytes([]byte(trimmed))
	case map[string]any:
		return parseGIFFromMap(v)
	default:
		return nil, errs.InvalidArgument("gif_attachment", "gif_attachment must be an object with gif_id and provider")
	}
}

func parseGIFFromJSONBytes(b []byte) (*threads.GIFAttachment, error) {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, errs.InvalidArgument("gif_attachment", "gif_attachment must be a valid JSON object")
	}
	return parseGIFFromMap(obj)
}

func parseGIFFromMap(m map[string]any) (*threads.GIFAttachment, error) {
	if m == nil {
		return nil, nil
	}
	for k := range m {
		switch k {
		case "gif_id", "id", "provider":
		default:
			return nil, errs.InvalidArgument("gif_attachment", fmt.Sprintf("unknown gif_attachment field %q", k))
		}
	}

	gifID, err := extractOptionalString("gif_attachment.gif_id", m["gif_id"])
	if err != nil {
		return nil, err
	}
	altID, err := extractOptionalString("gif_attachment.id", m["id"])
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(gifID) != "" && strings.TrimSpace(altID) != "" && strings.TrimSpace(gifID) != strings.TrimSpace(altID) {
		return nil, errs.InvalidArgument("gif_attachment.gif_id", "gif_attachment cannot specify conflicting gif_id and id values")
	}
	if strings.TrimSpace(gifID) == "" {
		gifID = altID
	}

	provider, err := extractOptionalString("gif_attachment.provider", m["provider"])
	if err != nil {
		return nil, err
	}

	return validateAndNormalizeGIF(threads.GIFAttachment{
		GIFID:    gifID,
		Provider: provider,
	})
}

func validateAndNormalizeGIF(in threads.GIFAttachment) (*threads.GIFAttachment, error) {
	out := &threads.GIFAttachment{
		GIFID:    strings.TrimSpace(in.GIFID),
		Provider: strings.ToUpper(strings.TrimSpace(in.Provider)),
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidateThreadsReplyControl validates and normalizes a Threads reply_control value
// against Meta's official allowlist: everyone, accounts_you_follow, mentioned_only,
// parent_post_author_only, followers_only. Empty input returns ("", nil).
func ValidateThreadsReplyControl(raw string) (string, error) {
	return threads.ValidateReplyControl(raw)
}

func extractOptionalString(field string, v any) (string, error) {
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", errs.InvalidArgument(field, fmt.Sprintf("%s must be a string", field))
	}
	return s, nil
}

func extractStringSlice(field string, v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	switch s := v.(type) {
	case []string:
		return s, nil
	case []any:
		out := make([]string, 0, len(s))
		for i, item := range s {
			str, ok := item.(string)
			if !ok {
				return nil, errs.InvalidArgument(fmt.Sprintf("%s[%d]", field, i), "poll option must be a string")
			}
			out = append(out, str)
		}
		return out, nil
	default:
		return nil, errs.InvalidArgument(field, fmt.Sprintf("%s must be an array of strings", field))
	}
}
