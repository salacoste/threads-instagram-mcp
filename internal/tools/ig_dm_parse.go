package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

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
	if strings.TrimSpace(text) == "" {
		return DMDecision{}, errs.InvalidArgument("text", "DM text must not be empty")
	}
	if n := TextLen(text); n > MaxIGDMTextLen {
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

// IGDMSendArgs holds validated arguments for ig_dm_send (STORY-20-05, STORY-21-04).
type IGDMSendArgs struct {
	Account        string
	ThreadID       string
	RecipientIGSID string
	Text           string
	HumanAgent     bool
	DryRun         bool
}

// ParseIGDMSendArgs validates raw JSON arguments for ig_dm_send:
//   - schedule_at is explicitly rejected with invalid_argument
//   - at least one of thread_id or recipient_igsid is required
//   - text must be non-empty and 1..1000 characters (via TextLen)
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
		Account        string `json:"account"`
		ThreadID       string `json:"thread_id"`
		RecipientIGSID string `json:"recipient_igsid"`
		Text           string `json:"text"`
		HumanAgent     bool   `json:"human_agent"`
		DryRun         bool   `json:"dry_run"`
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

	if strings.TrimSpace(in.Text) == "" {
		return IGDMSendArgs{}, errs.InvalidArgument("text", "DM text must not be empty")
	}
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

	return IGDMSendArgs{
		Account:        strings.TrimSpace(in.Account),
		ThreadID:       threadID,
		RecipientIGSID: recipient,
		Text:           in.Text,
		HumanAgent:     in.HumanAgent,
		DryRun:         in.DryRun,
	}, nil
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
