package crm_test

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func tlsTestClient(srv *httptest.Server) *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return crm.NewOutboxHTTPClient(
		netguard.WithAllowCIDRs("127.0.0.1/32", "::1/128"),
		netguard.WithRootCAs(pool),
	)
}

func TestOutbox_SignedHTTPSDeliveryAndPresets(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	vault := secrets.NewVault(tdb.DB, env, clk)
	reg := obs.NewSecretRegistry()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env), crm.WithVault(vault), crm.WithSecretRegistry(reg))

	signingSecret := "whsec_super_secret_signing_key_2026"
	if err := vault.Put(ctx, "crm:wh:secret1", []byte(signingSecret)); err != nil {
		t.Fatalf("vault.Put: %v", err)
	}

	var (
		gotEventID string
		gotTS      string
		gotSig     string
		gotBody    []byte
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEventID = r.Header.Get(crm.HeaderEventID)
		gotTS = r.Header.Get(crm.HeaderTimestamp)
		gotSig = r.Header.Get(crm.HeaderSignature256)
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	payload, err := crm.RenderWebhookPayload(crm.PresetHubSpot, crm.WebhookEventInput{
		EventID:       "idem_hs_1",
		OccurredAt:    clk.Now(),
		AccountID:     "acct_1",
		FlowID:        "flw_1",
		ContactID:     "ctc_1",
		IGSID:         "igsid_1",
		Username:      "creator",
		Email:         "creator@example.com",
		Tags:          []string{"vip", "guide"},
		ConsentAt:     "2026-12-01T00:00:00Z",
		ConsentSource: "dm_flow",
	})
	if err != nil {
		t.Fatalf("RenderWebhookPayload: %v", err)
	}

	item, err := st.EnqueueOutbox(ctx, "p1", "acct_1", "ctc_1", "flw_1", "dms_1", crm.OutboxEnqueueInput{
		IdempotencyKey: "idem_hs_1",
		URL:            srv.URL + "/hook",
		Preset:         crm.PresetHubSpot,
		SecretVaultKey: "crm:wh:secret1",
		PayloadPlain:   payload,
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox: %v", err)
	}

	worker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:      st,
		Vault:      vault,
		HTTPClient: tlsTestClient(srv),
		Clock:      clk,
		Registry:   reg,
		OwnerID:    "worker_1",
		JitterFunc: func() float64 { return 0 },
	})

	stats, err := worker.ProcessOnce(ctx, 10)
	if err != nil {
		t.Fatalf("ProcessOnce: %v", err)
	}
	if stats.Claimed != 1 || stats.Delivered != 1 {
		t.Fatalf("stats = %+v, want Claimed=1 Delivered=1", stats)
	}

	if gotEventID != "idem_hs_1" {
		t.Errorf("X-TIM-Event-ID = %q, want idem_hs_1", gotEventID)
	}
	tsInt, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil || tsInt != clk.Now().Unix() {
		t.Errorf("X-TIM-Timestamp = %q, want %d", gotTS, clk.Now().Unix())
	}
	wantSig := crm.SignWebhookPayload([]byte(signingSecret), tsInt, gotBody)
	if gotSig != wantSig {
		t.Errorf("X-TIM-Signature-256 = %q, want %q", gotSig, wantSig)
	}
	// Secret must be registered in SecretRegistry so logs/errors redact it.
	if redacted := reg.RedactString("leak=" + signingSecret); strings.Contains(redacted, signingSecret) {
		t.Fatalf("signing secret was not registered in obs.SecretRegistry")
	}

	finalItem, err := st.GetOutboxItem(ctx, "p1", item.ID)
	if err != nil || finalItem.Status != crm.OutboxDelivered || finalItem.DeliveredAt == "" {
		t.Fatalf("finalItem = (%+v, %v), want delivered", finalItem, err)
	}
}

