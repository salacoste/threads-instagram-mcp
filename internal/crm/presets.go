package crm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// Supported turnkey webhook payload presets (FR-322).
const (
	PresetGeneric      = "generic"
	PresetN8N          = "n8n"
	PresetMake         = "make"
	PresetHubSpot      = "hubspot"
	PresetGoogleSheets = "google_sheets"
)

// NormalizePreset validates and normalizes a webhook_emit preset name.
func NormalizePreset(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return PresetGeneric, nil
	}
	switch p {
	case PresetGeneric, PresetN8N, PresetMake, PresetHubSpot, PresetGoogleSheets:
		return p, nil
	default:
		return "", errs.InvalidArgument(
			"preset",
			fmt.Sprintf("unsupported webhook preset %q (allowed: generic, n8n, make, hubspot, google_sheets)", raw),
		)
	}
}

// WebhookEventInput contains the structured lead/flow attributes used to render a
// turnkey webhook JSON payload.
type WebhookEventInput struct {
	EventID       string
	OccurredAt    time.Time
	AccountID     string
	FlowID        string
	FlowVersion   int
	SessionID     string
	NodeID        string
	ContactID     string
	IGSID         string
	Username      string
	Email         string
	Tags          []string
	ConsentAt     string
	ConsentSource string
	CustomFields  map[string]string
}

// RenderWebhookPayload encodes in according to preset ("generic", "n8n", "make", "hubspot",
// or "google_sheets"). Returns canonical JSON bytes ready for AEAD sealing and HMAC signing.
func RenderWebhookPayload(preset string, in WebhookEventInput) ([]byte, error) {
	normPreset, err := NormalizePreset(preset)
	if err != nil {
		return nil, err
	}

	ts := in.OccurredAt.UTC()
	if ts.IsZero() {
		ts = time.Unix(0, 0).UTC()
	}
	tsStr := ts.Format(time.RFC3339)

	tags := make([]string, len(in.Tags))
	copy(tags, in.Tags)
	sort.Strings(tags)

	fields := make(map[string]string, len(in.CustomFields))
	for k, v := range in.CustomFields {
		fields[k] = v
	}

	var payload any
	switch normPreset {
	case PresetN8N:
		payload = map[string]any{
			"event_id":   in.EventID,
			"event_type": "crm.lead_captured",
			"timestamp":  tsStr,
			"source":     "threads-instagram-mcp",
			"account_id": in.AccountID,
			"flow": map[string]any{
				"id":         in.FlowID,
				"version":    in.FlowVersion,
				"session_id": in.SessionID,
				"node_id":    in.NodeID,
			},
			"contact": map[string]any{
				"id":             in.ContactID,
				"igsid":          in.IGSID,
				"username":       in.Username,
				"email":          in.Email,
				"tags":           tags,
				"consent_at":     in.ConsentAt,
				"consent_source": in.ConsentSource,
			},
			"fields": fields,
		}
	case PresetMake:
		payload = map[string]any{
			"event_id":       in.EventID,
			"occurred_at":    tsStr,
			"account_id":     in.AccountID,
			"flow_id":        in.FlowID,
			"flow_version":   in.FlowVersion,
			"session_id":     in.SessionID,
			"contact_id":     in.ContactID,
			"igsid":          in.IGSID,
			"username":       in.Username,
			"email":          in.Email,
			"tags":           tags,
			"consent_at":     in.ConsentAt,
			"consent_source": in.ConsentSource,
			"custom_fields":  fields,
		}
	case PresetHubSpot:
		props := map[string]any{
			"email":          in.Email,
			"ig_username":    in.Username,
			"ig_igsid":       in.IGSID,
			"hs_lead_status": "NEW",
			"lifecyclestage": "lead",
			"tim_flow_id":    in.FlowID,
			"tim_consent_at": in.ConsentAt,
			"tim_tags":       strings.Join(tags, ";"),
		}
		for k, v := range fields {
			if _, exists := props[k]; !exists {
				props[k] = v
			}
		}
		payload = map[string]any{
			"event_id":   in.EventID,
			"timestamp":  tsStr,
			"properties": props,
		}
	case PresetGoogleSheets:
		payload = map[string]any{
			"event_id": in.EventID,
			"columns": []string{
				"timestamp",
				"account_id",
				"flow_id",
				"contact_id",
				"igsid",
				"username",
				"email",
				"tags",
				"consent_at",
				"consent_source",
			},
			"spreadsheet_row": []string{
				tsStr,
				in.AccountID,
				in.FlowID,
				in.ContactID,
				in.IGSID,
				in.Username,
				in.Email,
				strings.Join(tags, ","),
				in.ConsentAt,
				in.ConsentSource,
			},
			"custom_fields": fields,
		}
	default: // PresetGeneric
		payload = map[string]any{
			"event_id":       in.EventID,
			"event_type":     "crm.flow_webhook",
			"timestamp":      tsStr,
			"account_id":     in.AccountID,
			"flow_id":        in.FlowID,
			"flow_version":   in.FlowVersion,
			"session_id":     in.SessionID,
			"node_id":        in.NodeID,
			"contact_id":     in.ContactID,
			"igsid":          in.IGSID,
			"username":       in.Username,
			"email":          in.Email,
			"tags":           tags,
			"consent_at":     in.ConsentAt,
			"consent_source": in.ConsentSource,
			"custom_fields":  fields,
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("crm: marshal webhook preset %q: %w", normPreset, err)
	}
	return raw, nil
}
