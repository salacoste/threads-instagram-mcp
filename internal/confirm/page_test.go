package confirm_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type stubSession struct {
	principalID string
	sessionID   string
	ok          bool
}

func (s *stubSession) LookupRequest(*http.Request) (string, string, bool) {
	return s.principalID, s.sessionID, s.ok
}

type pageQuotaReleaser struct {
	ledger *quota.Ledger
}

func (r pageQuotaReleaser) Release(ctx context.Context, opID string) error {
	return r.ledger.ApplyPhase(ctx, opID, domain.CANCELLED)
}

type pageHarness struct {
	db       *testkit.DB
	clk      *testkit.Clock
	idg      *testkit.IDGen
	reg      *obs.SecretRegistry
	auditLog *audit.Log
	ledger   *quota.Ledger
	opsSvc   *ops.Service
	sched    *jobs.Scheduler
	issuer   *confirm.LinkIssuer
	sess     *stubSession
	csrfKey  []byte
	codec    confirm.StateCodec
	handler  http.Handler
}

func newPageHarness(t *testing.T) *pageHarness {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	idg := testkit.SeqIDGen()
	reg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(reg))
	ledger := quota.NewLedger(db.DB, clk, idg, nil)
	opsSvc := ops.New(db.DB, clk, idg, pageQuotaReleaser{ledger: ledger})
	sched := jobs.New(db.DB, clk, idg, jobs.DefaultConfig())
	sched.Register(jobs.KindExecuteApproved, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	sched.Register(jobs.KindPublishScheduled, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
	issuer := confirm.NewLinkIssuer(db.DB, clk, "https://mcp.example.test", reg, confirm.WithLinkAudit(auditLog))

	csrfKey := bytes.Repeat([]byte{0x33}, 32)
	codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x44}, 32))
	sess := &stubSession{principalID: "prn_0001", sessionID: "sess_0001", ok: true}

	handler := confirm.NewApprovalPage(confirm.PageDeps{
		Links:      issuer,
		Ops:        opsSvc,
		Jobs:       sched,
		Sessions:   sess,
		Audit:      auditLog,
		Clock:      clk,
		CSRFKey:    csrfKey,
		GrantCodec: &codec,
		LoginURL: func(returnTo string) string {
			return "/as/login?return_to=" + url.QueryEscape(returnTo)
		},
		AccountHandle: func(_ context.Context, accountID string) string {
			return "@alice"
		},
	})

	return &pageHarness{
		db:       db,
		clk:      clk,
		idg:      idg,
		reg:      reg,
		auditLog: auditLog,
		ledger:   ledger,
		opsSvc:   opsSvc,
		sched:    sched,
		issuer:   issuer,
		sess:     sess,
		csrfKey:  csrfKey,
		codec:    codec,
		handler:  handler,
	}
}

func (h *pageHarness) prepareAndIssue(t *testing.T, principal, preview string, intent domain.Intent) (domain.Operation, string) {
	t.Helper()
	ctx := context.Background()
	op, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: principal,
		AccountID: "acc_0001",
		Intent:    intent,
		Preview:   preview,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	rawToken, _, _, err := h.issuer.Issue(ctx, op)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return op, rawToken
}

func assertSecurityHeaders(t *testing.T, resp *http.Response) {
	t.Helper()
	want := map[string]string{
		"Content-Security-Policy": confirm.ApprovalPageCSP,
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	}
	for k, v := range want {
		if got := resp.Header.Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
}

// T-12-02-1
// FR-086 AC2
func TestApprovalPage_RequiresLogin(t *testing.T) {
	h := newPageHarness(t)
	h.sess.ok = false
	_, rawToken := h.prepareAndIssue(t, "prn_0001", "SECRET_PREVIEW_TEXT_123", domain.PostIntent{Text: "hello"})

	req := httptest.NewRequest(http.MethodGet, "/approve/"+rawToken, nil)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)

	resp := rec.Result()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/as/login?return_to=") {
		t.Errorf("Location = %q, want /as/login?return_to=...", loc)
	}
	if strings.Contains(rec.Body.String(), "SECRET_PREVIEW_TEXT_123") {
		t.Fatal("302 response body leaked preview text")
	}
	assertSecurityHeaders(t, resp)
}

