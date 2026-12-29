package instagram

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// DMRichClient exposes Instagram DM Messenger Profile configuration and rich DM sending
// (quick replies, reply_to, reactions, media attachments) (STORY-30-01).
type DMRichClient interface {
	SetMessengerProfile(ctx context.Context, token, dmBase string, req MessengerProfileRequest) error
	DeleteMessengerProfile(ctx context.Context, token, dmBase string, fields []string) error
	SendRichDM(ctx context.Context, token, dmBase string, req RichDMRequest) (DMMessageResult, error)
}

var _ DMRichClient = (*HTTPClient)(nil)

// IceBreaker configures one Instagram DM ice breaker question/payload pair.
type IceBreaker struct {
	Question string `json:"question"`
	Payload  string `json:"payload"`
}

// PersistentMenuItem configures one Instagram DM persistent menu button.
type PersistentMenuItem struct {
	Type    string `json:"type"` // "postback" | "web_url"
	Title   string `json:"title"`
	Payload string `json:"payload,omitempty"`
	URL     string `json:"url,omitempty"`
}

// MessengerProfileRequest configures Instagram DM ice breakers and/or persistent menu.
type MessengerProfileRequest struct {
	IceBreakers    []IceBreaker         `json:"ice_breakers,omitempty"`
	PersistentMenu []PersistentMenuItem `json:"persistent_menu,omitempty"`
}

// QuickReply configures one text quick reply button on an outbound Instagram DM.
type QuickReply struct {
	Title   string `json:"title"`
	Payload string `json:"payload"`
}

// DMReaction configures a react or unreact sender action on an existing Instagram DM.
type DMReaction struct {
	Action string `json:"action"` // "react" | "unreact"
	MID    string `json:"mid"`
	Emoji  string `json:"emoji,omitempty"`
}

// DMMediaAttachment configures an image, video, or audio attachment on an outbound Instagram DM.
type DMMediaAttachment struct {
	Type string `json:"type"` // "image" | "video" | "audio"
	URL  string `json:"url"`
}

// RichDMRequest holds all fields for sending a rich Instagram DM via POST /{v}/{dmBase}/messages.
type RichDMRequest struct {
	RecipientIGSID  string
	Text            string
	Tag             string
	QuickReplies    []QuickReply
	ReplyToMID      string
	Reaction        *DMReaction
	MediaAttachment *DMMediaAttachment
}

// DMMessageResult is the decoded response from POST /{v}/{dmBase}/messages.
type DMMessageResult struct {
	RecipientID string `json:"recipient_id,omitempty"`
	MessageID   string `json:"message_id,omitempty"`
}

type messengerProfileIceBreakersGroup struct {
	CallToActions []IceBreaker `json:"call_to_actions"`
	Locale        string       `json:"locale"`
}

type messengerProfileMenuGroup struct {
	Locale        string               `json:"locale"`
	CallToActions []PersistentMenuItem `json:"call_to_actions"`
}

type messengerProfilePayload struct {
	Platform       string                             `json:"platform"`
	IceBreakers    []messengerProfileIceBreakersGroup `json:"ice_breakers,omitempty"`
	PersistentMenu []messengerProfileMenuGroup        `json:"persistent_menu,omitempty"`
}

// SetMessengerProfile configures Instagram DM ice breakers and/or persistent menu via
// POST /{v}/{dmBase}/messenger_profile?platform=instagram (STORY-30-01).
// If token is empty, the client's bound token is used.
func (c *HTTPClient) SetMessengerProfile(ctx context.Context, token, dmBase string, req MessengerProfileRequest) error {
	if len(req.IceBreakers) == 0 && len(req.PersistentMenu) == 0 {
		return errs.InvalidArgument("messenger_profile", "at least one of ice_breakers or persistent_menu is required")
	}

	tok := strings.TrimSpace(token)
	if tok == "" {
		tok = c.token
	}
	seg := strings.TrimSpace(dmBase)
	if seg == "" {
		seg = c.userSegment()
	}

	payload := messengerProfilePayload{
		Platform: "instagram",
	}
	if len(req.IceBreakers) > 0 {
		payload.IceBreakers = []messengerProfileIceBreakersGroup{
			{
				CallToActions: req.IceBreakers,
				Locale:        "default",
			},
		}
	}
	if len(req.PersistentMenu) > 0 {
		payload.PersistentMenu = []messengerProfileMenuGroup{
			{
				Locale:        "default",
				CallToActions: req.PersistentMenu,
			},
		}
	}

	q := url.Values{}
	q.Set("platform", "instagram")

	var resp struct {
		Result string `json:"result"`
	}
	if err := c.graph.PostJSON(ctx, seg+"/messenger_profile", tok, q, payload, &resp); err != nil {
		return mapIGDMError(err, c.messagingScopeName())
	}
	return nil
}

