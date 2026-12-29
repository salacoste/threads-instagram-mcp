package webui_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestMigration0020_StudioReviewLinks_UpDownUp(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "mig0020.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	migDir := filepath.Join("..", "store", "migrations")
	provider, err := goose.NewProvider(goose.DialectSQLite3, db.SQL(), os.DirFS(migDir))
	if err != nil {
		t.Fatalf("goose.NewProvider: %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up #1: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("goose Down (0020): %v", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("goose Up #2: %v", err)
	}

	pgBytes, err := fs.ReadFile(os.DirFS(filepath.Join(migDir, "postgres")), "0020_studio_review_links.sql")
	if err != nil || len(pgBytes) == 0 {
		t.Fatalf("missing postgres 0020_studio_review_links.sql: %v", err)
	}
}

func mountReviewLinks(h *studioTestHarness, readOnly bool) *webui.ReviewLinkStore {
	rStore := webui.NewReviewLinkStore(h.db.DB, h.clk, h.idg, h.reg)
	rOps := webui.NewDBReviewOpService(h.db.DB, h.decider, h.clk)
	h.srv.RegisterReviewLinkRoutes(h.mux, webui.ReviewLinkRouteConfig{
		Store:    rStore,
		Ops:      rOps,
		ReadOnly: readOnly,
	})
	return rStore
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestWebUI_ReviewLinks_FullLifecycleApproveRequestChangesRevokeExpiry(t *testing.T) {
	ctx := context.Background()
	h := newStudioHarness(t, harnessOpts{mode: "remote"})
	mountReviewLinks(h, false)

	agencyCookie, agencyCSRF := h.remoteLogin("prn_alice", "alice@example.test")

	// Prepare 3 non-destructive posts in scope + 1 out-of-scope post.
	op1, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.PostIntent{Text: "Scheduled launch post #1 <script>alert(1)</script>"},
		Preview:   "Scheduled launch post #1 <script>alert(1)</script>",
	})
	if err != nil {
		t.Fatalf("Prepare op1: %v", err)
	}
	op2, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.IGPostIntent{IGKind: domain.IGKindReel, Caption: "Reel draft #2", FirstComment: "First comment #2"},
		Preview:   "Reel draft #2",
	})
	if err != nil {
		t.Fatalf("Prepare op2: %v", err)
	}
	op3, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.PostIntent{Text: "Post #3"},
		Preview:   "Post #3",
	})
	if err != nil {
		t.Fatalf("Prepare op3: %v", err)
	}
	opOutOfScope, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.PostIntent{Text: "Internal agency post not shared with client"},
		Preview:   "Internal agency post not shared with client",
	})
	if err != nil {
		t.Fatalf("Prepare opOutOfScope: %v", err)
	}

	// Bearer-only AI token cannot create review links (403).
	bearerCreate := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/review-links", map[string]any{
		"op_ids": []string{op1.ID},
		"label":  "AI attempt",
	}, nil, "", "oauth_bearer_alice")
	if bearerCreate.Code != http.StatusForbidden {
		t.Fatalf("bearer create status = %d body=%s, want 403", bearerCreate.Code, bearerCreate.Body.String())
	}

	// Agency creates review link for op1, op2, op3.
	createRec := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/review-links", map[string]any{
		"op_ids":           []string{op1.ID, op2.ID, op3.ID},
		"label":            "Q4 Client Batch",
		"expires_in_hours": 24,
	}, agencyCookie, agencyCSRF, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/review-links status = %d body=%s, want 201", createRec.Code, createRec.Body.String())
	}
	var createResp struct {
		Link struct {
			ID                  string   `json:"id"`
			OpIDs               []string `json:"op_ids"`
			Label               string   `json:"label"`
			AllowApprove        bool     `json:"allow_approve"`
			AllowRequestChanges bool     `json:"allow_request_changes"`
			Status              string   `json:"status"`
		} `json:"link"`
		Token     string `json:"token"`
		ReviewURL string `json:"review_url"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if createResp.Token == "" || len(createResp.Token) < 32 {
		t.Fatalf("expected 256-bit raw token once, got %q", createResp.Token)
	}
	if createResp.Link.Status != "active" || len(createResp.Link.OpIDs) != 3 {
		t.Fatalf("unexpected link metadata: %+v", createResp.Link)
	}

	// Verify ZERO raw token is stored in the database (SHA-256 token_hash only).
	var storedHash string
	if err := h.db.SQL().QueryRowContext(ctx, `SELECT token_hash FROM studio_review_links WHERE id = ?`, createResp.Link.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query studio_review_links: %v", err)
	}
	if storedHash == "" || storedHash == createResp.Token || strings.Contains(storedHash, createResp.Token) {
		t.Fatalf("raw token leaked into token_hash column!")
	}
	if len(storedHash) != 64 {
		t.Fatalf("expected 64-hex SHA-256 token_hash, got len=%d (%q)", len(storedHash), storedHash)
	}

	// Agency GET /api/v1/review-links lists links and NEVER returns the raw token.
	listRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/review-links", nil, agencyCookie, "", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/review-links status = %d body=%s", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), createResp.Token) {
		t.Fatalf("GET /api/v1/review-links leaked raw token")
	}

	// External client fetches HTML shell at GET /studio/review/{token} (no agency cookie needed).
	htmlReq := httptest.NewRequest(http.MethodGet, "https://studio.example.test/studio/review/"+createResp.Token, nil)
	htmlRec := httptest.NewRecorder()
	h.mux.ServeHTTP(htmlRec, htmlReq)
	if htmlRec.Code != http.StatusOK {
		t.Fatalf("GET /studio/review/{token} HTML status = %d body=%s", htmlRec.Code, htmlRec.Body.String())
	}
	if ct := htmlRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected text/html, got %q", ct)
	}
	if !strings.Contains(htmlRec.Body.String(), "review.mjs") || strings.Contains(htmlRec.Body.String(), "app.mjs") {
		t.Fatalf("expected isolated review.mjs shell without agency app.mjs, got: %s", htmlRec.Body.String())
	}

	// External client fetches scoped JSON via GET /api/v1/review/{token}.
	jsonReq := httptest.NewRequest(http.MethodGet, "https://studio.example.test/api/v1/review/"+createResp.Token, nil)
	jsonRec := httptest.NewRecorder()
	h.mux.ServeHTTP(jsonRec, jsonReq)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/review/{token} status = %d body=%s", jsonRec.Code, jsonRec.Body.String())
	}
	reviewCSRFCookie := findCookie(jsonRec.Result().Cookies(), webui.ReviewCSRFCookieName)
	if reviewCSRFCookie == nil || reviewCSRFCookie.Value == "" {
		t.Fatalf("expected %s cookie on client review GET", webui.ReviewCSRFCookieName)
	}
	var viewResp struct {
		Label               string `json:"label"`
		AllowApprove        bool   `json:"allow_approve"`
		AllowRequestChanges bool   `json:"allow_request_changes"`
		CSRFToken           string `json:"csrf_token"`
		Items               []struct {
			OpID          string `json:"op_id"`
			Phase         string `json:"phase"`
			PayloadDigest string `json:"payload_digest"`
			Preview       struct {
				Text      string `json:"text"`
				Untrusted bool   `json:"untrusted"`
				Source    string `json:"source"`
			} `json:"preview"`
		} `json:"items"`
	}
	if err := json.Unmarshal(jsonRec.Body.Bytes(), &viewResp); err != nil {
		t.Fatalf("decode client review JSON: %v", err)
	}
	if len(viewResp.Items) != 3 {
		t.Fatalf("expected 3 scoped items, got %d", len(viewResp.Items))
	}
	if strings.Contains(jsonRec.Body.String(), opOutOfScope.ID) || strings.Contains(jsonRec.Body.String(), "prn_alice") {
		t.Fatalf("client review response leaked out-of-scope op or principal_id: %s", jsonRec.Body.String())
	}
	if !viewResp.Items[0].Preview.Untrusted || viewResp.Items[0].Preview.Source != "meta" {
		t.Fatalf("expected untrusted meta envelope on review preview, got %+v", viewResp.Items[0].Preview)
	}

	// POST decision without CSRF cookie/header -> 403.
	noCSRFRec := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+createResp.Token+"/decision", map[string]any{
		"op_id":           op1.ID,
		"action":          "approve",
		"expected_digest": op1.PayloadDigest,
	}, nil, "", "")
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST decision without CSRF status = %d, want 403", noCSRFRec.Code)
	}

	// Client approves op #1 via StudioDecider -> 200 APPROVED.
	approveRec := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+createResp.Token+"/decision", map[string]any{
		"op_id":           op1.ID,
		"action":          "approve",
		"expected_digest": op1.PayloadDigest,
	}, reviewCSRFCookie, reviewCSRFCookie.Value, "")
	if approveRec.Code != http.StatusOK {
		t.Fatalf("client approve op1 status = %d body=%s, want 200", approveRec.Code, approveRec.Body.String())
	}
	gotOp1, err := h.db.Operations().Get(ctx, op1.ID)
	if err != nil {
		t.Fatalf("reload op1: %v", err)
	}
	if gotOp1.Phase != domain.APPROVED || gotOp1.ConfirmChannel != string(confirm.ChannelWebStudio) {
		t.Fatalf("op1 after client approve: phase=%s channel=%s, want APPROVED / web_studio", gotOp1.Phase, gotOp1.ConfirmChannel)
	}

	// Client requests changes on op #2 -> 200 + revision note written to operation_events.
	reqChgRec := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+createResp.Token+"/decision", map[string]any{
		"op_id":  op2.ID,
		"action": "request_changes",
		"note":   "Please shorten the hook and add CTA in caption.",
	}, reviewCSRFCookie, reviewCSRFCookie.Value, "")
	if reqChgRec.Code != http.StatusOK {
		t.Fatalf("client request_changes op2 status = %d body=%s, want 200", reqChgRec.Code, reqChgRec.Body.String())
	}
	var evActor, evDetail string
	if err := h.db.SQL().QueryRowContext(ctx, `
		SELECT actor, detail_json FROM operation_events
		WHERE op_id = ? AND actor LIKE 'client_review:%'
		ORDER BY id DESC LIMIT 1
	`, op2.ID).Scan(&evActor, &evDetail); err != nil {
		t.Fatalf("query operation_events for revision note: %v", err)
	}
	if !strings.Contains(evDetail, "Please shorten the hook") || !strings.Contains(evActor, createResp.Link.ID) {
		t.Fatalf("unexpected revision event: actor=%q detail=%q", evActor, evDetail)
	}

	// Out-of-scope op_id -> 404.
	oosRec := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+createResp.Token+"/decision", map[string]any{
		"op_id":           opOutOfScope.ID,
		"action":          "approve",
		"expected_digest": opOutOfScope.PayloadDigest,
	}, reviewCSRFCookie, reviewCSRFCookie.Value, "")
	if oosRec.Code != http.StatusNotFound {
		t.Fatalf("out-of-scope op decision status = %d body=%s, want 404", oosRec.Code, oosRec.Body.String())
	}

	// Unknown token -> 404.
	unkRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/review/unknown_token_xyz", nil, nil, "", "")
	if unkRec.Code != http.StatusNotFound {
		t.Fatalf("unknown token status = %d, want 404", unkRec.Code)
	}

	// Revoke link immediately invalidates access (410 Gone).
	revRec := h.doJSON(http.MethodDelete, "https://studio.example.test/api/v1/review-links/"+createResp.Link.ID, nil, agencyCookie, agencyCSRF, "")
	if revRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/review-links/{id} status = %d body=%s", revRec.Code, revRec.Body.String())
	}
	afterRevGet := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/review/"+createResp.Token, nil, nil, "", "")
	if afterRevGet.Code != http.StatusGone {
		t.Fatalf("GET after revoke status = %d body=%s, want 410", afterRevGet.Code, afterRevGet.Body.String())
	}
	afterRevPost := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+createResp.Token+"/decision", map[string]any{
		"op_id":           op3.ID,
		"action":          "approve",
		"expected_digest": op3.PayloadDigest,
	}, reviewCSRFCookie, reviewCSRFCookie.Value, "")
	if afterRevPost.Code != http.StatusGone {
		t.Fatalf("POST after revoke status = %d body=%s, want 410", afterRevPost.Code, afterRevPost.Body.String())
	}

	// Expiry via fake clock -> 410 Gone.
	createRec2 := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/review-links", map[string]any{
		"op_ids":           []string{op3.ID},
		"label":            "Short TTL",
		"expires_in_hours": 1,
	}, agencyCookie, agencyCSRF, "")
	if createRec2.Code != http.StatusCreated {
		t.Fatalf("create second review link status = %d", createRec2.Code)
	}
	var resp2 struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(createRec2.Body.Bytes(), &resp2)

	h.clk.Advance(2 * time.Hour)
	expiredRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/review/"+resp2.Token, nil, nil, "", "")
	if expiredRec.Code != http.StatusGone {
		t.Fatalf("expired review link status = %d body=%s, want 410", expiredRec.Code, expiredRec.Body.String())
	}
}

func TestWebUI_ReviewLinks_DestructiveRejectedOnCreateAndDecision(t *testing.T) {
	ctx := context.Background()
	h := newStudioHarness(t, harnessOpts{mode: "remote"})
	rStore := mountReviewLinks(h, false)
	agencyCookie, agencyCSRF := h.remoteLogin("prn_alice", "alice@example.test")

	destructiveOp, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent:    domain.DeletePostIntent{PostID: "post_999"},
		Preview:   "Delete post_999",
	})
	if err != nil {
		t.Fatalf("Prepare destructiveOp: %v", err)
	}

	// Dynamic destructive escalation (ig_batch_comment_actions with op="delete") must also be rejected.
	batchDeleteOp, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "prn_alice",
		AccountID: "acc_alice",
		Intent: domain.IGBatchCommentActionsIntent{
			Actions: []domain.IGBatchCommentAction{{CommentID: "c1", Op: "delete"}},
		},
		Preview: "Batch delete comment c1",
	})
	if err != nil {
		t.Fatalf("Prepare batchDeleteOp: %v", err)
	}

	for _, op := range []domain.Operation{destructiveOp, batchDeleteOp} {
		rec := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/review-links", map[string]any{
			"op_ids": []string{op.ID},
			"label":  "Should fail",
		}, agencyCookie, agencyCSRF, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("create review link with destructive op %s status = %d body=%s, want 403", op.ID, rec.Code, rec.Body.String())
		}
	}

	// Defense-in-depth: even if a destructive op_id were inserted directly into the store,
	// GET omits it and POST decision rejects it with 403.
	_, rawToken, err := rStore.Create(ctx, webui.ReviewLinkCreateInput{
		PrincipalID:         "prn_alice",
		OpIDs:               []string{destructiveOp.ID},
		Label:               "Forced destructive",
		AllowApprove:        true,
		AllowRequestChanges: true,
		TTL:                 time.Hour,
	})
	if err != nil {
		t.Fatalf("rStore.Create: %v", err)
	}
	getRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/review/"+rawToken, nil, nil, "", "")
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET forced link status = %d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), destructiveOp.ID) {
		t.Fatalf("GET client review leaked destructive op %s", destructiveOp.ID)
	}
	csrfCookie := findCookie(getRec.Result().Cookies(), webui.ReviewCSRFCookieName)

	decRec := h.doJSON(http.MethodPost, "https://studio.example.test/studio/review/"+rawToken+"/decision", map[string]any{
		"op_id":           destructiveOp.ID,
		"action":          "approve",
		"expected_digest": destructiveOp.PayloadDigest,
	}, csrfCookie, csrfCookie.Value, "")
	if decRec.Code != http.StatusForbidden {
		t.Fatalf("POST decision on destructive op status = %d body=%s, want 403", decRec.Code, decRec.Body.String())
	}
}

func TestWebUI_ReviewLinks_NonRemoteModeReturns404(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	mountReviewLinks(h, false)
	cookie, csrf := h.daemonLogin()

	cases := []struct {
		method string
		url    string
		body   any
	}{
		{http.MethodPost, "http://127.0.0.1:8765/api/v1/review-links", map[string]any{"op_ids": []string{"op_1"}}},
		{http.MethodGet, "http://127.0.0.1:8765/api/v1/review-links", nil},
		{http.MethodDelete, "http://127.0.0.1:8765/api/v1/review-links/rvw_1", nil},
		{http.MethodGet, "http://127.0.0.1:8765/studio/review/tok_123", nil},
		{http.MethodGet, "http://127.0.0.1:8765/api/v1/review/tok_123", nil},
		{http.MethodPost, "http://127.0.0.1:8765/studio/review/tok_123/decision", map[string]any{"op_id": "op_1", "action": "approve"}},
	}

	for _, tc := range cases {
		rec := h.doJSON(tc.method, tc.url, tc.body, cookie, csrf, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("daemon mode %s %s status = %d body=%s, want 404", tc.method, tc.url, rec.Code, rec.Body.String())
		}
	}
}