// T-12-02-2
// FR-086 AC2
func TestApprovalPage_PreviewIsExactAndEscaped(t *testing.T) {
	cases := []struct {
		name         string
		preview      string
		wantContains string
		wantAbsent   string
	}{
		{name: "plain", preview: "hello world", wantContains: "hello world"},
		{name: "html", preview: "<script>alert(1)</script>", wantContains: "&lt;script&gt;alert(1)&lt;/script&gt;", wantAbsent: "<script>alert(1)</script>"},
		{name: "multiline", preview: "a\n\nb", wantContains: "a\n\nb"},
		{name: "unicode", preview: "\u00e9 \U0001F9F5", wantContains: "\u00e9 \U0001F9F5"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newPageHarness(t)
			op, rawToken := h.prepareAndIssue(t, "prn_0001", tc.preview, domain.PostIntent{Text: tc.preview})

			req := httptest.NewRequest(http.MethodGet, "/approve/"+rawToken, nil)
			rec := httptest.NewRecorder()
			h.handler.ServeHTTP(rec, req)

			resp := rec.Result()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			body := rec.Body.String()
			if !strings.Contains(body, `data-code="ok"`) {
				t.Errorf("body missing data-code=\"ok\"")
			}
			if !strings.Contains(body, tc.wantContains) {
				t.Errorf("body missing %q", tc.wantContains)
			}
			if tc.wantAbsent != "" && strings.Contains(body, tc.wantAbsent) {
				t.Errorf("body contains unescaped %q", tc.wantAbsent)
			}
			if !strings.Contains(body, "@alice") {
				t.Errorf("body missing account handle @alice")
			}
			if !strings.Contains(body, op.Kind) {
				t.Errorf("body missing op kind %q", op.Kind)
			}
			if !strings.Contains(body, op.PayloadDigest[:12]) {
				t.Errorf("body missing digest prefix %q", op.PayloadDigest[:12])
			}
		})
	}
}

// T-12-02-3
// FR-086 AC2
func TestApprovalPage_ForeignPrincipalForbidden(t *testing.T) {
	h := newPageHarness(t)
	op, rawToken := h.prepareAndIssue(t, "prn_0001", "private post preview", domain.PostIntent{Text: "private"})
	h.sess.principalID = "prn_0002"
	h.sess.sessionID = "sess_0002"

	// GET returns 403 and no preview.
	reqGet := httptest.NewRequest(http.MethodGet, "/approve/"+rawToken, nil)
	recGet := httptest.NewRecorder()
	h.handler.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusForbidden {
		t.Fatalf("GET status = %d, want 403", recGet.Code)
	}
	if strings.Contains(recGet.Body.String(), "private post preview") {
		t.Fatal("403 GET leaked preview text")
	}

	// POST returns 403 and op stays PREPARED.
	form := url.Values{"action": {"approve"}, "csrf": {"anything"}}
	reqPost := httptest.NewRequest(http.MethodPost, "/approve/"+rawToken, strings.NewReader(form.Encode()))
	reqPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recPost := httptest.NewRecorder()
	h.handler.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusForbidden {
		t.Fatalf("POST status = %d, want 403", recPost.Code)
	}

	gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("Get op: %v", err)
	}
	if gotOp.Phase != domain.PREPARED {
		t.Fatalf("op phase = %s, want PREPARED", gotOp.Phase)
	}

	// Audit log contains approval_denied with reason foreign_principal.
	var detailJSON string
	err = h.db.SQL().QueryRow(`SELECT detail_json FROM audit_log WHERE action = 'approval_denied' AND op_id = ? LIMIT 1`, op.ID).Scan(&detailJSON)
	if err != nil {
		t.Fatalf("query approval_denied audit row: %v", err)
	}
	if !strings.Contains(detailJSON, `"foreign_principal"`) {
		t.Fatalf("audit detail_json = %q, want foreign_principal", detailJSON)
	}
}

