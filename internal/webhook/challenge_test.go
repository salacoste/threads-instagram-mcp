package webhook_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

// T-13-01-1
// FR-090 AC1
func TestChallenge_Responses(t *testing.T) {
	metrics, scrape := obs.NewPrometheus()
	h := webhook.NewChallengeHandlerWithMetrics(webhook.TokenSourceFunc(func(context.Context) (string, error) {
		return "vt_correct", nil
	}), metrics)

	cases := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantBody   string
		wantCT     string
	}{
		{
			name:       "ok_threads",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.verify_token=vt_correct&hub.challenge=1158201444",
			wantStatus: http.StatusOK,
			wantBody:   "1158201444",
			wantCT:     "text/plain; charset=utf-8",
		},
		{
			name:       "ok_instagram",
			method:     http.MethodGet,
			target:     "/webhooks/instagram?hub.mode=subscribe&hub.verify_token=vt_correct&hub.challenge=99887766",
			wantStatus: http.StatusOK,
			wantBody:   "99887766",
			wantCT:     "text/plain; charset=utf-8",
		},
		{
			name:       "wrong_token",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.verify_token=vt_wrong&hub.challenge=1158201444",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "empty_token",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.challenge=1158201444",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "mode_unsubscribe",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=unsubscribe&hub.verify_token=vt_correct&hub.challenge=1158201444",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "no_challenge",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.verify_token=vt_correct",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "html_challenge",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.verify_token=vt_correct&hub.challenge=%3Cscript%3Ex%3C/script%3E",
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "long_challenge_257",
			method:     http.MethodGet,
			target:     "/webhooks/threads?hub.mode=subscribe&hub.verify_token=vt_correct&hub.challenge=" + strings.Repeat("a", 257),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown_platform",
			method:     http.MethodGet,
			target:     "/webhooks/unknown?hub.mode=subscribe&hub.verify_token=vt_correct&hub.challenge=123",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "method_not_allowed",
			method:     http.MethodPost,
			target:     "/webhooks/threads",
			wantStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if rec.Body.String() != tc.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
			if tc.wantCT != "" {
				if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
					t.Errorf("Content-Type = %q, want %q", got, tc.wantCT)
				}
				if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
					t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
				}
			}
		})
	}

	// Verify bad_verify_token metric was incremented (3 forbidden cases).
	mrec := httptest.NewRecorder()
	scrape.ServeHTTP(mrec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if !strings.Contains(mrec.Body.String(), `tim_webhook_deliveries_total{platform="threads",result="bad_verify_token"} 3`) {
		t.Errorf("expected bad_verify_token metric count 3 in:\n%s", mrec.Body.String())
	}
}
