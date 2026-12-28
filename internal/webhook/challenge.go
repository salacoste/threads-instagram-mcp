package webhook

import (
	"context"
	"crypto/subtle"
	"net/http"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

const maxChallengeBytes = 256

// TokenSource returns the configured Meta webhook verify token.
type TokenSource interface {
	VerifyToken(ctx context.Context) (string, error)
}

// TokenSourceFunc adapts a function to TokenSource.
type TokenSourceFunc func(ctx context.Context) (string, error)

// VerifyToken implements TokenSource.
func (f TokenSourceFunc) VerifyToken(ctx context.Context) (string, error) {
	return f(ctx)
}

// NewChallengeHandler handles Meta webhook subscription verification (GET /webhooks/{platform}).
// It checks hub.mode=subscribe and constant-time equality of hub.verify_token, then echoes
// hub.challenge as text/plain; charset=utf-8 with X-Content-Type-Options: nosniff.
func NewChallengeHandler(ts TokenSource) http.Handler {
	return NewChallengeHandlerWithMetrics(ts, nil)
}

// NewChallengeHandlerWithMetrics is like NewChallengeHandler and records bad_verify_token metrics.
func NewChallengeHandlerWithMetrics(ts TokenSource, metrics obs.Metrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		platform, ok := ParsePlatform(r)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		q := r.URL.Query()
		mode := q.Get("hub.mode")
		token := q.Get("hub.verify_token")

		expected := ""
		if ts != nil {
			var err error
			expected, err = ts.VerifyToken(r.Context())
			if err != nil {
				expected = ""
			}
		}

		if mode != "subscribe" || expected == "" || token == "" ||
			subtle.ConstantTimeCompare([]byte(token), []byte(expected)) != 1 {
			if metrics != nil {
				metrics.WebhookDelivery(string(platform), "bad_verify_token")
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}

		challenge := q.Get("hub.challenge")
		if !validChallenge(challenge) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(challenge)) // #nosec G705 -- text/plain + nosniff; challenge validated by validChallenge
	})
}

func validChallenge(s string) bool {
	if len(s) == 0 || len(s) > maxChallengeBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		// Reject control characters, non-ASCII, and HTML/script metacharacters.
		if c < 0x20 || c > 0x7e {
			return false
		}
		switch c {
		case '<', '>', '&', '"', '\'':
			return false
		}
	}
	return true
}