// DeleteMessengerProfile clears one or more Instagram DM messenger profile fields
// ("ice_breakers", "persistent_menu") via DELETE /{v}/{dmBase}/messenger_profile?platform=instagram (STORY-30-01).
// If token is empty, the client's bound token is used.
func (c *HTTPClient) DeleteMessengerProfile(ctx context.Context, token, dmBase string, fields []string) error {
	if len(fields) == 0 {
		return errs.InvalidArgument("clear", "at least one field to delete is required")
	}
	cleanFields := make([]string, 0, len(fields))
	for _, f := range fields {
		trimmed := strings.TrimSpace(f)
		if trimmed != "ice_breakers" && trimmed != "persistent_menu" {
			return errs.InvalidArgument("clear", "unsupported messenger_profile field: "+trimmed)
		}
		cleanFields = append(cleanFields, trimmed)
	}

	fieldsJSON, err := json.Marshal(cleanFields)
	if err != nil {
		return errs.New(errs.CodeInternal, "marshal messenger_profile fields: "+err.Error())
	}

	tok := strings.TrimSpace(token)
	if tok == "" {
		tok = c.token
	}
	seg := strings.TrimSpace(dmBase)
	if seg == "" {
		seg = c.userSegment()
	}

	q := url.Values{}
	q.Set("platform", "instagram")
	q.Set("fields", string(fieldsJSON))

	var resp struct {
		Result string `json:"result"`
	}
	if err := c.graph.Delete(ctx, seg+"/messenger_profile", tok, q, &resp); err != nil {
		return mapIGDMError(err, c.messagingScopeName())
	}
	return nil
}

type richDMQuickReplyWire struct {
	ContentType string `json:"content_type"`
	Title       string `json:"title"`
	Payload     string `json:"payload"`
}

type richDMReplyToWire struct {
	MID string `json:"mid"`
}

type richDMAttachmentPayloadWire struct {
	URL string `json:"url"`
}

type richDMAttachmentWire struct {
	Type    string                      `json:"type"`
	Payload richDMAttachmentPayloadWire `json:"payload"`
}

type richDMMessageWire struct {
	Text         string                 `json:"text,omitempty"`
	Attachment   *richDMAttachmentWire  `json:"attachment,omitempty"`
	QuickReplies []richDMQuickReplyWire `json:"quick_replies,omitempty"`
}

type richDMMessagePayload struct {
	Recipient     dmSendRecipient    `json:"recipient"`
	MessagingType string             `json:"messaging_type"`
	Tag           string             `json:"tag,omitempty"`
	ReplyTo       *richDMReplyToWire `json:"reply_to,omitempty"`
	Message       richDMMessageWire  `json:"message"`
}

type richDMReactionPayloadWire struct {
	MessageID string `json:"message_id"`
	Reaction  string `json:"reaction,omitempty"`
}

type richDMReactionRequest struct {
	Recipient    dmSendRecipient           `json:"recipient"`
	SenderAction string                    `json:"sender_action"`
	Payload      richDMReactionPayloadWire `json:"payload"`
}

