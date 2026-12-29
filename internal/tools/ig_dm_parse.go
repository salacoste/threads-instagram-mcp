package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
)

const (
	// DefaultIGDMListThreadsLimit is the default page size for ig_dm_list_threads (STORY-20-03).
	DefaultIGDMListThreadsLimit = 10
	// MaxIGDMListThreadsLimit is the maximum page size for ig_dm_list_threads (STORY-20-03).
	MaxIGDMListThreadsLimit = 25
	// DefaultIGDMGetThreadLimit is the default message page size for ig_dm_get_thread (STORY-20-03).
	DefaultIGDMGetThreadLimit = 20
	// MaxIGDMGetThreadLimit is the maximum message page size for ig_dm_get_thread (STORY-20-03).
	MaxIGDMGetThreadLimit = 50
	// MaxIGDMTextLen is the maximum Instagram DM message length under TextLen (STORY-20-05).
	MaxIGDMTextLen = 1000
	// MaxIGPrivateReplyBytes is the maximum UTF-8 byte length for ig_private_reply text (STORY-23-01).
	MaxIGPrivateReplyBytes = 1000
	// MaxIGDMIceBreakers is Meta's maximum number of ice breaker prompts (STORY-30-01).
	MaxIGDMIceBreakers = 4
	// MaxIGDMPersistentMenuItems is Meta's maximum number of persistent menu items (STORY-30-01).
	MaxIGDMPersistentMenuItems = 3
	// MaxIGDMQuickReplies is Meta's maximum number of quick replies per DM (STORY-30-01).
	MaxIGDMQuickReplies = 13
	// MaxIGDMQuickReplyTitleRunes is Meta's maximum rune length for a quick reply title (STORY-30-01).
	MaxIGDMQuickReplyTitleRunes = 20
)

// IGDMListThreadsArgs holds validated arguments for ig_dm_list_threads.
type IGDMListThreadsArgs struct {
	Account string
	Limit   int
	Cursor  string
}

// ParseIGDMListThreadsArgs validates raw JSON arguments for ig_dm_list_threads:
//   - limit: 1..25, default 10
//   - cursor: optional opaque base64url bound to acct
func ParseIGDMListThreadsArgs(raw json.RawMessage, acct domain.AccountID) (IGDMListThreadsArgs, error) {
	var in struct {
		Account string `json:"account"`
		Limit   *int   `json:"limit"`
		Cursor  string `json:"cursor"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_list_threads arguments: %v", err))
		}
	}

	limit := DefaultIGDMListThreadsLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGDMListThreadsLimit {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGDMListThreadsLimit))
		}
		limit = *in.Limit
	}

	after := ""
	if cur := strings.TrimSpace(in.Cursor); cur != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cur)
		if err != nil {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		var payload igCursorPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if acct != "" && payload.AccountID != string(acct) {
			return IGDMListThreadsArgs{}, errs.InvalidArgument("cursor", "cursor belongs to a different account")
		}
		after = payload.After
	}

	return IGDMListThreadsArgs{
		Account: strings.TrimSpace(in.Account),
		Limit:   limit,
		Cursor:  after,
	}, nil
}

// IGDMGetThreadArgs holds validated arguments for ig_dm_get_thread.
type IGDMGetThreadArgs struct {
	Account  string
	ThreadID string
	Limit    int
}

// ParseIGDMGetThreadArgs validates raw JSON arguments for ig_dm_get_thread:
//   - thread_id: required non-empty string
//   - limit: 1..50, default 20
func ParseIGDMGetThreadArgs(raw json.RawMessage) (IGDMGetThreadArgs, error) {
	var in struct {
		Account  string `json:"account"`
		ThreadID string `json:"thread_id"`
		Limit    *int   `json:"limit"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDMGetThreadArgs{}, errs.InvalidArgument("thread_id", "thread_id is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDMGetThreadArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_get_thread arguments: %v", err))
	}

	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		return IGDMGetThreadArgs{}, errs.InvalidArgument("thread_id", "thread_id is required")
	}

	limit := DefaultIGDMGetThreadLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGDMGetThreadLimit {
			return IGDMGetThreadArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGDMGetThreadLimit))
		}
		limit = *in.Limit
	}

	return IGDMGetThreadArgs{
		Account:  strings.TrimSpace(in.Account),
		ThreadID: threadID,
		Limit:    limit,
	}, nil
}

