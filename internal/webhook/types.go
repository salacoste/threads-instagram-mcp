// Package webhook implements Meta webhook verification, HMAC-SHA256 validation,
// deduplicated raw persistence, async Threads event parsing, and retention pruning (EPIC-13).
package webhook

import (
	"net/http"
	"strings"
	"time"
)

// Platform identifies a supported Meta webhook platform route.
type Platform string

const (
	PlatformThreads   Platform = "threads"
	PlatformInstagram Platform = "instagram"
)

// MaxBodyBytes is the maximum allowed raw HTTP body size for webhook POST requests (1 MiB).
const MaxBodyBytes int64 = 1 << 20

// ActWebhookUnknownAccount is the audit action recorded when a webhook references an unknown account.
const ActWebhookUnknownAccount = "webhook_unknown_account"

const sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string {
	return t.UTC().Format(sortableTimeLayout)
}

// ParsePlatform resolves the webhook platform from an HTTP request path or PathValue("platform").
func ParsePlatform(r *http.Request) (Platform, bool) {
	if r == nil {
		return "", false
	}
	raw := strings.TrimSpace(r.PathValue("platform"))
	if raw == "" && r.URL != nil {
		p := strings.TrimPrefix(r.URL.Path, "/")
		parts := strings.Split(p, "/")
		// Accept "/webhooks/{platform}" or "/{platform}".
		if len(parts) == 2 && parts[0] == "webhooks" {
			raw = parts[1]
		} else if len(parts) == 1 {
			raw = parts[0]
		}
	}
	switch Platform(raw) {
	case PlatformThreads:
		return PlatformThreads, true
	case PlatformInstagram:
		return PlatformInstagram, true
	default:
		return "", false
	}
}
