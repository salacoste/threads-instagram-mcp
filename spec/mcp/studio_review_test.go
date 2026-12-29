package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func TestMCP_Wave12_StudioReviewLinks_And_ScheduledFlowAutoBind(t *testing.T) {
	t.Run("remote_review_link_approve_request_changes_destructive_reject_and_revoke", func(t *testing.T) {
		ctx := context.Background()
		clk := testkit.FixedClock(testkit.T0)
		tdb := testkit.NewDB(t, store.WithClock(clk))
		idg := testkit.SeqIDGen()
		secReg := obs.NewSecretRegistry()

		auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk), audit.WithRegistry(secReg))
		sched := jobs.New(tdb.DB, clk, idg, jobs.DefaultConfig())
		sched.Register(jobs.KindExecuteApproved, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
		sched.Register(jobs.KindPublishScheduled, func(context.Context, jobs.Record) jobs.Result { return jobs.Done() })
		opsSvc := ops.New(tdb.DB, clk, idg, nil)

		publicURL := "https://agency.example.test"
		sessions := authserver.NewSessionStore(tdb.DB, clk, publicURL, secReg)
		csrfKey := bytes.Repeat([]byte{0x41}, 32)
		grantCodec := confirm.NewStateCodec(bytes.Repeat([]byte{0x52}, 32))
		decider := &confirm.StudioDecider{
			DB:         tdb.DB,
			Ops:        opsSvc,
			Jobs:       sched,
			Audit:      auditLog,
			Clock:      clk,
			GrantCodec: &grantCodec,
		}
		reviewStore := webui.NewReviewLinkStore(tdb.DB, clk, idg, secReg)
		reviewOps := webui.NewDBReviewOpService(tdb.DB, decider, clk)

		mux := http.NewServeMux()
		studioSrv := webui.Mount(mux, webui.Deps{
			Enabled:       true,
			Mode:          "remote",
			PublicURL:     publicURL,
			DB:            tdb.DB,
			Ops:           opsSvc,
			Jobs:          sched,
			StudioDecider: decider,
			Audit:         auditLog,
			Sessions:      sessions,
			CSRFKey:       csrfKey,
			Clock:         clk,
			Secrets:       secReg,
			ReviewLinks:   reviewStore,
			ReviewOps:     reviewOps,
		})
		if studioSrv == nil {
			t.Fatal("webui.Mount(remote) returned nil")
		}

		// Create remote agency session cookie + CSRF token.
		sessTok, _, err := sessions.Create(ctx, authserver.Principal{ID: "prn_agency"})
		if err != nil {
			t.Fatalf("sessions.Create: %v", err)
		}
		sessCookie := &http.Cookie{Name: sessions.CookieName(), Value: sessTok}
		sessReq := httptest.NewRequest(http.MethodGet, publicURL+"/api/v1/session", nil)
		sessReq.AddCookie(sessCookie)
		sessRec := httptest.NewRecorder()
		mux.ServeHTTP(sessRec, sessReq)
		if sessRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/session = %d body=%s", sessRec.Code, sessRec.Body.String())
		}
		var sessOut struct {
			CSRFToken string          `json:"csrf_token"`
			Features  map[string]bool `json:"features"`
		}
		if err := json.Unmarshal(sessRec.Body.Bytes(), &sessOut); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		if !sessOut.Features["review_links"] {
			t.Errorf("expected features.review_links=true in remote mode, got %+v", sessOut.Features)
		}

		// Prepare 2 write operations and 1 destructive operation.
		opApprove, err := opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: "prn_agency",
			AccountID: "acct_ig_1",
			Intent:    domain.IGPostIntent{IGKind: domain.IGKindReel, Caption: "Campaign Launch Reel"},
			Preview:   "Campaign Launch Reel",
		})
		if err != nil {
			t.Fatalf("Prepare opApprove: %v", err)
		}
		opRevise, err := opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: "prn_agency",
			AccountID: "acct_ig_1",
			Intent:    domain.PostIntent{Text: "Launch announcement thread"},
			Preview:   "Launch announcement thread",
		})
		if err != nil {
			t.Fatalf("Prepare opRevise: %v", err)
		}
		opDestructive, err := opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: "prn_agency",
			AccountID: "acct_ig_1",
			Intent:    domain.IGDeleteMedia{MediaID: "igm_999"},
			Preview:   "Delete media igm_999",
		})
		if err != nil {
			t.Fatalf("Prepare opDestructive: %v", err)
		}

		// 1. Creating a review link that includes a ClassDestructive op is rejected (400/403).
		badBody, _ := json.Marshal(map[string]any{
			"op_ids":        []string{opDestructive.ID},
			"label":         "Destructive Attempt",
			"allow_approve": true,
		})
		badReq := httptest.NewRequest(http.MethodPost, publicURL+"/api/v1/review-links", bytes.NewReader(badBody))
		badReq.AddCookie(sessCookie)
		badReq.Header.Set("Content-Type", "application/json")
		badReq.Header.Set("X-CSRF-Token", sessOut.CSRFToken)
		badReq.Header.Set("Origin", publicURL)
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusForbidden && badRec.Code != http.StatusBadRequest {
			t.Fatalf("POST /api/v1/review-links with ClassDestructive op = %d body=%s, want 400 or 403", badRec.Code, badRec.Body.String())
		}

		// 2. Create a valid review link scoped to [opApprove, opRevise].
		createBody, _ := json.Marshal(map[string]any{
			"op_ids":                []string{opApprove.ID, opRevise.ID},
			"label":                 "Q4 Campaign Batch",
			"allow_approve":         true,
			"allow_request_changes": true,
		})
		createReq := httptest.NewRequest(http.MethodPost, publicURL+"/api/v1/review-links", bytes.NewReader(createBody))
		createReq.AddCookie(sessCookie)
		createReq.Header.Set("Content-Type", "application/json")
		createReq.Header.Set("X-CSRF-Token", sessOut.CSRFToken)
		createReq.Header.Set("Origin", publicURL)
		createRec := httptest.NewRecorder()
		mux.ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("POST /api/v1/review-links = %d body=%s, want 201", createRec.Code, createRec.Body.String())
		}
		var created struct {
			Link struct {
				ID string `json:"id"`
			} `json:"link"`
			ReviewURL string `json:"review_url"`
		}
		if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode create review link: %v", err)
		}
		idx := strings.LastIndex(created.ReviewURL, "/")
		if idx < 0 {
			t.Fatalf("invalid review_url %q", created.ReviewURL)
		}
		rawToken := created.ReviewURL[idx+1:]

		// 3. Client fetches GET /api/v1/review/{token} (gets scoped items + review CSRF cookie).
		getReq := httptest.NewRequest(http.MethodGet, publicURL+"/api/v1/review/"+rawToken, nil)
		getRec := httptest.NewRecorder()
		mux.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/review/{token} = %d body=%s, want 200", getRec.Code, getRec.Body.String())
		}
		var reviewCSRFCookie *http.Cookie
		for _, ck := range getRec.Result().Cookies() {
			if ck.Name == webui.ReviewCSRFCookieName {
				reviewCSRFCookie = ck
			}
		}
		if reviewCSRFCookie == nil || reviewCSRFCookie.Value == "" {
			t.Fatalf("missing %s cookie on client review GET", webui.ReviewCSRFCookieName)
		}

		// 4. Client approves opApprove via StudioDecider.
		approveBody, _ := json.Marshal(map[string]any{
			"op_id":           opApprove.ID,
			"action":          "approve",
			"expected_digest": opApprove.PayloadDigest,
		})
		approveReq := httptest.NewRequest(http.MethodPost, publicURL+"/studio/review/"+rawToken+"/decision", bytes.NewReader(approveBody))
		approveReq.AddCookie(reviewCSRFCookie)
		approveReq.Header.Set("Content-Type", "application/json")
		approveReq.Header.Set("X-CSRF-Token", reviewCSRFCookie.Value)
		approveReq.Header.Set("Origin", publicURL)
		approveRec := httptest.NewRecorder()
		mux.ServeHTTP(approveRec, approveReq)
		if approveRec.Code != http.StatusOK {
			t.Fatalf("POST client approve = %d body=%s, want 200", approveRec.Code, approveRec.Body.String())
		}
		gotApproved, err := tdb.DB.Operations().Get(ctx, opApprove.ID)
		if err != nil {
			t.Fatalf("load approved op: %v", err)
		}
		if gotApproved.Phase != domain.APPROVED {
			t.Errorf("approved op phase = %s, want APPROVED", gotApproved.Phase)
		}

		// 5. Client requests changes on opRevise (records revision note in operation_events, phase stays PREPARED).
		revBody, _ := json.Marshal(map[string]any{
			"op_id":  opRevise.ID,
			"action": "request_changes",
			"note":   "Please swap the CTA to link to the launch page.",
		})
		revReq := httptest.NewRequest(http.MethodPost, publicURL+"/studio/review/"+rawToken+"/decision", bytes.NewReader(revBody))
		revReq.AddCookie(reviewCSRFCookie)
		revReq.Header.Set("Content-Type", "application/json")
		revReq.Header.Set("X-CSRF-Token", reviewCSRFCookie.Value)
		revReq.Header.Set("Origin", publicURL)
		revRec := httptest.NewRecorder()
		mux.ServeHTTP(revRec, revReq)
		if revRec.Code != http.StatusOK {
			t.Fatalf("POST client request_changes = %d body=%s, want 200", revRec.Code, revRec.Body.String())
		}
		gotRev, err := tdb.DB.Operations().Get(ctx, opRevise.ID)
		if err != nil {
			t.Fatalf("load revised op: %v", err)
		}
		if gotRev.Phase != domain.PREPARED {
			t.Errorf("revised op phase = %s, want PREPARED", gotRev.Phase)
		}

		// 6. Agency revokes the review link -> subsequent client GET returns 410 Gone (or 404).
		delReq := httptest.NewRequest(http.MethodDelete, publicURL+"/api/v1/review-links/"+created.Link.ID, nil)
		delReq.AddCookie(sessCookie)
		delReq.Header.Set("X-CSRF-Token", sessOut.CSRFToken)
		delReq.Header.Set("Origin", publicURL)
		delRec := httptest.NewRecorder()
		mux.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusOK {
			t.Fatalf("DELETE /api/v1/review-links/{id} = %d body=%s, want 200", delRec.Code, delRec.Body.String())
		}

		afterRevokeRec := httptest.NewRecorder()
		mux.ServeHTTP(afterRevokeRec, httptest.NewRequest(http.MethodGet, publicURL+"/api/v1/review/"+rawToken, nil))
		if afterRevokeRec.Code != http.StatusGone && afterRevokeRec.Code != http.StatusNotFound {
			t.Fatalf("GET revoked review link = %d, want 410 or 404", afterRevokeRec.Code)
		}
	})

	t.Run("scheduled_reel_publish_autobinds_pending_op_id_dm_flow", func(t *testing.T) {
		ctx := context.Background()
		t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
		schedAt := t0.Add(2 * time.Hour)

		var (
			evMu      sync.Mutex
			boundEvs  []crm.AutoBindEvent
		)

		// Build harness with Wave 3 scheduler + OnPublished hook wired to crm.AutoBinder.
		var autoBinder *crm.AutoBinder
		ts := newServer(t,
			withWave3(),
			withNow(t0),
			withMetafakeSeed("one-account"),
			withEnableIGDM(),
			withEnableIGAutoDM(),
			withToolsets("ops", "accounts", "ig.write", "ig.dm"),
			withOnPublishedHook(publish.OnPublishedFunc(func(hCtx context.Context, principalID, opID, mediaID string) error {
				if autoBinder == nil {
					return nil
				}
				return autoBinder.OnOperationPublished(hCtx, principalID, opID, mediaID)
			})),
		)

		kek := secrets.StaticKEK("k1", bytes.Repeat([]byte{0x42}, secrets.KEKSize))
		crmStore := crm.NewStore(ts.db.DB,
			crm.WithClock(ts.clk),
			crm.WithIDGen(ts.idg),
			crm.WithEnvelope(secrets.NewEnvelope(kek)),
			crm.WithVault(ts.vault),
			crm.WithAudit(ts.auditLog),
			crm.WithSecretRegistry(ts.secReg),
		)
		autoBinder = crm.NewAutoBinder(crmStore, crm.AutoBindConfig{
			ReadOnly:       false,
			EnableIGDM:     true,
			EnableIGAutoDM: true,
			OnBound: func(_ string, eventType string, data any) {
				if eventType == crm.EventFlowAutobound {
					if ev, ok := data.(crm.AutoBindEvent); ok {
						evMu.Lock()
						boundEvs = append(boundEvs, ev)
						evMu.Unlock()
					}
				}
			},
		})

		ts.mf.SeedIGAccount(metafake.IGAccount{
			IGUserID:    metafake.IGUnifiedAccountID,
			Username:    metafake.IGUnifiedUsername,
			Name:        "Unified Creator",
			AccountType: "BUSINESS",
			Profile:     metafake.IGProfileUnified,
			Token:       metafake.IGUnifiedToken,
			Scopes:      fullIGBusinessScopes(),
		})
		igAcct := seedIGAccountDirect(t, ts,
			metafake.IGUnifiedAccountID,
			metafake.IGUnifiedUsername,
			domain.AuthUnified,
			metafake.IGUnifiedToken,
			fullIGBusinessScopes(),
		)

		// Prepare and schedule an IG image/Reel post via Ops.Schedule.
		igIntent := domain.IGPostIntent{
			IGKind:  domain.IGKindImage,
			Caption: "Comment GUIDE for the playbook!",
			Items: []domain.MediaRef{
				{Kind: domain.MediaKindImage, URL: "https://cdn.example.test/reel-cover.jpg"},
			},
			ScheduleAt: &schedAt,
		}
		op, err := ts.opsSvc.Prepare(ctx, ops.PrepareInput{
			Principal: "local",
			AccountID: igAcct.ID,
			Intent:    igIntent,
			Preview:   "Comment GUIDE for the playbook!",
		})
		if err != nil {
			t.Fatalf("Prepare scheduled IG op: %v", err)
		}
		approval := testkit.ApproveViaToolCode(t, ts.codes, op)
		if _, _, err := ts.opsSvc.Schedule(ctx, approval, schedAt, ts.stateCodec, ts.sched); err != nil {
			t.Fatalf("Ops.Schedule: %v", err)
		}

		// Attach a pre-confirmed disabled DM flow to this scheduled op via pending_op_id.
		savedFlow, err := crmStore.UpsertFlow(ctx, crm.Flow{
			PrincipalID: "local",
			AccountID:   igAcct.ID,
			Name:        "Scheduled Lead Magnet",
			TriggerKind: crm.TriggerCommentKeyword,
			TriggerConfig: crm.TriggerConfig{
				MatchMode: "word",
				Keywords:  []string{"GUIDE"},
			},
			EntryNodeID: "n_entry",
			PendingOpID: op.ID,
			HourlyCap:   200,
			Enabled:     false,
		}, crm.DAG{
			Nodes: []crm.Node{
				{ID: "n_entry", Type: crm.NodeSend, Text: "Thanks for commenting! Reply here to get the guide."},
			},
		})
		if err != nil {
			t.Fatalf("UpsertFlow(pending_op_id): %v", err)
		}
		if savedFlow.Enabled || savedFlow.PendingOpID != op.ID {
			t.Fatalf("pre-publish flow state unexpected: enabled=%t pending_op_id=%q", savedFlow.Enabled, savedFlow.PendingOpID)
		}

		// Advance clock to schedAt and tick the job scheduler once so the scheduled IG post publishes.
		ts.clk.Set(schedAt)
		if _, err := ts.sched.RunOnce(ctx); err != nil {
			t.Fatalf("sched.RunOnce: %v", err)
		}

		pubOp, err := ts.db.DB.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("reload op: %v", err)
		}
		if pubOp.Phase != domain.PUBLISHED || pubOp.MediaID == "" {
			t.Fatalf("expected PUBLISHED with minted media_id, got phase=%s media_id=%q err=%s", pubOp.Phase, pubOp.MediaID, pubOp.ErrorJSON)
		}

		// Verify AutoBinder atomically bound media_id, cleared pending_op_id, enabled flow, and emitted SSE event.
		boundFlow, _, err := crmStore.GetFlow(ctx, "local", savedFlow.ID)
		if err != nil {
			t.Fatalf("GetFlow after publish: %v", err)
		}
		if !boundFlow.Enabled {
			t.Errorf("expected bound flow to be enabled=true")
		}
		if boundFlow.PendingOpID != "" {
			t.Errorf("expected pending_op_id cleared, got %q", boundFlow.PendingOpID)
		}
		if boundFlow.TriggerConfig.MediaID != pubOp.MediaID {
			t.Errorf("bound flow trigger_config.media_id = %q, want %q", boundFlow.TriggerConfig.MediaID, pubOp.MediaID)
		}

		evMu.Lock()
		defer evMu.Unlock()
		if len(boundEvs) != 1 || boundEvs[0].FlowID != savedFlow.ID || boundEvs[0].MediaID != pubOp.MediaID {
			t.Errorf("expected 1 flow.autobound event for %s/%s, got %+v", savedFlow.ID, pubOp.MediaID, boundEvs)
		}
	})
}
