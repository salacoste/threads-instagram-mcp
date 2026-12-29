package instagram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// Sender source indicators for Instagram DM conversations (STORY-24-05, FR-220).
const (
	DMSenderSourceAPI         = "api"
	DMSenderSourceWebhooks    = "webhooks"
	DMSenderSourceUnavailable = "unavailable"
)

// DMParticipant identifies one participant in an Instagram DM conversation.
type DMParticipant struct {
	IGSID    string
	Username string
}

// DMMessage is one message inside an Instagram DM conversation.
type DMMessage struct {
	ID       string
	FromID   string
	FromUser string
	ToID     string
	Text     string
	At       time.Time
}

// Conversation represents an Instagram DM conversation and optionally its messages.
type Conversation struct {
	ID           string
	UpdatedAt    time.Time
	Participants []DMParticipant
	Messages     []DMMessage
	SenderSource string // "api" | "webhooks" | "unavailable"
}

// ConversationsPage is a cursor-paginated page of Instagram DM conversations.
type ConversationsPage = Page[Conversation]

type rawDMParticipant struct {
	ID       string `json:"id"`
	Username string `json:"username,omitempty"`
}

type rawDMMessage struct {
	ID          string           `json:"id"`
	CreatedTime string           `json:"created_time"`
	Message     string           `json:"message"`
	From        rawDMParticipant `json:"from"`
	To          *struct {
		Data []rawDMParticipant `json:"data,omitempty"`
	} `json:"to,omitempty"`
}

type rawConversation struct {
	ID           string `json:"id"`
	UpdatedTime  string `json:"updated_time,omitempty"`
	Participants *struct {
		Data []rawDMParticipant `json:"data,omitempty"`
	} `json:"participants,omitempty"`
	Messages *struct {
		Data   []rawDMMessage `json:"data,omitempty"`
		Paging *rawPaging     `json:"paging,omitempty"`
	} `json:"messages,omitempty"`
}

type rawConversationsList struct {
	Data   []rawConversation `json:"data"`
	Paging *rawPaging        `json:"paging,omitempty"`
}

// DecodeConversations decodes a raw GET /{ig-user-id}/conversations JSON response.
func DecodeConversations(raw []byte) (ConversationsPage, error) {
	var resp rawConversationsList
	if err := json.Unmarshal(raw, &resp); err != nil {
		return ConversationsPage{}, fmt.Errorf("instagram: decode conversations: %w", err)
	}
	items := make([]Conversation, 0, len(resp.Data))
	for _, rc := range resp.Data {
		conv, err := decodeRawConversation(rc)
		if err != nil {
			return ConversationsPage{}, err
		}
		items = append(items, conv)
	}
	after := ""
	if resp.Paging != nil && resp.Paging.Next != "" && resp.Paging.Cursors != nil {
		after = resp.Paging.Cursors.After
	}
	return ConversationsPage{
		Items: items,
		After: after,
	}, nil
}

// DecodeConversation decodes a raw GET /{conversation-id}?fields=messages{...} JSON response.
func DecodeConversation(raw []byte) (Conversation, error) {
	var rc rawConversation
	if err := json.Unmarshal(raw, &rc); err != nil {
		return Conversation{}, fmt.Errorf("instagram: decode conversation: %w", err)
	}
	return decodeRawConversation(rc)
}

func decodeRawConversation(rc rawConversation) (Conversation, error) {
	updatedAt, err := parseMetaTimestamp(rc.UpdatedTime)
	if err != nil {
		return Conversation{}, fmt.Errorf("instagram: decode conversation %q updated_time: %w", rc.ID, err)
	}
	var participants []DMParticipant
	if rc.Participants != nil {
		participants = make([]DMParticipant, 0, len(rc.Participants.Data))
		for _, p := range rc.Participants.Data {
			participants = append(participants, DMParticipant{
				IGSID:    strings.TrimSpace(p.ID),
				Username: p.Username,
			})
		}
	}
	var messages []DMMessage
	if rc.Messages != nil {
		messages = make([]DMMessage, 0, len(rc.Messages.Data))
		for _, m := range rc.Messages.Data {
			at, mErr := parseMetaTimestamp(m.CreatedTime)
			if mErr != nil {
				return Conversation{}, fmt.Errorf("instagram: decode message %q created_time: %w", m.ID, mErr)
			}
			toID := ""
			if m.To != nil && len(m.To.Data) > 0 {
				toID = strings.TrimSpace(m.To.Data[0].ID)
			}
			messages = append(messages, DMMessage{
				ID:       strings.TrimSpace(m.ID),
				FromID:   strings.TrimSpace(m.From.ID),
				FromUser: m.From.Username,
				ToID:     toID,
				Text:     m.Message,
				At:       at,
			})
		}
	}
	return Conversation{
		ID:           strings.TrimSpace(rc.ID),
		UpdatedAt:    updatedAt,
		Participants: participants,
		Messages:     messages,
	}, nil
}

