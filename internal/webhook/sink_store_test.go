package webhook_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func newTestScheduler(db *testkit.DB, clk *testkit.Clock) *jobs.Scheduler {
	s := jobs.New(db.DB, clk, nil, jobs.DefaultConfig())
	s.Register(jobs.KindWebhookProcess, func(context.Context, jobs.Record) jobs.Result {
		return jobs.Done()
	})
	s.Register(jobs.KindRetentionPrune, func(context.Context, jobs.Record) jobs.Result {
		return jobs.Done()
	})
	return s
}

func countTable(t *testing.T, db *testkit.DB, query string) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("count(%s): %v", query, err)
	}
	return n
}

// T-13-03-1
// FR-092 AC1
func TestWebhookEvents_DeliveryKeyUnique(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	sched := newTestScheduler(db, clk)
	sink := webhook.NewSink(db.DB, clk, sched, nil)

	body1 := []byte(`{"id":"1"}`)
	body2 := []byte(`{"id":"2"}`)

	t.Run("same_body_twice", func(t *testing.T) {
		v := webhook.Verified{Platform: webhook.PlatformThreads, Body: body1, ReceivedAt: testkit.T0}
		if err := sink.Accept(ctx, v); err != nil {
			t.Fatalf("first Accept: %v", err)
		}
		if err := sink.Accept(ctx, v); err != nil {
			t.Fatalf("second Accept: %v", err)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 1 {
			t.Errorf("webhook_events count = %d, want 1", n)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM jobs WHERE kind = 'webhook_process'`); n != 1 {
			t.Errorf("jobs count = %d, want 1", n)
		}
	})

	t.Run("two_bodies", func(t *testing.T) {
		v2 := webhook.Verified{Platform: webhook.PlatformThreads, Body: body2, ReceivedAt: testkit.T0}
		if err := sink.Accept(ctx, v2); err != nil {
			t.Fatalf("Accept body2: %v", err)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 2 {
			t.Errorf("webhook_events count = %d, want 2", n)
		}
		if n := countTable(t, db, `SELECT COUNT(*) FROM jobs WHERE kind = 'webhook_process'`); n != 2 {
			t.Errorf("jobs count = %d, want 2", n)
		}
	})
}

// T-13-03-2
// FR-092 AC1
func TestWebhookEvents_AtomicWithJob(t *testing.T) {
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	sched := newTestScheduler(db, clk)
	sink := webhook.NewSink(db.DB, clk, sched, nil)
	secret := []byte(metafake.TestAppSecret)

	h := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			return secret, nil
		}),
		Sink:  sink,
		Clock: clk,
	})

	body := []byte(`{"event":"retry_test"}`)
	sig := signBody(secret, body)

	db.FailNextCommit()
	req1 := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(body))
	req1.Header.Set("X-Hub-Signature-256", sig)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusInternalServerError {
		t.Fatalf("first status = %d, want 500", rec1.Code)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 0 {
		t.Errorf("webhook_events after failed commit = %d, want 0", n)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM jobs`); n != 0 {
		t.Errorf("jobs after failed commit = %d, want 0", n)
	}

	// Retry succeeds with one row and one job.
	req2 := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(body))
	req2.Header.Set("X-Hub-Signature-256", sig)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("retry status = %d, want 200", rec2.Code)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM webhook_events`); n != 1 {
		t.Errorf("webhook_events after retry = %d, want 1", n)
	}
	if n := countTable(t, db, `SELECT COUNT(*) FROM jobs WHERE kind = 'webhook_process'`); n != 1 {
		t.Errorf("jobs after retry = %d, want 1", n)
	}
}

// T-13-03-6
// FR-092 AC1
func TestWebhookEvents_DeliveryMetrics(t *testing.T) {
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	sched := newTestScheduler(db, clk)
	metrics, scrape := obs.NewPrometheus()
	sink := webhook.NewSink(db.DB, clk, sched, metrics)
	secret := []byte(metafake.TestAppSecret)

	h := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			return secret, nil
		}),
		Sink:    sink,
		Clock:   clk,
		Metrics: metrics,
	})

	body := []byte(`{"metrics":true}`)
	sig := signBody(secret, body)

	// 1. Accepted
	req1 := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(body))
	req1.Header.Set("X-Hub-Signature-256", sig)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("req1 status = %d, want 200", rec1.Code)
	}

	// 2. Duplicate
	req2 := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(body))
	req2.Header.Set("X-Hub-Signature-256", sig)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("req2 status = %d, want 200", rec2.Code)
	}

	// 3. Bad signature
	req3 := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(body))
	req3.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("req3 status = %d, want 401", rec3.Code)
	}

	mrec := httptest.NewRecorder()
	scrape.ServeHTTP(mrec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	out := mrec.Body.String()
	for _, want := range []string{
		`tim_webhook_deliveries_total{platform="threads",result="accepted"} 1`,
		`tim_webhook_deliveries_total{platform="threads",result="duplicate"} 1`,
		`tim_webhook_deliveries_total{platform="threads",result="bad_signature"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics output missing %q:\n%s", want, out)
		}
	}
}
