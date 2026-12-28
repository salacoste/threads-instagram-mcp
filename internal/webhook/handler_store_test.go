package webhook_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

// T-13-02-3
// FR-091 AC1
func TestWebhookHandler_InvalidSignatureAudited(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	alog := audit.NewLog(db.DB, audit.WithClock(clk))
	secret := []byte("s3cr3t")

	h := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			return secret, nil
		}),
		Sink: webhook.SinkFunc(func(context.Context, webhook.Verified) error {
			t.Fatal("sink must not be called on invalid signature")
			return nil
		}),
		Audit: alog,
		Clock: clk,
	})

	cases := []struct {
		name       string
		body       string
		header     string
		wantReason string
	}{
		{name: "missing", body: `{"broken":`, header: "", wantReason: "missing"},
		{name: "malformed", body: `{"x":1}`, header: "sha1=abc", wantReason: "malformed"},
		{name: "mismatch", body: `{"x":1}`, header: signBody(secret, []byte(`{"x":2}`)), wantReason: "mismatch"},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewBufferString(tc.body))
			if tc.header != "" {
				req.Header.Set("X-Hub-Signature-256", tc.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want empty", rec.Body.String())
			}

			res, err := audit.Query(ctx, db.DB, audit.QueryFilter{Action: audit.ActWebhookSigRejected})
			if err != nil {
				t.Fatalf("audit.Query: %v", err)
			}
			if len(res.Items) != i+1 {
				t.Fatalf("audit count = %d, want %d", len(res.Items), i+1)
			}
			// audit.Query returns newest first (seq DESC).
			gotReason, _ := res.Items[0].Detail["reason"].(string)
			if gotReason != tc.wantReason {
				t.Errorf("audit detail.reason = %q, want %q", gotReason, tc.wantReason)
			}
		})
	}
}

// T-13-02-4
// FR-091 AC1
func TestWebhookHandler_ValidSignatureReachesSink(t *testing.T) {
	secret := []byte("s3cr3t")
	clk := testkit.FixedClock(testkit.T0)

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{name: "valid_json", body: []byte(`{"x":1}`)},
		{name: "invalid_json_signed", body: []byte(`{"broken":`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got webhook.Verified
			called := false
			h := webhook.NewPostHandler(webhook.PostDeps{
				Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
					return secret, nil
				}),
				Sink: webhook.SinkFunc(func(_ context.Context, v webhook.Verified) error {
					called = true
					got = v
					return nil
				}),
				Clock: clk,
			})

			req := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(tc.body))
			req.Header.Set("X-Hub-Signature-256", signBody(secret, tc.body))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if !called {
				t.Fatal("sink was not called")
			}
			if !bytes.Equal(got.Body, tc.body) {
				t.Errorf("sink body = %q, want %q", got.Body, tc.body)
			}
			if got.Platform != webhook.PlatformThreads {
				t.Errorf("sink platform = %q, want threads", got.Platform)
			}
		})
	}
}

// T-13-02-5
// FR-091 AC1
func TestWebhookHandler_BodyTooLarge(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	alog := audit.NewLog(db.DB, audit.WithClock(clk))
	secret := []byte("s3cr3t")

	h := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(context.Context, webhook.Platform) ([]byte, error) {
			return secret, nil
		}),
		Sink: webhook.SinkFunc(func(context.Context, webhook.Verified) error {
			t.Fatal("sink must not be called on 413")
			return nil
		}),
		Audit: alog,
		Clock: clk,
	})

	oversized := bytes.Repeat([]byte("a"), int(webhook.MaxBodyBytes)+1)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/threads", bytes.NewReader(oversized))
	req.Header.Set("X-Hub-Signature-256", signBody(secret, oversized))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}

	res, err := audit.Query(ctx, db.DB, audit.QueryFilter{})
	if err != nil {
		t.Fatalf("audit.Query: %v", err)
	}
	if len(res.Items) != 0 {
		t.Errorf("audit entries = %d, want 0 on 413", len(res.Items))
	}
}
