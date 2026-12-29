package tools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// DefaultIGListCommentsLimit is the default page size for ig_list_comments (STORY-17-02).
	DefaultIGListCommentsLimit = 20
	// MaxIGListCommentsLimit is the maximum page size for ig_list_comments (STORY-17-02).
	MaxIGListCommentsLimit = 50
	// MaxIGCommentReplyLen is the maximum reply text length under TextLen (STORY-17-02).
	MaxIGCommentReplyLen = 2200
)

// IGReplyCommentInput is the DTO parsed by ParseIGReplyComment (STORY-17-02, STORY-21-04).
type IGReplyCommentInput struct {
	Account   string `json:"account,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	CommentID string `json:"comment_id"`
	Text      string `json:"text"`
	DryRun    bool   `json:"dry_run,omitempty"`
}

// ParseIGReplyComment validates in and produces a domain.IGCommentReply intent.
// Validation rejects empty/missing comment_id, empty/whitespace text, or text > 2200 characters
// with errs.CodeInvalidArgument and details.field.
func ParseIGReplyComment(in IGReplyCommentInput) (domain.IGCommentReply, error) {
	commentID := strings.TrimSpace(in.CommentID)
	if commentID == "" {
		return domain.IGCommentReply{}, errs.InvalidArgument("comment_id", "comment_id is required")
	}
	if strings.TrimSpace(in.Text) == "" {
		return domain.IGCommentReply{}, errs.InvalidArgument("text", "reply text must not be empty")
	}
	if n := TextLen(in.Text); n > MaxIGCommentReplyLen {
		return domain.IGCommentReply{}, errs.New(
			errs.CodeInvalidArgument,
			fmt.Sprintf("reply text exceeds %d characters", MaxIGCommentReplyLen),
			errs.WithDetails{
				"field":  "text",
				"limit":  MaxIGCommentReplyLen,
				"actual": n,
			},
		)
	}
	acctID := strings.TrimSpace(in.AccountID)
	if acctID == "" {
		acctID = strings.TrimSpace(in.Account)
	}
	return domain.IGCommentReply{
		AccountID: domain.AccountID(acctID),
		CommentID: commentID,
		Text:      in.Text,
	}, nil
}

// IGListCommentsArgs holds validated arguments for ig_list_comments (STORY-17-02).
type IGListCommentsArgs struct {
	Account       string
	MediaID       string
	Limit         int
	Cursor        string
	IncludeHidden bool
	Format        string
}

// ParseIGListCommentsArgs validates raw JSON arguments for ig_list_comments:
//   - media_id: required non-empty string
//   - limit: 1..50, default 20
//   - cursor: optional opaque base64url bound to acct
//   - include_hidden: optional bool, default true
func ParseIGListCommentsArgs(raw json.RawMessage, acct domain.AccountID) (IGListCommentsArgs, error) {
	var in struct {
		Account       string `json:"account"`
		MediaID       string `json:"media_id"`
		Limit         *int   `json:"limit"`
		Cursor        string `json:"cursor"`
		IncludeHidden *bool  `json:"include_hidden"`
		Format        string `json:"format"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGListCommentsArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGListCommentsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_list_comments arguments: %v", err))
	}

	mediaID := strings.TrimSpace(in.MediaID)
	if mediaID == "" {
		return IGListCommentsArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}

	limit := DefaultIGListCommentsLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGListCommentsLimit {
			return IGListCommentsArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGListCommentsLimit))
		}
		limit = *in.Limit
	}

	after := ""
	if cur := strings.TrimSpace(in.Cursor); cur != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cur)
		if err != nil {
			return IGListCommentsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		var payload igCursorPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return IGListCommentsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
			return IGListCommentsArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if acct != "" && payload.AccountID != string(acct) {
			return IGListCommentsArgs{}, errs.InvalidArgument("cursor", "cursor belongs to a different account")
		}
		after = payload.After
	}

	includeHidden := true
	if in.IncludeHidden != nil {
		includeHidden = *in.IncludeHidden
	}

	format := strings.ToLower(strings.TrimSpace(in.Format))
	switch format {
	case "", "json":
		format = "json"
	case "compact":
	default:
		return IGListCommentsArgs{}, errs.InvalidArgument("format", fmt.Sprintf("unsupported format %q: use json or compact", in.Format))
	}

	return IGListCommentsArgs{
		Account:       strings.TrimSpace(in.Account),
		MediaID:       mediaID,
		Limit:         limit,
		Cursor:        after,
		IncludeHidden: includeHidden,
		Format:        format,
	}, nil
}

// IGToggleCommentsArgs holds validated arguments for ig_toggle_comments (STORY-23-02).
type IGToggleCommentsArgs struct {
	Account        string
	MediaID        string
	CommentEnabled bool
	DryRun         bool
}