// DMDecision is the policy evaluation result for an ig_dm_send request (STORY-20-05).
type DMDecision struct {
	Allowed bool
	Tag     string
	Reason  string
}

// DecideIGDMSend validates message text (1..1000 chars via TextLen) and evaluates Meta's
// 24h standard and 7d HUMAN_AGENT reply window policy against w.
func DecideIGDMSend(w dmwindow.Window, humanAgentRequested, humanAgentEnabled bool, text string) (DMDecision, error) {
	return DecideIGDMRichSend(w, humanAgentRequested, humanAgentEnabled, text, false)
}

// DecideIGDMRichSend validates DM body/text and evaluates Meta's 24h standard and
// 7d HUMAN_AGENT reply window policy against w (STORY-30-01).
// When hasRichBody is true (media_attachment or reaction is present), text may be empty.
func DecideIGDMRichSend(w dmwindow.Window, humanAgentRequested, humanAgentEnabled bool, text string, hasRichBody bool) (DMDecision, error) {
	if strings.TrimSpace(text) == "" {
		if !hasRichBody {
			return DMDecision{}, errs.InvalidArgument("text", "DM text must not be empty")
		}
	} else if n := TextLen(text); n > MaxIGDMTextLen {
		return DMDecision{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("DM text exceeds %d characters", MaxIGDMTextLen),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxIGDMTextLen,
				"actual": n,
			},
		)
	}

	if !w.HasUserMessage {
		const reason = "no_user_message"
		return DMDecision{Allowed: false, Reason: reason}, errs.New(
			errs.CodePolicyViolation,
			"cannot send Instagram DM: no prior message from user",
			errs.WithDetails{"reason": reason},
			errs.WithHint("Instagram only allows replying after the user initiates a conversation; see docs/guides/instagram-dms.md#troubleshooting."),
		)
	}

	if w.StandardOpen {
		return DMDecision{Allowed: true, Tag: ""}, nil
	}

	if humanAgentRequested {
		if !humanAgentEnabled {
			const reason = "human_agent_not_enabled"
			return DMDecision{Allowed: false, Reason: reason}, errs.New(
				errs.CodePolicyViolation,
				"HUMAN_AGENT messaging is not enabled in server configuration",
				errs.WithDetails{"reason": reason},
				errs.WithHint("Enable ig_dm.human_agent_enabled (--ig-dm-human-agent) only after Meta approves the Human Agent permission; see docs/guides/instagram-dms.md#human-agent."),
			)
		}
		if w.HumanAgentOpen {
			return DMDecision{Allowed: true, Tag: "HUMAN_AGENT"}, nil
		}
		const reason = "outside_human_agent_window"
		return DMDecision{Allowed: false, Reason: reason}, errs.New(
			errs.CodePolicyViolation,
			"cannot send Instagram DM: 7-day HUMAN_AGENT reply window has closed",
			errs.WithDetails{"reason": reason},
			errs.WithHint("Wait for the user to send a new message before replying; see docs/guides/instagram-dms.md#messaging-window."),
		)
	}

	const reason = "outside_24h_window"
	return DMDecision{Allowed: false, Reason: reason}, errs.New(
		errs.CodePolicyViolation,
		"cannot send Instagram DM: 24-hour standard reply window has closed",
		errs.WithDetails{"reason": reason},
		errs.WithHint("Wait for the user to send a new message, or use human_agent: true if your app has Meta Human Agent approval and ig_dm.human_agent_enabled is set; see docs/guides/instagram-dms.md#messaging-window."),
	)
}

func validateHTTPSURL(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errs.InvalidArgument(field, field+" is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errs.InvalidArgument(field, fmt.Sprintf("invalid %s: %v", field, err))
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errs.InvalidArgument(field, field+" must use https://")
	}
	if u.User != nil {
		return "", errs.InvalidArgument(field, field+" must not contain credentials")
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return "", errs.InvalidArgument(field, field+" must include a host")
	}
	return trimmed, nil
}