// T-12-02-4
// FR-086 AC2
func TestApprovalPage_OneTimeUse(t *testing.T) {
	h := newPageHarness(t)
	op, rawToken := h.prepareAndIssue(t, "prn_0001", "publish once", domain.PostIntent{Text: "publish once"})

	srv := httptest.NewServer(h.handler)
	defer srv.Close()

	browser := testkit.NewBrowser(t)
	pageURL := srv.URL + "/approve/" + rawToken

	resp := browser.Get(pageURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", resp.StatusCode)
	}
	form := browser.Form(resp, "#approval")
	form.Fields.Set("action", "approve")

	postResp := browser.PostForm(pageURL, form.Fields)
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST approve status = %d, want 200 (body=%s)", postResp.StatusCode, string(browser.LastBody()))
	}

	gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("Get op: %v", err)
	}
	if gotOp.Phase != domain.APPROVED {
		t.Fatalf("op phase = %s, want APPROVED", gotOp.Phase)
	}
	if gotOp.ConfirmChannel != string(confirm.ChannelApprovalLink) {
		t.Errorf("ConfirmChannel = %q, want approval_link", gotOp.ConfirmChannel)
	}

	var jobCount int
	if err := h.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, string(jobs.KindExecuteApproved)).Scan(&jobCount); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 1 {
		t.Fatalf("execute_approved job count = %d, want 1", jobCount)
	}

	// Second GET returns 410 approval_used.
	resp2 := browser.Get(pageURL)
	if resp2.StatusCode != http.StatusGone {
		t.Fatalf("second GET status = %d, want 410", resp2.StatusCode)
	}
	if !strings.Contains(string(browser.LastBody()), `data-code="approval_used"`) {
		t.Errorf("second GET body missing data-code=\"approval_used\": %s", string(browser.LastBody()))
	}

	// Second POST returns 410 approval_used.
	postResp2 := browser.PostForm(pageURL, form.Fields)
	if postResp2.StatusCode != http.StatusGone {
		t.Fatalf("second POST status = %d, want 410", postResp2.StatusCode)
	}
	if !strings.Contains(string(browser.LastBody()), `data-code="approval_used"`) {
		t.Errorf("second POST body missing data-code=\"approval_used\": %s", string(browser.LastBody()))
	}
}

// T-12-02-5
// FR-086 AC2
func TestApprovalPage_Expired(t *testing.T) {
	h := newPageHarness(t)
	op, rawToken := h.prepareAndIssue(t, "prn_0001", "expiring post", domain.PostIntent{Text: "expiring"})

	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	browser := testkit.NewBrowser(t)
	pageURL := srv.URL + "/approve/" + rawToken

	// Capture valid CSRF before expiry.
	resp := browser.Get(pageURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial GET status = %d, want 200", resp.StatusCode)
	}
	form := browser.Form(resp, "#approval")
	form.Fields.Set("action", "approve")

	// Advance clock by 15m -> expired.
	h.clk.Advance(15 * time.Minute)

	respExp := browser.Get(pageURL)
	if respExp.StatusCode != http.StatusGone {
		t.Fatalf("expired GET status = %d, want 410", respExp.StatusCode)
	}
	if !strings.Contains(string(browser.LastBody()), `data-code="approval_expired"`) {
		t.Errorf("expired GET body missing data-code=\"approval_expired\": %s", string(browser.LastBody()))
	}

	postExp := browser.PostForm(pageURL, form.Fields)
	if postExp.StatusCode != http.StatusGone {
		t.Fatalf("expired POST status = %d, want 410", postExp.StatusCode)
	}
	if !strings.Contains(string(browser.LastBody()), `data-code="approval_expired"`) {
		t.Errorf("expired POST body missing data-code=\"approval_expired\": %s", string(browser.LastBody()))
	}

	gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("Get op: %v", err)
	}
	if gotOp.Phase == domain.APPROVED {
		t.Fatal("expired POST approved the operation")
	}
}

