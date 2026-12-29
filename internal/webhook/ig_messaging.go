package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// MaxDMSnippetRunes is the maximum number of runes stored as an inbox snippet for an inbound DM.
const MaxDMSnippetRunes = 200

// IGMessage is one inbound Instagram Direct Message parsed from an Instagram messaging webhook
// (STORY-20-04, FR-123 AC3; extended in Wave 11 FR-318 for quick replies and postbacks).
// Text, QuickReplyPayload, and PostbackPayload are untrusted user-supplied content and must never be logged.
type IGMessage struct {
	AccountIGID       string
	SenderIGSID       string
	MID               string
	Text              string
	QuickReplyPayload string
	PostbackPayload   string
	IsPostback        bool
	At                time.Time
	Echo              bool
}

type igMessagingEnvelope struct {
	Object string             `json:"object"`
	Entry  []igMessagingEntry `json:"entry"`
}

type igMessagingEntry struct {
	ID        string            `json:"id"`
	Time      int64             `json:"time"`
	Messaging []igMessagingItem `json:"messaging"`
}

type igMessagingItem struct {
	Sender    *igMessagingParty    `json:"sender"`
	Recipient *igMessagingParty    `json:"recipient"`
	Timestamp int64                `json:"timestamp"`
	Message   *igMessagingMessage  `json:"message"`
	Postback  *igMessagingPostback `json:"postback"`
}

type igMessagingParty struct {
	ID string `json:"id"`
}

type igMessagingQuickReply struct {
	Payload string `json:"payload"`
}

type igMessagingMessage struct {
	MID        string                 `json:"mid"`
	Text       string                 `json:"text"`
	IsEcho     bool                   `json:"is_echo"`
	QuickReply *igMessagingQuickReply `json:"quick_reply"`
}

type igMessagingPostback struct {
	MID     string `json:"mid"`
	Title   string `json:"title"`
	Payload string `json:"payload"`
}

// ParseIGMessaging parses Meta's Instagram messaging webhook payload:
//
//	{object: "instagram", entry: [{id, time, messaging: [{sender, recipient, timestamp, message|postback}]}]}
//
// Echo events (is_echo: true) and non-message/non-postback items (reactions, reads, or changes[]
// entries without messaging[]) are ignored without error.
func ParseIGMessaging(body []byte) ([]IGMessage, error) {
	if len(body) == 0 {
		return nil, errors.New("webhook: empty ig messaging payload")
	}

	var env igMessagingEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("webhook: invalid ig messaging json: %w", err)
	}
	if env.Object != "instagram" {
		return nil, nil
	}

	var out []IGMessage
	for _, entry := range env.Entry {
		entryID := strings.TrimSpace(entry.ID)
		for _, item := range entry.Messaging {
			acctID := entryID
			if acctID == "" && item.Recipient != nil {
				acctID = strings.TrimSpace(item.Recipient.ID)
			}
			senderID := ""
			if item.Sender != nil {
				senderID = strings.TrimSpace(item.Sender.ID)
			}
			at := parseIGMessagingTime(item.Timestamp, entry.Time)

			if item.Message != nil {
				if item.Message.IsEcho {
					continue
				}
				mid := strings.TrimSpace(item.Message.MID)
				if mid == "" {
					continue
				}
				qrPayload := ""
				if item.Message.QuickReply != nil {
					qrPayload = strings.TrimSpace(item.Message.QuickReply.Payload)
				}
				out = append(out, IGMessage{
					AccountIGID:       acctID,
					SenderIGSID:       senderID,
					MID:               mid,
					Text:              item.Message.Text,
					QuickReplyPayload: qrPayload,
					IsPostback:        false,
					At:                at,
					Echo:              false,
				})
				continue
			}

			if item.Postback != nil {
				payload := strings.TrimSpace(item.Postback.Payload)
				mid := strings.TrimSpace(item.Postback.MID)
				if mid == "" && payload == "" {
					continue
				}
				if mid == "" {
					mid = fmt.Sprintf("postback:%s:%d", senderID, item.Timestamp)
				}
				out = append(out, IGMessage{
					AccountIGID:     acctID,
					SenderIGSID:     senderID,
					MID:             mid,
					Text:            item.Postback.Title,
					PostbackPayload: payload,
					IsPostback:      true,
					At:              at,
					Echo:            false,
				})
			}
		}
	}
	return out, nil
}

func parseIGMessagingTime(ts, fallbackSec int64) time.Time {
	switch {
	case ts > 1_000_000_000_000:
		return time.UnixMilli(ts).UTC()
	case ts > 0:
		return time.Unix(ts, 0).UTC()
	case fallbackSec > 0:
		return time.Unix(fallbackSec, 0).UTC()
	default:
		return time.Time{}
	}
}

