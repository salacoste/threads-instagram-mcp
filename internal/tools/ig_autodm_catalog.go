package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// ToolsetIGDM is the toolset name for Instagram Direct Messaging and Comment-to-DM tools.
const ToolsetIGDM = "ig.dm"

const (
	// MaxIGAutoDMKeywords is the maximum number of match keywords or exclude terms per rule.
	MaxIGAutoDMKeywords = 20
	// MaxIGAutoDMTemplates is the maximum number of rotating DM or public reply templates per rule.
	MaxIGAutoDMTemplates = 5
	// MaxIGAutoDMTemplateBytes is the maximum UTF-8 byte length for each AutoDM template.
	MaxIGAutoDMTemplateBytes = 1000
	// MaxIGAutoDMReplyRunes is the maximum rune count for each optional public reply template.
	MaxIGAutoDMReplyRunes = 2200
)

// IGAutoDMCatalog returns the opt-in Comment-to-DM rule management tools in toolset ig.dm
// (STORY-30-02). Entries are in canonical lexicographical order.
func IGAutoDMCatalog() []Entry {
	return []Entry{
		igAutoDMRuleListEntry(),
		igAutoDMRuleSetEntry(),
	}
}

func igAutoDMRuleSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":                     map[string]any{"type": "string"},
			"account_id":             map[string]any{"type": "string"},
			"media_id":               map[string]any{"type": "string"},
			"match":                  map[string]any{"type": "string", "enum": []string{"any", "contains", "word", "exact"}},
			"keywords":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"exclude":                map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"dm_templates":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"public_reply_templates": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"enabled":                map[string]any{"type": "boolean"},
			"matched_count":          map[string]any{"type": "integer"},
			"sent_count":             map[string]any{"type": "integer"},
			"last_fired_at":          map[string]any{"type": "string"},
			"created_at":             map[string]any{"type": "string"},
			"updated_at":             map[string]any{"type": "string"},
		},
		"required":             []string{"id", "account_id", "media_id", "match", "dm_templates", "enabled"},
		"additionalProperties": false,
	}
}

func igAutoDMRuleSetEntry() Entry {
	return Entry{
		Name:    "ig_autodm_rule_set",
		Toolset: ToolsetIGDM,
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  false,
			OpenWorldHint:   true,
		},
		Description: "Create, update, enable/disable, or delete an opt-in Instagram Comment-to-DM webhook rule after human confirmation. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account":  map[string]any{"type": "string"},
				"rule_id":  map[string]any{"type": "string"},
				"delete":   map[string]any{"type": "boolean"},
				"media_id": map[string]any{"type": "string", "minLength": 1},
				"match":    map[string]any{"type": "string", "enum": []string{"any", "contains", "word", "exact"}},
				"keywords": map[string]any{
					"type":     "array",
					"maxItems": MaxIGAutoDMKeywords,
					"items":    map[string]any{"type": "string", "minLength": 1},
				},
				"exclude": map[string]any{
					"type":     "array",
					"maxItems": MaxIGAutoDMKeywords,
					"items":    map[string]any{"type": "string", "minLength": 1},
				},
				"dm_templates": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": MaxIGAutoDMTemplates,
					"items":    map[string]any{"type": "string", "minLength": 1, "maxLength": MaxIGAutoDMTemplateBytes},
				},
				"public_reply_templates": map[string]any{
					"type":     "array",
					"maxItems": MaxIGAutoDMTemplates,
					"items":    map[string]any{"type": "string", "minLength": 1, "maxLength": MaxIGAutoDMReplyRunes},
				},
				"enabled": map[string]any{"type": "boolean"},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":           map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"action":          map[string]any{"type": "string"},
				"phase":           map[string]any{"type": "string"},
				"confirm_channel": map[string]any{"type": "string"},
				"rule":            igAutoDMRuleSchema(),
				"deleted":         map[string]any{"type": "boolean"},
				"preview_text":    map[string]any{"type": "string"},
				"payload_digest":  map[string]any{"type": "string"},
				"planned_calls": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"phase"},
			"additionalProperties": false,
		},
	}
}