// SendRichDM sends a rich Instagram DM (quick replies, reply_to, reaction, and/or media attachment)
// via POST /{v}/{dmBase}/messages, paced by the per-account 2/s DMRateLimiter (STORY-30-01).
// If token is empty, the client's bound token is used.
func (c *HTTPClient) SendRichDM(ctx context.Context, token, dmBase string, req RichDMRequest) (DMMessageResult, error) {
	recip := strings.TrimSpace(req.RecipientIGSID)
	if recip == "" {
		return DMMessageResult{}, errs.InvalidArgument("recipient_igsid", "recipient_igsid is required")
	}
	cleanTag := strings.TrimSpace(req.Tag)
	if cleanTag != "" && cleanTag != "HUMAN_AGENT" {
		return DMMessageResult{}, errs.InvalidArgument("tag", "unsupported messaging tag")
	}
	hasText := strings.TrimSpace(req.Text) != ""
	if !hasText && req.MediaAttachment == nil && req.Reaction == nil {
		return DMMessageResult{}, errs.InvalidArgument("text", "DM text, media_attachment, or reaction is required")
	}

	tok := strings.TrimSpace(token)
	if tok == "" {
		tok = c.token
	}
	seg := strings.TrimSpace(dmBase)
	if seg == "" {
		seg = c.userSegment()
	}

	if err := c.dmLimiter.Wait(ctx, seg); err != nil {
		return DMMessageResult{}, err
	}

	var payload any
	if req.Reaction != nil {
		action := strings.TrimSpace(req.Reaction.Action)
		if action != "react" && action != "unreact" {
			return DMMessageResult{}, errs.InvalidArgument("reaction.action", "reaction action must be 'react' or 'unreact'")
		}
		mid := strings.TrimSpace(req.Reaction.MID)
		if mid == "" {
			return DMMessageResult{}, errs.InvalidArgument("reaction.mid", "reaction mid is required")
		}
		emoji := strings.TrimSpace(req.Reaction.Emoji)
		if action == "react" && emoji == "" {
			return DMMessageResult{}, errs.InvalidArgument("reaction.emoji", "reaction emoji is required when action is 'react'")
		}
		payload = richDMReactionRequest{
			Recipient:    dmSendRecipient{ID: recip},
			SenderAction: action,
			Payload: richDMReactionPayloadWire{
				MessageID: mid,
				Reaction:  emoji,
			},
		}
	} else {
		msg := richDMMessageWire{
			Text: req.Text,
		}
		if req.MediaAttachment != nil {
			attType := strings.TrimSpace(req.MediaAttachment.Type)
			attURL := strings.TrimSpace(req.MediaAttachment.URL)
			if attType != "image" && attType != "video" && attType != "audio" {
				return DMMessageResult{}, errs.InvalidArgument("media_attachment.type", "media_attachment type must be image, video, or audio")
			}
			if attURL == "" {
				return DMMessageResult{}, errs.InvalidArgument("media_attachment.url", "media_attachment url is required")
			}
			msg.Attachment = &richDMAttachmentWire{
				Type:    attType,
				Payload: richDMAttachmentPayloadWire{URL: attURL},
			}
		}
		if len(req.QuickReplies) > 0 {
			qrs := make([]richDMQuickReplyWire, 0, len(req.QuickReplies))
			for _, qr := range req.QuickReplies {
				qrs = append(qrs, richDMQuickReplyWire{
					ContentType: "text",
					Title:       qr.Title,
					Payload:     qr.Payload,
				})
			}
			msg.QuickReplies = qrs
		}
		mp := richDMMessagePayload{
			Recipient:     dmSendRecipient{ID: recip},
			MessagingType: "RESPONSE",
			Message:       msg,
		}
		if cleanTag == "HUMAN_AGENT" {
			mp.MessagingType = "MESSAGE_TAG"
			mp.Tag = "HUMAN_AGENT"
		}
		if mid := strings.TrimSpace(req.ReplyToMID); mid != "" {
			mp.ReplyTo = &richDMReplyToWire{MID: mid}
		}
		payload = mp
	}

	var resp DMMessageResult
	if err := c.graph.PostJSON(ctx, seg+"/messages", tok, nil, payload, &resp); err != nil {
		return DMMessageResult{}, mapIGDMError(err, c.messagingScopeName())
	}
	resp.MessageID = strings.TrimSpace(resp.MessageID)
	resp.RecipientID = strings.TrimSpace(resp.RecipientID)
	if req.Reaction == nil && resp.MessageID == "" {
		return DMMessageResult{}, errs.New(errs.CodeUpstreamError, "instagram rich dm send response missing message_id")
	}
	return resp, nil
}