// T-12-02-6
// FR-086 AC2
func TestApprovalPage_RejectCancels(t *testing.T) {
	h := newPageHarness(t)
	op, rawToken := h.prepareAndIssue(t, "prn_0001", "reject me", domain.PostIntent{Text: "reject me"})
	if _, err := h.ledger.Reserve(context.Background(), op.AccountID, domain.BucketPosts, op.ID); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	browser := testkit.NewBrowser(t)
	pageURL := srv.URL + "/approve/" + rawToken

	resp := browser.Get(pageURL)
	form := browser.Form(resp, "#approval")
	form.Fields.Set("action", "reject")

	postResp := browser.PostForm(pageURL, form.Fields)
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST reject status = %d, want 200", postResp.StatusCode)
	}

	gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
	if err != nil {
		t.Fatalf("Get op: %v", err)
	}
	if gotOp.Phase != domain.CANCELLED {
		t.Fatalf("op phase = %s, want CANCELLED", gotOp.Phase)
	}

	var qState string
	if err := h.db.SQL().QueryRow(`SELECT state FROM quota_ledger WHERE op_id = ?`, op.ID).Scan(&qState); err != nil {
		t.Fatalf("query quota_ledger: %v", err)
	}
	if qState != "released" {
		t.Fatalf("quota state = %q, want released", qState)
	}

	var jobCount int
	if err := h.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&jobCount); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 0 {
		t.Fatalf("job count = %d, want 0", jobCount)
	}

	// Reopening the link after reject returns 410 approval_used.
	respAfter := browser.Get(pageURL)
	if respAfter.StatusCode != http.StatusGone {
		t.Fatalf("GET after reject status = %d, want 410", respAfter.StatusCode)
	}
}

// T-12-02-7
// FR-086 AC4
func TestApprovalPage_CSRF(t *testing.T) {
	h := newPageHarness(t)
	op, rawToken := h.prepareAndIssue(t, "prn_0001", "csrf protected", domain.PostIntent{Text: "csrf"})

	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	browser := testkit.NewBrowser(t)
	pageURL := srv.URL + "/approve/" + rawToken

	// Capture CSRF for another session.
	h.sess.sessionID = "sess_other"
	respOther := browser.Get(pageURL)
	otherCSRF := browser.Form(respOther, "#approval").Fields.Get("csrf")

	// Switch to actual session and fetch valid CSRF.
	h.sess.sessionID = "sess_0001"
	respValid := browser.Get(pageURL)
	validCSRF := browser.Form(respValid, "#approval").Fields.Get("csrf")

	badCases := []struct {
		name   string
		url    string
		fields url.Values
	}{
		{name: "missing", url: pageURL, fields: url.Values{"action": {"approve"}}},
		{name: "other_session", url: pageURL, fields: url.Values{"action": {"approve"}, "csrf": {otherCSRF}}},
		{name: "tampered", url: pageURL, fields: url.Values{"action": {"approve"}, "csrf": {validCSRF + "0"}}},
		{name: "query_string_only", url: pageURL + "?csrf=" + url.QueryEscape(validCSRF), fields: url.Values{"action": {"approve"}}},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := browser.PostForm(tc.url, tc.fields)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
			if err != nil {
				t.Fatalf("Get op: %v", err)
			}
			if gotOp.Phase != domain.PREPARED {
				t.Fatalf("op phase = %s, want PREPARED", gotOp.Phase)
			}
		})
	}

	// Valid CSRF succeeds.
	t.Run("valid", func(t *testing.T) {
		resp := browser.PostForm(pageURL, url.Values{"action": {"approve"}, "csrf": {validCSRF}})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("valid POST status = %d, want 200", resp.StatusCode)
		}
		gotOp, err := h.db.Operations().Get(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("Get op: %v", err)
		}
		if gotOp.Phase != domain.APPROVED {
			t.Fatalf("op phase = %s, want APPROVED", gotOp.Phase)
		}
	})
}

// T-12-02-8
// FR-086 AC4
func TestApprovalPage_SecurityHeaders(t *testing.T) {
	h := newPageHarness(t)
	_, tokOK := h.prepareAndIssue(t, "prn_0001", "headers ok", domain.PostIntent{Text: "ok"})
	_, tokUsed := h.prepareAndIssue(t, "prn_0001", "headers used", domain.PostIntent{Text: "used"})
	if err := h.issuer.MarkUsed(context.Background(), tokUsed); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}

	cases := []struct {
		name       string
		path       string
		setup      func()
		wantStatus int
	}{
		{
			name:       "200",
			path:       "/approve/" + tokOK,
			setup:      func() { h.sess.ok = true; h.sess.principalID = "prn_0001" },
			wantStatus: http.StatusOK,
		},
		{
			name:       "302",
			path:       "/approve/" + tokOK,
			setup:      func() { h.sess.ok = false },
			wantStatus: http.StatusFound,
		},
		{
			name:       "403",
			path:       "/approve/" + tokOK,
			setup:      func() { h.sess.ok = true; h.sess.principalID = "prn_0002" },
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "404",
			path:       "/approve/unknown_token_value",
			setup:      func() { h.sess.ok = true; h.sess.principalID = "prn_0001" },
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "410",
			path:       "/approve/" + tokUsed,
			setup:      func() { h.sess.ok = true; h.sess.principalID = "prn_0001" },
			wantStatus: http.StatusGone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			h.handler.ServeHTTP(rec, req)
			resp := rec.Result()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			assertSecurityHeaders(t, resp)
		})
	}
}