// ParseIGToggleCommentsArgs validates raw JSON arguments for ig_toggle_comments:
//   - media_id: required non-empty string
//   - comment_enabled: required boolean
//   - dry_run: optional boolean
func ParseIGToggleCommentsArgs(raw json.RawMessage) (IGToggleCommentsArgs, error) {
	var in struct {
		Account        string `json:"account"`
		MediaID        string `json:"media_id"`
		CommentEnabled *bool  `json:"comment_enabled"`
		DryRun         bool   `json:"dry_run"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGToggleCommentsArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGToggleCommentsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_toggle_comments arguments: %v", err))
	}
	mediaID := strings.TrimSpace(in.MediaID)
	if mediaID == "" {
		return IGToggleCommentsArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	if in.CommentEnabled == nil {
		return IGToggleCommentsArgs{}, errs.InvalidArgument("comment_enabled", "comment_enabled boolean is required")
	}
	return IGToggleCommentsArgs{
		Account:        strings.TrimSpace(in.Account),
		MediaID:        mediaID,
		CommentEnabled: *in.CommentEnabled,
		DryRun:         in.DryRun,
	}, nil
}

// IGDeleteMediaArgs holds validated arguments for ig_delete_media (STORY-23-02).
type IGDeleteMediaArgs struct {
	Account string
	MediaID string
	DryRun  bool
}

// ParseIGDeleteMediaArgs validates raw JSON arguments for ig_delete_media:
//   - media_id: required non-empty string
//   - dry_run: optional boolean
func ParseIGDeleteMediaArgs(raw json.RawMessage) (IGDeleteMediaArgs, error) {
	var in struct {
		Account string `json:"account"`
		MediaID string `json:"media_id"`
		DryRun  bool   `json:"dry_run"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGDeleteMediaArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGDeleteMediaArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_delete_media arguments: %v", err))
	}
	mediaID := strings.TrimSpace(in.MediaID)
	if mediaID == "" {
		return IGDeleteMediaArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	return IGDeleteMediaArgs{
		Account: strings.TrimSpace(in.Account),
		MediaID: mediaID,
		DryRun:  in.DryRun,
	}, nil
}

const (
	// DefaultIGListCollabInvitesLimit is the default page size for ig_list_collab_invites (STORY-23-03).
	DefaultIGListCollabInvitesLimit = 20
	// MaxIGListCollabInvitesLimit is the maximum page size for ig_list_collab_invites (STORY-23-03).
	MaxIGListCollabInvitesLimit = 50
)

// IGListCollabInvitesArgs holds validated arguments for ig_list_collab_invites (STORY-23-03).
type IGListCollabInvitesArgs struct {
	Account string
	Limit   int
	Cursor  string
}

// ParseIGListCollabInvitesArgs validates raw JSON arguments for ig_list_collab_invites:
//   - limit: 1..50, default 20
//   - cursor: optional opaque base64url bound to acct
func ParseIGListCollabInvitesArgs(raw json.RawMessage, acct domain.AccountID) (IGListCollabInvitesArgs, error) {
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
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_list_collab_invites arguments: %v", err))
		}
	}

	limit := DefaultIGListCollabInvitesLimit
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxIGListCollabInvitesLimit {
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", MaxIGListCollabInvitesLimit))
		}
		limit = *in.Limit
	}

	after := ""
	if cur := strings.TrimSpace(in.Cursor); cur != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(cur)
		if err != nil {
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		var payload igCursorPayload
		if err := json.Unmarshal(decoded, &payload); err != nil {
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if strings.TrimSpace(payload.AccountID) == "" || strings.TrimSpace(payload.After) == "" {
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("cursor", "malformed cursor")
		}
		if acct != "" && payload.AccountID != string(acct) {
			return IGListCollabInvitesArgs{}, errs.InvalidArgument("cursor", "cursor belongs to a different account")
		}
		after = payload.After
	}

	return IGListCollabInvitesArgs{
		Account: strings.TrimSpace(in.Account),
		Limit:   limit,
		Cursor:  after,
	}, nil
}

// IGRespondCollabInviteArgs holds validated arguments for ig_respond_collab_invite (STORY-23-03).
type IGRespondCollabInviteArgs struct {
	Account string
	MediaID string
	Accept  bool
	DryRun  bool
}

// ParseIGRespondCollabInviteArgs validates raw JSON arguments for ig_respond_collab_invite:
//   - media_id: required non-empty string
//   - accept: required boolean
//   - dry_run: optional boolean
func ParseIGRespondCollabInviteArgs(raw json.RawMessage) (IGRespondCollabInviteArgs, error) {
	var in struct {
		Account string `json:"account"`
		MediaID string `json:"media_id"`
		Accept  *bool  `json:"accept"`
		DryRun  bool   `json:"dry_run"`
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return IGRespondCollabInviteArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return IGRespondCollabInviteArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_respond_collab_invite arguments: %v", err))
	}
	mediaID := strings.TrimSpace(in.MediaID)
	if mediaID == "" {
		return IGRespondCollabInviteArgs{}, errs.InvalidArgument("media_id", "media_id is required")
	}
	if in.Accept == nil {
		return IGRespondCollabInviteArgs{}, errs.InvalidArgument("accept", "accept boolean is required")
	}
	return IGRespondCollabInviteArgs{
		Account: strings.TrimSpace(in.Account),
		MediaID: mediaID,
		Accept:  *in.Accept,
		DryRun:  in.DryRun,
	}, nil
}