func igAutoDMRuleListEntry() Entry {
	return Entry{
		Name:    "ig_autodm_rule_list",
		Toolset: ToolsetIGDM,
		Class:   ClassRead,
		Annotations: Annotations{
			ReadOnlyHint:    true,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   false,
		},
		Description: "List configured opt-in Instagram Comment-to-DM webhook rules and delivery counters for the current principal. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"rules": map[string]any{
					"type":  "array",
					"items": igAutoDMRuleSchema(),
				},
			},
			"required":             []string{"rules"},
			"additionalProperties": false,
		},
	}
}

// IGAutoDMRuleSetArgs holds validated arguments for ig_autodm_rule_set (STORY-30-02).
type IGAutoDMRuleSetArgs struct {
	Account              string
	RuleID               string
	Delete               bool
	MediaID              string
	Match                string
	Keywords             []string
	Exclude              []string
	DMTemplates          []string
	PublicReplyTemplates []string
	Enabled              bool
	DryRun               bool
}

// ParseIGAutoDMRuleSet validates raw JSON arguments for ig_autodm_rule_set:
//   - delete=true requires non-empty rule_id
//   - otherwise:
//     - media_id: required ("*" or non-empty media ID)
//     - match: one of {"any", "contains", "word", "exact"}
//     - keywords: 1..20 non-empty items (optional 0..20 when match == "any")
//     - exclude: 0..20 non-empty items
//     - dm_templates: 1..5 non-empty items, each <= 1000 UTF-8 bytes
//     - public_reply_templates: 0..5 non-empty items, each <= 2200 runes
//     - enabled: defaults to true when omitted
func ParseIGAutoDMRuleSet(raw json.RawMessage) (IGAutoDMRuleSetArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}

	var in struct {
		Account              string   `json:"account"`
		RuleID               string   `json:"rule_id"`
		Delete               bool     `json:"delete"`
		MediaID              string   `json:"media_id"`
		Match                string   `json:"match"`
		Keywords             []string `json:"keywords"`
		Exclude              []string `json:"exclude"`
		DMTemplates          []string `json:"dm_templates"`
		PublicReplyTemplates []string `json:"public_reply_templates"`
		Enabled              *bool    `json:"enabled"`
		DryRun               bool     `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_autodm_rule_set arguments: %v", err))
	}

	account := strings.TrimSpace(in.Account)
	ruleID := strings.TrimSpace(in.RuleID)
	if in.Delete {
		if ruleID == "" {
			return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("rule_id", "rule_id is required when delete is true")
		}
		return IGAutoDMRuleSetArgs{
			Account: account,
			RuleID:  ruleID,
			Delete:  true,
			DryRun:  in.DryRun,
		}, nil
	}

	mediaID := strings.TrimSpace(in.MediaID)
	if mediaID == "" {
		return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("media_id", "media_id is required (specific IG media ID or \"*\")")
	}

	matchMode := strings.ToLower(strings.TrimSpace(in.Match))
	switch matchMode {
	case "any", "contains", "word", "exact":
	default:
		return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("match", "match must be one of: any, contains, word, exact")
	}

	if len(in.Keywords) > MaxIGAutoDMKeywords {
		return IGAutoDMRuleSetArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("keywords must have at most %d items", MaxIGAutoDMKeywords),
			errs.WithDetails{"field": "keywords", "limit": MaxIGAutoDMKeywords, "actual": len(in.Keywords)},
		)
	}
	keywords := make([]string, 0, len(in.Keywords))
	for i, rawKW := range in.Keywords {
		kw := strings.TrimSpace(rawKW)
		if kw == "" {
			return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("keywords", fmt.Sprintf("keywords[%d] must not be empty", i))
		}
		keywords = append(keywords, kw)
	}
	if matchMode != "any" && len(keywords) == 0 {
		return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("keywords", fmt.Sprintf("keywords must have 1..%d items when match is %q", MaxIGAutoDMKeywords, matchMode))
	}

	if len(in.Exclude) > MaxIGAutoDMKeywords {
		return IGAutoDMRuleSetArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("exclude must have at most %d items", MaxIGAutoDMKeywords),
			errs.WithDetails{"field": "exclude", "limit": MaxIGAutoDMKeywords, "actual": len(in.Exclude)},
		)
	}
	exclude := make([]string, 0, len(in.Exclude))
	for i, rawExcl := range in.Exclude {
		excl := strings.TrimSpace(rawExcl)
		if excl == "" {
			return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("exclude", fmt.Sprintf("exclude[%d] must not be empty", i))
		}
		exclude = append(exclude, excl)
	}

	if len(in.DMTemplates) < 1 || len(in.DMTemplates) > MaxIGAutoDMTemplates {
		return IGAutoDMRuleSetArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("dm_templates must have between 1 and %d items", MaxIGAutoDMTemplates),
			errs.WithDetails{"field": "dm_templates", "limit": MaxIGAutoDMTemplates, "actual": len(in.DMTemplates)},
		)
	}
	dmTemplates := make([]string, 0, len(in.DMTemplates))
	for i, tpl := range in.DMTemplates {
		if strings.TrimSpace(tpl) == "" {
			return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("dm_templates", fmt.Sprintf("dm_templates[%d] must not be empty", i))
		}
		if n := len(tpl); n > MaxIGAutoDMTemplateBytes {
			return IGAutoDMRuleSetArgs{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("dm_templates[%d] exceeds %d UTF-8 bytes", i, MaxIGAutoDMTemplateBytes),
				errs.WithDetails{"field": "dm_templates", "index": i, "limit": MaxIGAutoDMTemplateBytes, "actual": n},
			)
		}
		dmTemplates = append(dmTemplates, tpl)
	}

	if len(in.PublicReplyTemplates) > MaxIGAutoDMTemplates {
		return IGAutoDMRuleSetArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("public_reply_templates must have at most %d items", MaxIGAutoDMTemplates),
			errs.WithDetails{"field": "public_reply_templates", "limit": MaxIGAutoDMTemplates, "actual": len(in.PublicReplyTemplates)},
		)
	}
	replyTemplates := make([]string, 0, len(in.PublicReplyTemplates))
	for i, tpl := range in.PublicReplyTemplates {
		if strings.TrimSpace(tpl) == "" {
			return IGAutoDMRuleSetArgs{}, errs.InvalidArgument("public_reply_templates", fmt.Sprintf("public_reply_templates[%d] must not be empty", i))
		}
		if n := utf8.RuneCountInString(tpl); n > MaxIGAutoDMReplyRunes {
			return IGAutoDMRuleSetArgs{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("public_reply_templates[%d] exceeds %d runes", i, MaxIGAutoDMReplyRunes),
				errs.WithDetails{"field": "public_reply_templates", "index": i, "limit": MaxIGAutoDMReplyRunes, "actual": n},
			)
		}
		replyTemplates = append(replyTemplates, tpl)
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	return IGAutoDMRuleSetArgs{
		Account:              account,
		RuleID:               ruleID,
		Delete:               false,
		MediaID:              mediaID,
		Match:                matchMode,
		Keywords:             keywords,
		Exclude:              exclude,
		DMTemplates:          dmTemplates,
		PublicReplyTemplates: replyTemplates,
		Enabled:              enabled,
		DryRun:               in.DryRun,
	}, nil
}

// IGAutoDMRuleListArgs holds validated arguments for ig_autodm_rule_list (STORY-30-02).
type IGAutoDMRuleListArgs struct {
	Account string
}

// ParseIGAutoDMRuleList validates raw JSON arguments for ig_autodm_rule_list.
func ParseIGAutoDMRuleList(raw json.RawMessage) (IGAutoDMRuleListArgs, error) {
	var in struct {
		Account string `json:"account"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGAutoDMRuleListArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_autodm_rule_list arguments: %v", err))
		}
	}
	return IGAutoDMRuleListArgs{
		Account: strings.TrimSpace(in.Account),
	}, nil
}
