package webhook

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

// Verified is a raw webhook payload whose X-Hub-Signature-256 has been verified.
type Verified struct {
	Platform   Platform
	Body       []byte
	ReceivedAt time.Time
}

// Sink persists verified webhook payloads for asynchronous processing.
type Sink interface {
	Accept(ctx context.Context, v Verified) error
}

// SinkFunc adapts a function to Sink.
type SinkFunc func(ctx context.Context, v Verified) error

// Accept implements Sink.
func (f SinkFunc) Accept(ctx context.Context, v Verified) error {
	return f(ctx, v)
}

// SecretSource supplies the Meta App secret used to verify webhook signatures for a platform.
type SecretSource interface {
	AppSecret(ctx context.Context, p Platform) ([]byte, error)
}

// SecretSourceFunc adapts a function to SecretSource.
type SecretSourceFunc func(ctx context.Context, p Platform) ([]byte, error)

// AppSecret implements SecretSource.
func (f SecretSourceFunc) AppSecret(ctx context.Context, p Platform) ([]byte, error) {
	return f(ctx, p)
}

// PostDeps configures NewPostHandler.
type PostDeps struct {
	Secrets SecretSource
	Sink    Sink
	Audit   *audit.Log
	Clock   clock.Clock
	Metrics obs.Metrics
}

// NewPostHandler handles POST /webhooks/{platform}:
//  1. Enforces MaxBodyBytes (1 MiB -> 413 Request Entity Too Large, no audit).
//  2. Verifies X-Hub-Signature-256 on exact raw bytes (401 + audit.ActWebhookSigRejected on failure).
//  3. Passes verified raw bytes to Sink without parsing JSON (200 OK or 500 on sink error).
func NewPostHandler(deps PostDeps) http.Handler {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		platform, ok := ParsePlatform(r)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		if deps.Secrets == nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		secret, err := deps.Secrets.AppSecret(r.Context(), platform)
		if err != nil || len(secret) == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		now := clk.Now().UTC()
		sigOK, reason := VerifySignatureReason(rawBody, r.Header.Get("X-Hub-Signature-256"), secret)
		if !sigOK {
			if deps.Metrics != nil {
				deps.Metrics.WebhookDelivery(string(platform), "bad_signature")
			}
			if deps.Audit != nil {
				_, _ = deps.Audit.Append(r.Context(), audit.Entry{
					At:     now,
					Actor:  "webhook",
					Action: audit.ActWebhookSigRejected,
					Target: string(platform),
					Detail: map[string]any{
						"platform":    string(platform),
						"reason":      reason,
						"body_sha256": DeliveryKey(rawBody),
						"body_len":    len(rawBody),
					},
				})
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if deps.Sink != nil {
			if err := deps.Sink.Accept(r.Context(), Verified{
				Platform:   platform,
				Body:       rawBody,
				ReceivedAt: now,
			}); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}

		w.WriteHeader(http.StatusOK)
	})
}