// StripIGMessagingText removes entry[].messaging[].message.text,
// entry[].messaging[].message.quick_reply.payload, and entry[].messaging[].postback.{payload,title}
// from an Instagram webhook JSON payload so that when --enable-ig-dm is off, no DM message text
// or interactive payloads are stored on disk (FR-123 AC3, FR-318).
func StripIGMessagingText(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		return body
	}
	entries, ok := root["entry"].([]any)
	if !ok {
		return body
	}
	modified := false
	for _, rawEntry := range entries {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		messaging, ok := entry["messaging"].([]any)
		if !ok {
			continue
		}
		for _, rawItem := range messaging {
			item, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			if msg, ok := item["message"].(map[string]any); ok {
				if _, hasText := msg["text"]; hasText {
					delete(msg, "text")
					modified = true
				}
				if qr, ok := msg["quick_reply"].(map[string]any); ok {
					if _, hasPayload := qr["payload"]; hasPayload {
						delete(qr, "payload")
						modified = true
					}
				}
			}
			if pb, ok := item["postback"].(map[string]any); ok {
				if _, hasPayload := pb["payload"]; hasPayload {
					delete(pb, "payload")
					modified = true
				}
				if _, hasTitle := pb["title"]; hasTitle {
					delete(pb, "title")
					modified = true
				}
			}
		}
	}
	if !modified {
		return body
	}
	out, err := json.Marshal(root)
	if err != nil {
		return body
	}
	return out
}

func truncateSnippet(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// IGDMMessageSender holds locally persisted sender metadata for an Instagram DM message
// (STORY-24-05, FR-220 U41 fallback hydration).
type IGDMMessageSender struct {
	MID         string
	SenderIGSID string
	At          time.Time
}

// LookupIGDMSenders looks up locally stored DM sender metadata for accountID (and raw
// webhook_events messaging[] entries for accountMetaUserID) from inbox_items (kind='dm')
// and webhook_events (platform='instagram'). Results are keyed by message ID (MID).
func LookupIGDMSenders(ctx context.Context, db *store.DB, accountID, accountMetaUserID string, mids []string) (map[string]IGDMMessageSender, error) {
	if db == nil || db.SQL() == nil {
		return nil, nil
	}

	out := make(map[string]IGDMMessageSender)
	wantMIDs := make(map[string]struct{}, len(mids))
	for _, mid := range mids {
		if m := strings.TrimSpace(mid); m != "" {
			wantMIDs[m] = struct{}{}
		}
	}

	if acctID := strings.TrimSpace(accountID); acctID != "" {
		rows, err := db.SQL().QueryContext(ctx, `
SELECT ref_id, at, text_json
FROM inbox_items
WHERE account_id = ? AND kind = ?
ORDER BY at DESC, id DESC
LIMIT 200`, acctID, string(inbox.KindDM))
		if err != nil {
			return nil, fmt.Errorf("webhook: query ig dm inbox_items: %w", err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var (
				refID    string
				atStr    string
				textJSON string
			)
			if err := rows.Scan(&refID, &atStr, &textJSON); err != nil {
				return nil, fmt.Errorf("webhook: scan ig dm inbox_items: %w", err)
			}
			refID = strings.TrimSpace(refID)
			if refID == "" {
				continue
			}
			var tp inbox.TextPayload
			if strings.TrimSpace(textJSON) != "" {
				_ = json.Unmarshal([]byte(textJSON), &tp)
			}
			senderID := strings.TrimSpace(tp.Username)
			if senderID == "" {
				continue
			}
			at := parseStoredWebhookTime(atStr)
			out[refID] = IGDMMessageSender{
				MID:         refID,
				SenderIGSID: senderID,
				At:          at,
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("webhook: iterate ig dm inbox_items: %w", err)
		}
	}

	// Check whether all requested MIDs are already satisfied by inbox_items; if any are still
	// missing (or mids was empty), also scan recent raw instagram webhook_events messaging[] rows.
	missingAny := len(wantMIDs) == 0
	for mid := range wantMIDs {
		if _, ok := out[mid]; !ok {
			missingAny = true
			break
		}
	}
	if missingAny {
		whRows, err := db.SQL().QueryContext(ctx, `
SELECT payload_json
FROM webhook_events
WHERE platform = ? AND ignored_reason = ''
ORDER BY received_at DESC, id DESC
LIMIT 100`, string(PlatformInstagram))
		if err != nil {
			return out, fmt.Errorf("webhook: query ig dm webhook_events: %w", err)
		}
		defer func() { _ = whRows.Close() }()

		metaUID := strings.TrimSpace(accountMetaUserID)
		for whRows.Next() {
			var payloadJSON string
			if err := whRows.Scan(&payloadJSON); err != nil {
				return out, fmt.Errorf("webhook: scan ig dm webhook_events: %w", err)
			}
			msgs, err := ParseIGMessaging([]byte(payloadJSON))
			if err != nil {
				continue
			}
			for _, msg := range msgs {
				if metaUID != "" && msg.AccountIGID != "" && msg.AccountIGID != metaUID {
					continue
				}
				if msg.MID == "" || msg.SenderIGSID == "" {
					continue
				}
				if _, exists := out[msg.MID]; !exists {
					out[msg.MID] = IGDMMessageSender{
						MID:         msg.MID,
						SenderIGSID: msg.SenderIGSID,
						At:          msg.At,
					}
				}
			}
		}
		if err := whRows.Err(); err != nil {
			return out, fmt.Errorf("webhook: iterate ig dm webhook_events: %w", err)
		}
	}

	return out, nil
}

func parseStoredWebhookTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.000000000Z",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