// T-12-02-9
// FR-086 AC2
func TestApprovalPage_ConcurrentApprove(t *testing.T) {
	h := newPageHarness(t)
	_, rawToken := h.prepareAndIssue(t, "prn_0001", "race approve", domain.PostIntent{Text: "race"})

	// Fetch valid CSRF token.
	reqGet := httptest.NewRequest(http.MethodGet, "/approve/"+rawToken, nil)
	recGet := httptest.NewRecorder()
	h.handler.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", recGet.Code)
	}

	srv := httptest.NewServer(h.handler)
	defer srv.Close()
	browser := testkit.NewBrowser(t)
	getResp := browser.Get(srv.URL + "/approve/" + rawToken)
	csrf := browser.Form(getResp, "#approval").Fields.Get("csrf")

	const workers = 20
	statuses := make([]int, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-start
			vals := url.Values{"action": {"approve"}, "csrf": {csrf}}
			req := httptest.NewRequest(http.MethodPost, "/approve/"+rawToken, strings.NewReader(vals.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			h.handler.ServeHTTP(rec, req)
			statuses[idx] = rec.Code
		}()
	}
	close(start)
	wg.Wait()

	okCount := 0
	goneCount := 0
	for i, code := range statuses {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusGone:
			goneCount++
		default:
			t.Errorf("worker %d: unexpected status %d", i, code)
		}
	}
	if okCount != 1 {
		t.Fatalf("200 count = %d, want 1 (statuses=%v)", okCount, statuses)
	}
	if goneCount != workers-1 {
		t.Fatalf("410 count = %d, want %d", goneCount, workers-1)
	}

	var jobCount int
	if err := h.db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, string(jobs.KindExecuteApproved)).Scan(&jobCount); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 1 {
		t.Fatalf("execute_approved job count = %d, want 1", jobCount)
	}
}

// T-12-02-12
// FR-086 AC2
func TestCookieSessionLookupAndAdapter(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))

	rawCookie := "raw_session_token_value_for_test"
	hash := confirm.HashToken(rawCookie)
	_, err := db.SQL().ExecContext(ctx, `
		INSERT INTO as_sessions (session_hash, principal_id, subject, created_at, expires_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, '')
	`, hash, "prn_0001", "sub_1", testkit.T0.Format(time.RFC3339Nano), testkit.T0.Add(time.Hour).Format(time.RFC3339Nano))
	if err != nil {
		t.Fatalf("insert as_sessions: %v", err)
	}

	lookup := confirm.NewCookieSessionLookup(db.DB, clk)
	req := httptest.NewRequest(http.MethodGet, "/approve/tok", nil)
	req.AddCookie(&http.Cookie{Name: "tim_as", Value: rawCookie})
	p, sid, ok := lookup.LookupRequest(req)
	if !ok || p != "prn_0001" || sid != hash {
		t.Fatalf("LookupRequest = (%q, %q, %v), want (prn_0001, %q, true)", p, sid, ok, hash)
	}

	// Expired session is rejected.
	clk.Advance(time.Hour)
	if _, _, ok := lookup.LookupRequest(req); ok {
		t.Fatal("expired session unexpectedly accepted")
	}

	// AdaptPrincipalLookup derives sessionID from cookie hash.
	adapted := confirm.AdaptPrincipalLookup(func(r *http.Request) (string, bool) {
		return fmt.Sprintf("prn_%s", "adapted"), true
	})
	ap, asid, aok := adapted.LookupRequest(req)
	if !aok || ap != "prn_adapted" || asid != hash {
		t.Fatalf("AdaptPrincipalLookup = (%q, %q, %v), want (prn_adapted, %q, true)", ap, asid, aok, hash)
	}
}