// IGDMSendArgs holds validated arguments for ig_dm_send (STORY-20-05, STORY-21-04, STORY-30-01).
type IGDMSendArgs struct {
	Account         string
	ThreadID        string
	RecipientIGSID  string
	Text            string
	HumanAgent      bool
	QuickReplies    []domain.IGDMQuickReply
	ReplyToMID      string
	Reaction        *domain.IGDMReaction
	MediaAttachment *domain.IGDMMediaAttachment
	DryRun          bool
}

// HasRichFields reports whether any rich DM extension field is set.
func (a IGDMSendArgs) HasRichFields() bool {
	return len(a.QuickReplies) > 0 ||
		a.ReplyToMID != "" ||
		a.Reaction != nil ||
		a.MediaAttachment != nil
}

// ParseIGDMRichSend validates a map-based ig_dm_send payload (including rich fields).
func ParseIGDMRichSend(raw map[string]any) (IGDMSendArgs, error) {
	if raw == nil {
		return IGDMSendArgs{}, errs.InvalidArgument("text", "text, media_attachment, or reaction is required")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return IGDMSendArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_send arguments: %v", err))
	}
	return ParseIGDMSendArgs(b)
}

// ParseIGDMSendArgs validates raw JSON arguments for ig_dm_send:
//   - schedule_at is explicitly rejected with invalid_argument
//   - at least one of thread_id or recipient_igsid is required
//   - at least one of text, media_attachment, or reaction is required
//   - text (when present) must be 1..1000 characters (via TextLen)
//   - quick_replies: max 13 items, each title 1..20 runes, non-empty payload
//   - reply_to_mid: optional string
//   - reaction: optional {action: "react"|"unreact", mid (required), emoji (required for react)}
//   - media_attachment: optional {type: "image"|"video"|"audio", url (valid https:// URL)}
//   - dry_run: optional boolean
func ParseIGDMSendArgs(raw json.RawMessage) (IGDMSendArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDMSendArgs{}, errs.InvalidArgument("text", "text is required")
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawMap); err == nil {
		if _, hasSchedule := rawMap["schedule_at"]; hasSchedule {
			return IGDMSendArgs{}, errs.InvalidArgument("schedule_at", "scheduled Instagram DMs are not supported")
		}
	}

	var in struct {
		Account         string                      `json:"account"`
		ThreadID        string                      `json:"thread_id"`
		RecipientIGSID  string                      `json:"recipient_igsid"`
		Text            string                      `json:"text"`
		HumanAgent      bool                        `json:"human_agent"`
		QuickReplies    []domain.IGDMQuickReply     `json:"quick_replies"`
		ReplyToMID      string                      `json:"reply_to_mid"`
		Reaction        *domain.IGDMReaction        `json:"reaction"`
		MediaAttachment *domain.IGDMMediaAttachment `json:"media_attachment"`
		DryRun          bool                        `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDMSendArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_send arguments: %v", err))
	}

	threadID := strings.TrimSpace(in.ThreadID)
	recipient := strings.TrimSpace(in.RecipientIGSID)
	if threadID == "" && recipient == "" {
		return IGDMSendArgs{}, errs.InvalidArgument("recipient_igsid", "thread_id or recipient_igsid is required")
	}

	var quickReplies []domain.IGDMQuickReply
	if len(in.QuickReplies) > 0 {
		if len(in.QuickReplies) > MaxIGDMQuickReplies {
			return IGDMSendArgs{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("quick_replies exceeds maximum of %d items", MaxIGDMQuickReplies),
				errs.WithDetails{
					"field":  "quick_replies",
					"limit":  MaxIGDMQuickReplies,
					"actual": len(in.QuickReplies),
				},
			)
		}
		quickReplies = make([]domain.IGDMQuickReply, 0, len(in.QuickReplies))
		for i, qr := range in.QuickReplies {
			title := strings.TrimSpace(qr.Title)
			if title == "" {
				return IGDMSendArgs{}, errs.InvalidArgument("quick_replies", fmt.Sprintf("quick_replies[%d].title must not be empty", i))
			}
			if n := utf8.RuneCountInString(title); n > MaxIGDMQuickReplyTitleRunes {
				return IGDMSendArgs{}, errs.New(
					errs.CodeInvalidArgument,
					fmt.Sprintf("quick_replies[%d].title exceeds %d characters", i, MaxIGDMQuickReplyTitleRunes),
					errs.WithDetails{
						"field":  "quick_replies",
						"limit":  MaxIGDMQuickReplyTitleRunes,
						"actual": n,
					},
				)
			}
			payload := strings.TrimSpace(qr.Payload)
			if payload == "" {
				return IGDMSendArgs{}, errs.InvalidArgument("quick_replies", fmt.Sprintf("quick_replies[%d].payload must not be empty", i))
			}
			quickReplies = append(quickReplies, domain.IGDMQuickReply{
				Title:   title,
				Payload: payload,
			})
		}
	}

	var reaction *domain.IGDMReaction
	if in.Reaction != nil {
		action := strings.TrimSpace(in.Reaction.Action)
		if action != "react" && action != "unreact" {
			return IGDMSendArgs{}, errs.InvalidArgument("reaction.action", "reaction.action must be 'react' or 'unreact'")
		}
		mid := strings.TrimSpace(in.Reaction.MID)
		if mid == "" {
			return IGDMSendArgs{}, errs.InvalidArgument("reaction.mid", "reaction.mid is required")
		}
		emoji := strings.TrimSpace(in.Reaction.Emoji)
		if action == "react" && emoji == "" {
			return IGDMSendArgs{}, errs.InvalidArgument("reaction.emoji", "reaction.emoji is required when reaction.action is 'react'")
		}
		reaction = &domain.IGDMReaction{
			Action: action,
			MID:    mid,
			Emoji:  emoji,
		}
	}

	var mediaAttachment *domain.IGDMMediaAttachment
	if in.MediaAttachment != nil {
		attType := strings.TrimSpace(in.MediaAttachment.Type)
		if attType != "image" && attType != "video" && attType != "audio" {
			return IGDMSendArgs{}, errs.InvalidArgument("media_attachment.type", "media_attachment.type must be 'image', 'video', or 'audio'")
		}
		attURL, urlErr := validateHTTPSURL("media_attachment.url", in.MediaAttachment.URL)
		if urlErr != nil {
			return IGDMSendArgs{}, urlErr
		}
		mediaAttachment = &domain.IGDMMediaAttachment{
			Type: attType,
			URL:  attURL,
		}
	}

	hasText := strings.TrimSpace(in.Text) != ""
	if !hasText && mediaAttachment == nil && reaction == nil {
		return IGDMSendArgs{}, errs.InvalidArgument("text", "DM text must not be empty")
	}
	if hasText {
		if n := TextLen(in.Text); n > MaxIGDMTextLen {
			return IGDMSendArgs{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("DM text exceeds %d characters", MaxIGDMTextLen),
				errs.WithDetails{
					"field":  "text",
					"limit":  MaxIGDMTextLen,
					"actual": n,
				},
			)
		}
	}

	return IGDMSendArgs{
		Account:         strings.TrimSpace(in.Account),
		ThreadID:        threadID,
		RecipientIGSID:  recipient,
		Text:            in.Text,
		HumanAgent:      in.HumanAgent,
		QuickReplies:    quickReplies,
		ReplyToMID:      strings.TrimSpace(in.ReplyToMID),
		Reaction:        reaction,
		MediaAttachment: mediaAttachment,
		DryRun:          in.DryRun,
	}, nil
}

// ParseIGDMSetProfile validates a map-based ig_dm_set_profile payload (STORY-30-01).
func ParseIGDMSetProfile(raw map[string]any) (domain.IGDMSetProfileIntent, error) {
	if raw == nil {
		return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("arguments", "at least one of ice_breakers, persistent_menu, or clear is required")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_set_profile arguments: %v", err))
	}
	return ParseIGDMSetProfileArgs(b)
}

// ParseIGDMSetProfileArgs validates raw JSON arguments for ig_dm_set_profile (STORY-30-01):
//   - ice_breakers: <= 4 items, non-empty question & payload
//   - persistent_menu: <= 3 items, type in {"postback", "web_url"}, non-empty title;
//     postback requires payload; web_url requires valid https:// URL
//   - clear: items in {"ice_breakers", "persistent_menu"}
//   - at least one of ice_breakers, persistent_menu, or clear must be non-empty
func ParseIGDMSetProfileArgs(raw json.RawMessage) (domain.IGDMSetProfileIntent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("arguments", "at least one of ice_breakers, persistent_menu, or clear is required")
	}

	var in struct {
		Account        string                          `json:"account"`
		IceBreakers    []domain.IGDMIceBreaker         `json:"ice_breakers"`
		PersistentMenu []domain.IGDMPersistentMenuItem `json:"persistent_menu"`
		Clear          []string                        `json:"clear"`
		DryRun         bool                            `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_dm_set_profile arguments: %v", err))
	}

	var iceBreakers []domain.IGDMIceBreaker
	if len(in.IceBreakers) > 0 {
		if len(in.IceBreakers) > MaxIGDMIceBreakers {
			return domain.IGDMSetProfileIntent{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("ice_breakers exceeds maximum of %d items", MaxIGDMIceBreakers),
				errs.WithDetails{
					"field":  "ice_breakers",
					"limit":  MaxIGDMIceBreakers,
					"actual": len(in.IceBreakers),
				},
			)
		}
		iceBreakers = make([]domain.IGDMIceBreaker, 0, len(in.IceBreakers))
		for i, ib := range in.IceBreakers {
			q := strings.TrimSpace(ib.Question)
			if q == "" {
				return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("ice_breakers", fmt.Sprintf("ice_breakers[%d].question must not be empty", i))
			}
			p := strings.TrimSpace(ib.Payload)
			if p == "" {
				return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("ice_breakers", fmt.Sprintf("ice_breakers[%d].payload must not be empty", i))
			}
			iceBreakers = append(iceBreakers, domain.IGDMIceBreaker{
				Question: q,
				Payload:  p,
			})
		}
	}

	var menu []domain.IGDMPersistentMenuItem
	if len(in.PersistentMenu) > 0 {
		if len(in.PersistentMenu) > MaxIGDMPersistentMenuItems {
			return domain.IGDMSetProfileIntent{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("persistent_menu exceeds maximum of %d items", MaxIGDMPersistentMenuItems),
				errs.WithDetails{
					"field":  "persistent_menu",
					"limit":  MaxIGDMPersistentMenuItems,
					"actual": len(in.PersistentMenu),
				},
			)
		}
		menu = make([]domain.IGDMPersistentMenuItem, 0, len(in.PersistentMenu))
		for i, item := range in.PersistentMenu {
			itemType := strings.TrimSpace(item.Type)
			if itemType != "postback" && itemType != "web_url" {
				return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("persistent_menu", fmt.Sprintf("persistent_menu[%d].type must be 'postback' or 'web_url'", i))
			}
			title := strings.TrimSpace(item.Title)
			if title == "" {
				return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("persistent_menu", fmt.Sprintf("persistent_menu[%d].title must not be empty", i))
			}
			outItem := domain.IGDMPersistentMenuItem{
				Type:  itemType,
				Title: title,
			}
			if itemType == "postback" {
				p := strings.TrimSpace(item.Payload)
				if p == "" {
					return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("persistent_menu", fmt.Sprintf("persistent_menu[%d].payload is required for postback items", i))
				}
				outItem.Payload = p
			} else {
				u, urlErr := validateHTTPSURL("persistent_menu", item.URL)
				if urlErr != nil {
					return domain.IGDMSetProfileIntent{}, urlErr
				}
				outItem.URL = u
			}
			menu = append(menu, outItem)
		}
	}

	var clearFields []string
	if len(in.Clear) > 0 {
		seen := make(map[string]struct{}, len(in.Clear))
		clearFields = make([]string, 0, len(in.Clear))
		for _, f := range in.Clear {
			trimmedField := strings.TrimSpace(f)
			if trimmedField != "ice_breakers" && trimmedField != "persistent_menu" {
				return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("clear", fmt.Sprintf("unsupported clear field %q; must be 'ice_breakers' or 'persistent_menu'", trimmedField))
			}
			if _, dup := seen[trimmedField]; !dup {
				seen[trimmedField] = struct{}{}
				clearFields = append(clearFields, trimmedField)
			}
		}
	}

	if len(iceBreakers) == 0 && len(menu) == 0 && len(clearFields) == 0 {
		return domain.IGDMSetProfileIntent{}, errs.InvalidArgument("arguments", "at least one of ice_breakers, persistent_menu, or clear is required")
	}

	return domain.IGDMSetProfileIntent{
		Account:        strings.TrimSpace(in.Account),
		IceBreakers:    iceBreakers,
		PersistentMenu: menu,
		Clear:          clearFields,
		DryRun:         in.DryRun,
	}, nil
}

