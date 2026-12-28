package obs_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

// T-11-10-2
// NFR-OBS-2
func TestMetrics_AuthAndModeGating(t *testing.T) {
	m, h := obs.NewPrometheus()
	m.OperationPhase("post", "PUBLISHED")
	m.GateDecision("mrtr", "approved")
	m.QuotaRemaining("threads", "post", 240)
	m.ReconcileRun("published")
	m.WebhookDelivery("threads", "accepted")
	m.HTTPRequest("/mcp", http.StatusOK)
	m.ToolCall("threads_post", "ok", 0.12)
	m.AuthEvent("token", "ok")

	cases := []struct {
		name       string
		mode       string
		token      string
		authHeader string
		wantStatus int
	}{
		{
			name:       "remote_good_token",
			mode:       "remote",
			token:      "metrics-secret-1",
			authHeader: "Bearer metrics-secret-1",
			wantStatus: http.StatusOK,
		},
		{
			name:       "remote_wrong_token",
			mode:       "remote",
			token:      "metrics-secret-1",
			authHeader: "Bearer wrong-token",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "remote_no_header",
			mode:       "remote",
			token:      "metrics-secret-1",
			authHeader: "",
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "remote_token_unset",
			mode:       "remote",
			token:      "",
			authHeader: "Bearer anything",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "local",
			mode:       "local",
			token:      "metrics-secret-1",
			authHeader: "Bearer metrics-secret-1",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "daemon",
			mode:       "daemon",
			token:      "metrics-secret-1",
			authHeader: "Bearer metrics-secret-1",
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guarded := obs.MetricsHandler(tc.mode, tc.token, h)
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			guarded.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus == http.StatusOK {
				ct := rec.Header().Get("Content-Type")
				if !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
					t.Errorf("Content-Type = %q, want prefix text/plain; version=0.0.4", ct)
				}
				body := rec.Body.String()
				for _, want := range []string{
					"# TYPE tim_operations_total counter",
					`tim_operations_total{kind="post",phase="PUBLISHED"} 1`,
					"# TYPE tim_gate_decisions_total counter",
					`tim_gate_decisions_total{channel="mrtr",decision="approved"} 1`,
					"# TYPE tim_quota_remaining gauge",
					`tim_quota_remaining{platform="threads",bucket="post"} 240`,
					"# TYPE tim_reconcile_runs_total counter",
					`tim_reconcile_runs_total{result="published"} 1`,
					"# TYPE tim_webhook_deliveries_total counter",
					`tim_webhook_deliveries_total{platform="threads",result="accepted"} 1`,
					"# TYPE tim_http_requests_total counter",
					`tim_http_requests_total{route="/mcp",code="200"} 1`,
					"# TYPE tim_mcp_tool_calls_total counter",
					`tim_mcp_tool_calls_total{tool="threads_post",outcome="ok"} 1`,
					"# TYPE tim_mcp_tool_duration_seconds histogram",
					`tim_mcp_tool_duration_seconds_count{tool="threads_post"} 1`,
					"# TYPE tim_auth_events_total counter",
					`tim_auth_events_total{event="token",result="ok"} 1`,
				} {
					if !strings.Contains(body, want) {
						t.Errorf("metrics output missing %q\nfull output:\n%s", want, body)
					}
				}
			}
		})
	}
}

// T-11-10-3
// NFR-OBS-2
func TestMetrics_LabelAllowlist(t *testing.T) {
	wantLabels := map[string][]string{
		"tim_auth_events_total":         {"event", "result"},
		"tim_gate_decisions_total":      {"channel", "decision"},
		"tim_http_requests_total":       {"route", "code"},
		"tim_mcp_tool_calls_total":      {"tool", "outcome"},
		"tim_mcp_tool_duration_seconds": {"tool"},
		"tim_operations_total":          {"kind", "phase"},
		"tim_quota_remaining":           {"platform", "bucket"},
		"tim_reconcile_runs_total":      {"result"},
		"tim_webhook_deliveries_total":  {"platform", "result"},
	}
	forbidden := []string{"principal_id", "account_id", "op_id", "handle", "token", "secret"}

	specs := obs.MetricFamilySpecs()
	if len(specs) != len(wantLabels) {
		t.Fatalf("MetricFamilySpecs len = %d, want %d", len(specs), len(wantLabels))
	}

	for _, spec := range specs {
		want, ok := wantLabels[spec.Name]
		if !ok {
			t.Errorf("unexpected metric family %q", spec.Name)
			continue
		}
		if !slices.Equal(spec.Labels, want) {
			t.Errorf("metric %q labels = %v, want %v", spec.Name, spec.Labels, want)
		}
		for _, lbl := range spec.Labels {
			if slices.Contains(forbidden, lbl) {
				t.Errorf("metric %q uses forbidden high-cardinality/sensitive label %q", spec.Name, lbl)
			}
		}
	}
}

func TestMetrics_NopAndConcurrency(t *testing.T) {
	nop := obs.NopMetrics()
	nop.OperationPhase("post", "PUBLISHED")
	nop.GateDecision("mrtr", "approved")
	nop.QuotaRemaining("threads", "post", 10)
	nop.ReconcileRun("published")
	nop.WebhookDelivery("threads", "accepted")
	nop.HTTPRequest("/mcp", 200)
	nop.ToolCall("threads_me", "ok", 0.01)
	nop.AuthEvent("login", "ok")

	rec := httptest.NewRecorder()
	nop.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("NopMetrics().Handler() status = %d, want 404", rec.Code)
	}

	m, _ := obs.NewPrometheus()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				m.OperationPhase("post", "PUBLISHED")
				m.ToolCall("threads_me", "ok", 0.02)
				m.QuotaRemaining("threads", "post", float64(j))
			}
		}()
	}
	wg.Wait()

	rec = httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `tim_operations_total{kind="post",phase="PUBLISHED"} 200`) {
		t.Fatalf("unexpected counter value:\n%s", rec.Body.String())
	}
}