func TestOutbox_SSRFBlocked_HTTP_Loopback_Metadata_Redirect(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	// Zero-option production outbox client: blocks http://, 127.0.0.1, 169.254.169.254.
	strictWorker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:      st,
		HTTPClient: crm.NewOutboxHTTPClient(),
		Clock:      clk,
		OwnerID:    "worker_ssrf",
		JitterFunc: func() float64 { return 0 },
	})

	blockedURLs := []struct {
		key string
		url string
	}{
		{"ssrf_http", "http://hooks.example.com/in"},
		{"ssrf_loopback", "https://127.0.0.1:8443/in"},
		{"ssrf_metadata", "https://169.254.169.254/latest/meta-data/"},
	}

	for _, tc := range blockedURLs {
		item, err := st.EnqueueOutbox(ctx, "p1", "acct_1", "", "", "", crm.OutboxEnqueueInput{
			IdempotencyKey: tc.key,
			URL:            tc.url,
			Preset:         crm.PresetGeneric,
			PayloadPlain:   []byte(`{"test":true}`),
		})
		if err != nil {
			t.Fatalf("EnqueueOutbox(%s): %v", tc.key, err)
		}
		stats, err := strictWorker.ProcessOnce(ctx, 10)
		if err != nil || stats.DeadLetter != 1 {
			t.Fatalf("%s: stats = %+v, err = %v, want DeadLetter=1", tc.key, stats, err)
		}
		got, _ := st.GetOutboxItem(ctx, "p1", item.ID)
		if got.Status != crm.OutboxDeadLetter || !strings.HasPrefix(got.LastError, "url_blocked") {
			t.Fatalf("%s: item = %+v, want dead_letter with url_blocked", tc.key, got)
		}
	}

	// 302 redirect is blocked by MaxRedirects: 0 even on an allowed TLS host.
	redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/other", http.StatusFound)
	}))
	defer redirSrv.Close()

	redirWorker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:      st,
		HTTPClient: tlsTestClient(redirSrv),
		Clock:      clk,
		OwnerID:    "worker_redir",
		JitterFunc: func() float64 { return 0 },
	})
	redirItem, err := st.EnqueueOutbox(ctx, "p1", "acct_1", "", "", "", crm.OutboxEnqueueInput{
		IdempotencyKey: "ssrf_302",
		URL:            redirSrv.URL + "/redirect",
		Preset:         crm.PresetGeneric,
		PayloadPlain:   []byte(`{"test":true}`),
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(302): %v", err)
	}
	rStats, err := redirWorker.ProcessOnce(ctx, 10)
	if err != nil || rStats.DeadLetter != 1 {
		t.Fatalf("302 stats = %+v, err = %v, want DeadLetter=1", rStats, err)
	}
	gotRedir, _ := st.GetOutboxItem(ctx, "p1", redirItem.ID)
	if gotRedir.Status != crm.OutboxDeadLetter || !strings.Contains(gotRedir.LastError, "url_blocked") {
		t.Fatalf("302 item = %+v, want dead_letter url_blocked", gotRedir)
	}
}