// DMProfileCatalogEntry returns the ig_dm_set_profile tool definition in toolset ig.dm
// ready to be included in IGDMCatalog() (STORY-30-01).
func DMProfileCatalogEntry() Entry {
	return Entry{
		Name:    "ig_dm_set_profile",
		Toolset: "ig.dm",
		Class:   ClassWrite,
		Annotations: Annotations{
			ReadOnlyHint:    false,
			DestructiveHint: false,
			IdempotentHint:  true,
			OpenWorldHint:   true,
		},
		Description: "Configure or clear Instagram DM ice breakers (max 4) and persistent menu items (max 3) after human confirmation. Requires --enable-ig-dm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"account": map[string]any{"type": "string"},
				"ice_breakers": map[string]any{
					"type":     "array",
					"maxItems": MaxIGDMIceBreakers,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"question": map[string]any{"type": "string", "minLength": 1},
							"payload":  map[string]any{"type": "string", "minLength": 1},
						},
						"required":             []string{"question", "payload"},
						"additionalProperties": false,
					},
				},
				"persistent_menu": map[string]any{
					"type":     "array",
					"maxItems": MaxIGDMPersistentMenuItems,
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"type":    map[string]any{"type": "string", "enum": []string{"postback", "web_url"}},
							"title":   map[string]any{"type": "string", "minLength": 1},
							"payload": map[string]any{"type": "string"},
							"url":     map[string]any{"type": "string"},
						},
						"required":             []string{"type", "title"},
						"additionalProperties": false,
					},
				},
				"clear": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "string",
						"enum": []string{"ice_breakers", "persistent_menu"},
					},
				},
				"dry_run": map[string]any{"type": "boolean"},
			},
			"additionalProperties": false,
		},
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"op_id":           map[string]any{"type": "string"},
				"kind":            map[string]any{"type": "string"},
				"account":         map[string]any{"type": "string"},
				"phase":           map[string]any{"type": "string"},
				"confirm_channel": map[string]any{"type": "string"},
				"approval_url":    map[string]any{"type": "string"},
				"expires_at":      map[string]any{"type": "string"},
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

