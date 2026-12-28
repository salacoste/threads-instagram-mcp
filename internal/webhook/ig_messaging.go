package webhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxDMSnippetRunes is the maximum number of runes stored as an inbox snippet for an inbound DM.
const MaxDMSnippetRunes = 200

// IGMessage is one inbound Instagram Direct Message parsed from an Instagram messaging webhook
// (STORY-20-04, FR-123 AC3). Text is untrusted user-supplied content and must never be logged.
type IGMessage struct {
	AccountIGID string
	SenderIGSID string
	MID         string
	Text        string
	At          time.Time
	Echo        bool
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
	Sender    *igMessagingParty   `json:"sender"`
	Recipient *igMessagingParty   `json:"recipient"`
	Timestamp int64               `json:"timestamp"`
	Message   *igMessagingMessage `json:"message"`
}

type igMessagingParty struct {
	ID string `json:"id"`
}

type igMessagingMessage struct {
	MID    string `json:"mid"`
	Text   string `json:"text"`
	IsEcho bool   `json:"is_echo"`
}

// ParseIGMessaging parses Meta's Instagram messaging webhook payload:
//
//	{object: "instagram", entry: [{id, time, messaging: [{sender, recipient, timestamp, message}]}]}
//
// Echo events (is_echo: true) and non-message items (reactions, reads, postbacks, or changes[]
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
			if item.Message == nil {
				continue
			}
			if item.Message.IsEcho {
				continue
			}
			mid := strings.TrimSpace(item.Message.MID)
			if mid == "" {
				continue
			}

			acctID := entryID
			if acctID == "" && item.Recipient != nil {
				acctID = strings.TrimSpace(item.Recipient.ID)
			}
			senderID := ""
			if item.Sender != nil {
				senderID = strings.TrimSpace(item.Sender.ID)
			}

			at := parseIGMessagingTime(item.Timestamp, entry.Time)
			out = append(out, IGMessage{
				AccountIGID: acctID,
				SenderIGSID: senderID,
				MID:         mid,
				Text:        item.Message.Text,
				At:          at,
				Echo:        false,
			})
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

// StripIGMessagingText removes entry[].messaging[].message.text from an Instagram webhook JSON
// payload so that when --enable-ig-dm is off, no DM message text is stored on disk (FR-123 AC3).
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
			msg, ok := item["message"].(map[string]any)
			if !ok {
				continue
			}
			if _, hasText := msg["text"]; hasText {
				delete(msg, "text")
				modified = true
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