func (c *HTTPClient) messagingScopeName() string {
	if c.profile.Name == "ig_login" {
		return "instagram_business_manage_messages"
	}
	return "instagram_manage_messages"
}

func mapIGDMError(err error, requiredScope string) error {
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	if e.Upstream != nil && e.Upstream.Code == 10 && e.Upstream.Subcode == 2018278 {
		msgLower := strings.ToLower(e.Upstream.Message)
		reason := "outside_24h_window"
		if strings.Contains(msgLower, "no prior message") {
			reason = "no_user_message"
		}
		return errs.New(
			errs.CodePolicyViolation,
			"Instagram messaging policy rejected the send",
			errs.WithDetails{"reason": reason},
			errs.WithHint("Meta rejected the DM because the reply window is closed or the user has not messaged first; see docs/guides/instagram-dms.md#troubleshooting."),
			errs.WithUpstream(*e.Upstream),
		)
	}
	if e.Upstream != nil && e.Upstream.Code == 200 {
		msgLower := strings.ToLower(e.Upstream.Message)
		if strings.Contains(msgLower, "allow access to messages") || strings.Contains(msgLower, "access to messages") {
			return errs.New(
				errs.CodeMissingScope,
				"Instagram messaging access is disabled in Instagram app settings",
				errs.WithDetails{"reason": "ig_messages_access_disabled"},
				errs.WithHint("Enable 'Allow access to messages' in the Instagram app under Settings > Messages and story replies > Message controls."),
				errs.WithUpstream(*e.Upstream),
			)
		}
	}
	return mapIGScopeError(err, requiredScope)
}

func isU41SenderError(err error) bool {
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	if e.Upstream != nil && (e.Upstream.Code == 1 || e.Upstream.Code == 500) {
		return true
	}
	return e.Code == errs.CodeUnavailable && e.Upstream != nil
}

// ListConversations fetches one page of Instagram DM conversations via
// GET /{v}/{igUserID}/conversations?platform=instagram.
// If Meta fails with HTTP 500 or code 1 on the participants field (U41), it retries once
// without participants and marks SenderSource as DMSenderSourceUnavailable so callers can
// hydrate sender metadata from local webhooks.
func (c *HTTPClient) ListConversations(ctx context.Context, igUserID string, limit int, after string) (ConversationsPage, error) {
	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = c.userSegment()
	}
	page, err := c.listConversationsOnce(ctx, seg, limit, after, true)
	if err != nil {
		if isU41SenderError(err) {
			retryPage, retryErr := c.listConversationsOnce(ctx, seg, limit, after, false)
			if retryErr == nil {
				for i := range retryPage.Items {
					retryPage.Items[i].SenderSource = DMSenderSourceUnavailable
				}
				return retryPage, nil
			}
			return ConversationsPage{}, mapIGDMError(retryErr, c.messagingScopeName())
		}
		return ConversationsPage{}, mapIGDMError(err, c.messagingScopeName())
	}
	for i := range page.Items {
		page.Items[i].SenderSource = DMSenderSourceAPI
	}
	return page, nil
}