func TestOutbox_BackoffRetry_4xxImmediateDLQ_ReplayAndReadOnly(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk))
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env), crm.WithAudit(auditLog))

	// Verify exact backoff progression: 15s, 30s, 60s, ..., capped at 1h.
	if got := crm.OutboxBackoff(1); got != 15*time.Second {
		t.Fatalf("backoff(1) = %v, want 15s", got)
	}
	if got := crm.OutboxBackoff(2); got != 30*time.Second {
		t.Fatalf("backoff(2) = %v, want 30s", got)
	}
	if got := crm.OutboxBackoff(20); got != time.Hour {
		t.Fatalf("backoff(20) = %v, want 1h cap", got)
	}

	var statusCode atomic.Int32
	statusCode.Store(http.StatusInternalServerError)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(statusCode.Load()))
	}))
	defer srv.Close()

	worker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:      st,
		HTTPClient: tlsTestClient(srv),
		Clock:      clk,
		OwnerID:    "worker_retry",
		JitterFunc: func() float64 { return 0 },
	})

	item5xx, err := st.EnqueueOutbox(ctx, "p1", "acct_1", "", "", "", crm.OutboxEnqueueInput{
		IdempotencyKey: "retry_5xx",
		URL:            srv.URL + "/5xx",
		Preset:         crm.PresetMake,
		PayloadPlain:   []byte(`{"k":"v"}`),
		MaxAttempts:    8,
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(5xx): %v", err)
	}

	// Exhaust all 8 attempts -> transitions to dead_letter on attempt 8.
	for attempt := 1; attempt <= 8; attempt++ {
		stats, err := worker.ProcessOnce(ctx, 10)
		if err != nil {
			t.Fatalf("attempt %d ProcessOnce: %v", attempt, err)
		}
		if attempt < 8 {
			if stats.Retried != 1 {
				t.Fatalf("attempt %d: stats = %+v, want Retried=1", attempt, stats)
			}
			clk.Advance(crm.OutboxBackoff(attempt) + time.Second)
		} else {
			if stats.DeadLetter != 1 {
				t.Fatalf("attempt 8: stats = %+v, want DeadLetter=1", stats)
			}
		}
	}

	dlq, err := st.ListDLQ(ctx, "p1", 10)
	if err != nil || len(dlq) != 1 || dlq[0].ID != item5xx.ID {
		t.Fatalf("ListDLQ = (%+v, %v)", dlq, err)
	}

	// Replay DLQ item after upstream recovers -> delivered!
	statusCode.Store(http.StatusOK)
	replayed, err := st.ReplayDLQ(ctx, "p1", item5xx.ID, "human:p1")
	if err != nil || replayed.Status != crm.OutboxPending || replayed.Attempts != 0 {
		t.Fatalf("ReplayDLQ = (%+v, %v)", replayed, err)
	}
	stats, err := worker.ProcessOnce(ctx, 10)
	if err != nil || stats.Delivered != 1 {
		t.Fatalf("after replay ProcessOnce = (%+v, %v)", stats, err)
	}

	// Non-408/429 4xx (400 Bad Request) goes immediately to dead_letter on attempt 1.
	statusCode.Store(http.StatusBadRequest)
	item400, err := st.EnqueueOutbox(ctx, "p1", "acct_1", "", "", "", crm.OutboxEnqueueInput{
		IdempotencyKey: "bad_400",
		URL:            srv.URL + "/400",
		Preset:         crm.PresetGoogleSheets,
		PayloadPlain:   []byte(`{"k":"v"}`),
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(400): %v", err)
	}
	s400, err := worker.ProcessOnce(ctx, 10)
	if err != nil || s400.DeadLetter != 1 {
		t.Fatalf("400 ProcessOnce = (%+v, %v), want immediate DeadLetter", s400, err)
	}
	got400, _ := st.GetOutboxItem(ctx, "p1", item400.ID)
	if got400.Attempts != 1 || got400.Status != crm.OutboxDeadLetter {
		t.Fatalf("400 item = %+v, want attempts=1 dead_letter", got400)
	}

	// --readonly halts worker delivery with 0 claims.
	_, err = st.EnqueueOutbox(ctx, "p1", "acct_1", "", "", "", crm.OutboxEnqueueInput{
		IdempotencyKey: "ro_item",
		URL:            srv.URL + "/ro",
		Preset:         crm.PresetGeneric,
		PayloadPlain:   []byte(`{"k":"v"}`),
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(ro): %v", err)
	}
	roWorker := crm.NewOutboxWorker(crm.OutboxWorkerOptions{
		Store:      st,
		HTTPClient: tlsTestClient(srv),
		Clock:      clk,
		OwnerID:    "worker_ro",
		ReadOnly:   true,
	})
	roStats, err := roWorker.ProcessOnce(ctx, 10)
	if err != nil || !roStats.Halted || roStats.Claimed != 0 {
		t.Fatalf("readonly worker = (%+v, %v), want Halted=true Claimed=0", roStats, err)
	}
}
