package graph

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// RetryPolicy is a data-driven specification of safe-method retries (STORY-04-01).
type RetryPolicy struct {
	AllowedMethods []string
	MaxAttempts    int
	Backoffs       []time.Duration
	MaxDelay       time.Duration
	RetryOn5xx     bool
	RetryOnErr     bool
	RetryMetaCodes []int
}

// DefaultRetryPolicy retries GET requests up to 3 total attempts with 1s then 2s backoff,
// honoring Retry-After / x-app-usage capped at 30s. Non-GET requests are never retried.
var DefaultRetryPolicy = RetryPolicy{
	AllowedMethods: []string{http.MethodGet},
	MaxAttempts:    3,
	Backoffs:       []time.Duration{1 * time.Second, 2 * time.Second},
	MaxDelay:       30 * time.Second,
	RetryOn5xx:     true,
	RetryOnErr:     true,
	RetryMetaCodes: []int{4, 17, 32, 613},
}

func (p RetryPolicy) attemptsFor(method string) int {
	if !slices.Contains(p.AllowedMethods, strings.ToUpper(method)) {
		return 1
	}
	if p.MaxAttempts < 1 {
		return 1
	}
	return p.MaxAttempts
}

func (p RetryPolicy) shouldRetryResponse(status int, classified *errs.Error) bool {
	if p.RetryOn5xx && status >= 500 && status <= 599 {
		return true
	}
	if classified != nil && classified.Upstream != nil && slices.Contains(p.RetryMetaCodes, classified.Upstream.Code) {
		return true
	}
	return false
}

func (p RetryPolicy) delay(attempt int, hdr http.Header, now time.Time) time.Duration {
	if d, ok := parseRetryAfterHeader(hdr, now); ok {
		return p.capDelay(d)
	}
	if len(p.Backoffs) == 0 {
		return 0
	}
	idx := attempt
	if idx >= len(p.Backoffs) {
		idx = len(p.Backoffs) - 1
	}
	return p.capDelay(p.Backoffs[idx])
}

func (p RetryPolicy) capDelay(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if p.MaxDelay > 0 && d > p.MaxDelay {
		return p.MaxDelay
	}
	return d
}

// parseRetryAfterHeader extracts a retry duration from Retry-After or x-app-usage headers.
func parseRetryAfterHeader(hdr http.Header, now time.Time) (time.Duration, bool) {
	if hdr == nil {
		return 0, false
	}
	if raw := strings.TrimSpace(hdr.Get("Retry-After")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second, true
		}
		if t, err := http.ParseTime(raw); err == nil {
			if d := t.Sub(now); d > 0 {
				return d, true
			}
		}
	}
	if raw := strings.TrimSpace(hdr.Get("x-app-usage")); raw != "" {
		var usage struct {
			EstimatedTimeToRegainAccess int `json:"estimated_time_to_regain_access"`
		}
		if err := json.Unmarshal([]byte(raw), &usage); err == nil && usage.EstimatedTimeToRegainAccess > 0 {
			return time.Duration(usage.EstimatedTimeToRegainAccess) * time.Minute, true
		}
	}
	return 0, false
}