// IGPrivateReplyArgs holds validated arguments for ig_private_reply (STORY-23-01).
type IGPrivateReplyArgs struct {
	Account   string
	CommentID string
	Text      string
	DryRun    bool
}

// ParseIGPrivateReplyArgs validates raw JSON arguments for ig_private_reply:
//   - comment_id: required non-empty string
//   - text: required non-empty string, 1..1000 UTF-8 bytes
//   - dry_run: optional boolean
func ParseIGPrivateReplyArgs(raw json.RawMessage) (IGPrivateReplyArgs, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGPrivateReplyArgs{}, errs.InvalidArgument("comment_id", "comment_id is required")
	}

	var in struct {
		Account   string `json:"account"`
		CommentID string `json:"comment_id"`
		Text      string `json:"text"`
		DryRun    bool   `json:"dry_run"`
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGPrivateReplyArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_private_reply arguments: %v", err))
	}

	commentID := strings.TrimSpace(in.CommentID)
	if commentID == "" {
		return IGPrivateReplyArgs{}, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	if strings.TrimSpace(in.Text) == "" {
		return IGPrivateReplyArgs{}, errs.InvalidArgument("text", "private reply text must not be empty")
	}
	if n := len(in.Text); n > MaxIGPrivateReplyBytes {
		return IGPrivateReplyArgs{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("private reply text exceeds %d UTF-8 bytes", MaxIGPrivateReplyBytes),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxIGPrivateReplyBytes,
				"actual": n,
			},
		)
	}

	return IGPrivateReplyArgs{
		Account:   strings.TrimSpace(in.Account),
		CommentID: commentID,
		Text:      in.Text,
		DryRun:    in.DryRun,
	}, nil
}