func (c *HTTPClient) listConversationsOnce(ctx context.Context, seg string, limit int, after string, includeParticipants bool) (ConversationsPage, error) {
	q := url.Values{}
	q.Set("platform", "instagram")
	if includeParticipants {
		q.Set("fields", "id,updated_time,participants{id,username}")
	} else {
		q.Set("fields", "id,updated_time")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if strings.TrimSpace(after) != "" {
		q.Set("after", strings.TrimSpace(after))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, seg+"/conversations", c.token, q, &raw); err != nil {
		return ConversationsPage{}, err
	}
	return DecodeConversations(raw)
}

// GetConversation fetches one Instagram DM conversation and its messages via
// GET /{v}/{threadID}?fields=messages{id,created_time,from,to,message}.
// If Meta fails with HTTP 500 or code 1 on the from field (U41), it retries once omitting
// from and marks SenderSource as DMSenderSourceUnavailable for local webhook hydration.
func (c *HTTPClient) GetConversation(ctx context.Context, threadID string, limit int) (Conversation, error) {
	tid := strings.TrimSpace(threadID)
	if tid == "" {
		return Conversation{}, errs.InvalidArgument("thread_id", "thread_id is required")
	}
	conv, err := c.getConversationOnce(ctx, tid, limit, true)
	if err != nil {
		if isU41SenderError(err) {
			retryConv, retryErr := c.getConversationOnce(ctx, tid, limit, false)
			if retryErr == nil {
				retryConv.SenderSource = DMSenderSourceUnavailable
				return retryConv, nil
			}
			return Conversation{}, mapIGDMError(retryErr, c.messagingScopeName())
		}
		return Conversation{}, mapIGDMError(err, c.messagingScopeName())
	}
	conv.SenderSource = DMSenderSourceAPI
	return conv, nil
}

func (c *HTTPClient) getConversationOnce(ctx context.Context, tid string, limit int, includeFrom bool) (Conversation, error) {
	q := url.Values{}
	if includeFrom {
		q.Set("fields", "id,messages{id,created_time,from,to,message}")
	} else {
		q.Set("fields", "id,messages{id,created_time,to,message}")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var raw json.RawMessage
	if err := c.graph.Get(ctx, tid, c.token, q, &raw); err != nil {
		return Conversation{}, err
	}
	return DecodeConversation(raw)
}

type dmSendRecipient struct {
	ID string `json:"id"`
}

type dmSendMessage struct {
	Text string `json:"text"`
}

type dmSendPayload struct {
	Recipient     dmSendRecipient `json:"recipient"`
	Message       dmSendMessage   `json:"message"`
	MessagingType string          `json:"messaging_type"`
	Tag           string          `json:"tag,omitempty"`
}

// SendMessage sends an Instagram Direct Message reply via POST /{v}/{ig-user-id}/messages.
// Non-GET requests are never retried by graph.Client, and sends are paced by the per-account
// 2/s client-side rate limiter (STORY-20-05).
func (c *HTTPClient) SendMessage(ctx context.Context, igUserID, recipient, text, tag string) (string, error) {
	recip := strings.TrimSpace(recipient)
	if recip == "" {
		return "", errs.InvalidArgument("recipient_igsid", "recipient_igsid is required")
	}
	if strings.TrimSpace(text) == "" {
		return "", errs.InvalidArgument("text", "DM text must not be empty")
	}
	cleanTag := strings.TrimSpace(tag)
	if cleanTag != "" && cleanTag != "HUMAN_AGENT" {
		return "", errs.InvalidArgument("tag", "unsupported messaging tag")
	}

	seg := strings.TrimSpace(igUserID)
	if seg == "" {
		seg = c.userSegment()
	}

	if err := c.dmLimiter.Wait(ctx, seg); err != nil {
		return "", err
	}

	payload := dmSendPayload{
		Recipient:     dmSendRecipient{ID: recip},
		Message:       dmSendMessage{Text: text},
		MessagingType: "RESPONSE",
	}
	if cleanTag == "HUMAN_AGENT" {
		payload.MessagingType = "MESSAGE_TAG"
		payload.Tag = "HUMAN_AGENT"
	}

	var resp struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if err := c.graph.PostJSON(ctx, seg+"/messages", c.token, nil, payload, &resp); err != nil {
		return "", mapIGDMError(err, c.messagingScopeName())
	}
	id := strings.TrimSpace(resp.MessageID)
	if id == "" {
		return "", errs.New(errs.CodeUpstreamError, "instagram dm send response missing message_id")
	}
	return id, nil
}
