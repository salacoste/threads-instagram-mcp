package webhook

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
)

// InboxEvent is one normalized event parsed from a Threads webhook payload.
// Text and Username are untrusted strings supplied by Meta.
type InboxEvent struct {
	TargetID     string     // target_id (Threads envelope) or entry[].id (legacy envelope)
	OwnerID      string     // root_post.owner_id when present
	RootUsername string     // root_post.username when present
	Kind         inbox.Kind
	RefID        string
	At           time.Time
	Text         string // untrusted
	Username     string // untrusted
}

type threadsEnvelope struct {
	AppID          string             `json:"app_id"`
	Topic          string             `json:"topic"`
	TargetID       string             `json:"target_id"`
	Time           int64              `json:"time"`
	SubscriptionID string             `json:"subscription_id"`
	HasUIDField    bool               `json:"has_uid_field"`
	Values         *threadsValues     `json:"values"`
	Object         string             `json:"object"`
	Entry          []legacyEntry      `json:"entry"`
	HasEntry       json.RawMessage    `json:"-"`
}

type threadsValues struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
}

type legacyEntry struct {
	ID      string         `json:"id"`
	Time    int64          `json:"time"`
	Changes []legacyChange `json:"changes"`
}

type legacyChange struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
}

type threadsValue struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Text      string    `json:"text"`
	Timestamp string    `json:"timestamp"`
	DeletedAt string    `json:"deleted_at"`
	RootPost  *rootPost `json:"root_post"`
}

type rootPost struct {
	ID       string `json:"id"`
	OwnerID  string `json:"owner_id"`
	Username string `json:"username"`
}

// ParseThreads parses Meta's Threads webhook envelope:
//
//	{app_id, topic, target_id, time, subscription_id, has_uid_field, values:{value, field}}
//
// and also gracefully handles Meta's entry[].changes[] envelope if encountered.
// Supported fields: replies -> reply, mentions -> mention, publish -> publish, delete -> delete.
// Unknown fields are ignored without error. Malformed JSON or an envelope missing both
// values and entry returns an error.
func ParseThreads(rawBody []byte) ([]InboxEvent, error) {
	if len(rawBody) == 0 {
		return nil, errors.New("webhook: empty payload")
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &rawMap); err != nil {
		return nil, fmt.Errorf("webhook: invalid json: %w", err)
	}
	if len(rawMap) == 0 {
		return nil, errors.New("webhook: empty json object")
	}

	var env threadsEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return nil, fmt.Errorf("webhook: decode envelope: %w", err)
	}

	// Primary format: Meta's real Threads webhook envelope with top-level "values".
	if env.Values != nil {
		ev, ok, err := parseChange(env.TargetID, env.Time, env.Values.Field, env.Values.Value)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		return []InboxEvent{ev}, nil
	}

	// Fallback format: Meta's entry[].changes[] envelope.
	if _, hasEntry := rawMap["entry"]; hasEntry {
		if env.Entry == nil {
			return nil, errors.New("webhook: entry must be an array")
		}
		var out []InboxEvent
		for _, entry := range env.Entry {
			for _, ch := range entry.Changes {
				ev, ok, err := parseChange(entry.ID, entry.Time, ch.Field, ch.Value)
				if err != nil {
					return nil, err
				}
				if ok {
					out = append(out, ev)
				}
			}
		}
		return out, nil
	}

	return nil, errors.New("webhook: envelope missing values and entry")
}

func mapThreadsField(field string) (inbox.Kind, bool) {
	switch field {
	case "replies":
		return inbox.KindReply, true
	case "mentions":
		return inbox.KindMention, true
	case "publish":
		return inbox.KindPublish, true
	case "delete":
		return inbox.KindDelete, true
	default:
		return "", false
	}
}

func parseChange(targetID string, envTime int64, field string, rawVal json.RawMessage) (InboxEvent, bool, error) {
	kind, ok := mapThreadsField(field)
	if !ok {
		slog.Debug("webhook_field_ignored", "field", field)
		return InboxEvent{}, false, nil
	}
	if len(rawVal) == 0 {
		return InboxEvent{}, false, fmt.Errorf("webhook: missing value for field %q", field)
	}
	var val threadsValue
	if err := json.Unmarshal(rawVal, &val); err != nil {
		return InboxEvent{}, false, fmt.Errorf("webhook: decode value for field %q: %w", field, err)
	}
	refID := strings.TrimSpace(val.ID)
	if refID == "" {
		return InboxEvent{}, false, fmt.Errorf("webhook: missing value.id for field %q", field)
	}

	at := parseEventTime(val.Timestamp, val.DeletedAt, envTime)
	var ownerID, rootUser string
	if val.RootPost != nil {
		ownerID = strings.TrimSpace(val.RootPost.OwnerID)
		rootUser = strings.TrimSpace(val.RootPost.Username)
	}

	return InboxEvent{
		TargetID:     strings.TrimSpace(targetID),
		OwnerID:      ownerID,
		RootUsername: rootUser,
		Kind:         kind,
		RefID:        refID,
		At:           at,
		Text:         val.Text,
		Username:     val.Username,
	}, true, nil
}

var eventTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05+0000",
}

func parseEventTime(ts, deletedAt string, fallbackUnix int64) time.Time {
	for _, candidate := range []string{strings.TrimSpace(ts), strings.TrimSpace(deletedAt)} {
		if candidate == "" {
			continue
		}
		for _, layout := range eventTimeLayouts {
			if t, err := time.Parse(layout, candidate); err == nil {
				return t.UTC()
			}
		}
	}
	if fallbackUnix > 0 {
		return time.Unix(fallbackUnix, 0).UTC()
	}
	return time.Time{}
}
