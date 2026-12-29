package crm_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

type recordedSend struct {
	Kind         string // "private_reply" | "flow_dm"
	AccountID    string
	Target       string
	Text         string
	QuickReplies int
}

type fakeFlowDispatcher struct {
	mu    sync.Mutex
	sends []recordedSend
}

func (f *fakeFlowDispatcher) SendPrivateReply(_ context.Context, accountID, commentID, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, recordedSend{
		Kind:      "private_reply",
		AccountID: accountID,
		Target:    commentID,
		Text:      text,
	})
	return "mid_pr", nil
}

func (f *fakeFlowDispatcher) SendFlowDM(_ context.Context, accountID string, req crm.FlowDMRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, recordedSend{
		Kind:         "flow_dm",
		AccountID:    accountID,
		Target:       req.RecipientIGSID,
		Text:         req.Text,
		QuickReplies: len(req.QuickReplies),
	})
	return "mid_dm", nil
}

func (f *fakeFlowDispatcher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sends)
}

type fakeEnqueuer struct {
	mu   sync.Mutex
	jobs []struct {
		job   jobs.Job
		runAt time.Time
	}
}

func (e *fakeEnqueuer) Enqueue(_ context.Context, job jobs.Job, runAt time.Time) (jobs.JobID, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.jobs = append(e.jobs, struct {
		job   jobs.Job
		runAt time.Time
	}{job: job, runAt: runAt})
	return "job_1", nil
}

// FR-320 AC2 / NFR-34-1: Structural compile-time ban on bot HUMAN_AGENT tag.
func TestPolicy_StructuralBanOnHumanAgentTag(t *testing.T) {
	reqType := reflect.TypeOf(crm.FlowDMRequest{})
	for i := 0; i < reqType.NumField(); i++ {
		name := strings.ToLower(reqType.Field(i).Name)
		if strings.Contains(name, "tag") {
			t.Fatalf("FlowDMRequest must structurally omit any Tag field, found %q", reqType.Field(i).Name)
		}
	}

	dispType := reflect.TypeOf((*crm.FlowDispatcher)(nil)).Elem()
	for i := 0; i < dispType.NumMethod(); i++ {
		m := dispType.Method(i)
		if m.Name == "SendFlowDM" && m.Type.NumIn() != 3 {
			t.Fatalf("SendFlowDM must take (ctx, accountID, FlowDMRequest) with no Tag param, got %d inputs", m.Type.NumIn())
		}
	}
}

// FR-320 AC2 / NFR-34-1: T0+23h59m allowed vs T0+24h00m window_expired with 0 Meta sends.
func TestEngine_24hWindowBoundary_Synctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		tdb := testkit.NewDB(t)
		t0 := testkit.T0
		clk := testkit.FixedClock(t0)
		env := newTestEnvelope()
		st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

		flow, err := st.UpsertFlow(ctx, crm.Flow{
			PrincipalID: "p1",
			AccountID:   "acct_1",
			Name:        "Window Test",
			TriggerKind: crm.TriggerCommentKeyword,
			TriggerConfig: crm.TriggerConfig{
				MediaID:   "*",
				MatchMode: "word",
				Keywords:  []string{"GUIDE"},
			},
			EntryNodeID: "n_entry",
			HourlyCap:   200,
			Enabled:     true,
		}, crm.DAG{
			Nodes: []crm.Node{
				{ID: "n_entry", Type: crm.NodeSend, Text: "Reply to unlock!", NextNodeID: "n_qr"},
				{
					ID:   "n_qr",
					Type: crm.NodeQuickReplyWait,
					Text: "Ready for the PDF?",
					Buttons: []crm.QuickReplyButton{
						{Title: "Yes", Payload: "tim_qr:f:n_qr:yes", NextNodeID: "n_final"},
					},
				},
				{ID: "n_final", Type: crm.NodeSend, Text: "Here is your PDF link!"},
			},
		})
		if err != nil {
			t.Fatalf("UpsertFlow: %v", err)
		}

		disp := &fakeFlowDispatcher{}
		gate := crm.NewPolicyGate(crm.PolicyGateConfig{
			Store:       st,
			RateLimiter: instagram.NewDMRateLimiter(clk),
			Clock:       clk,
			IGDMEnabled: true,
			AutoDMOn:    true,
		})
		eng := crm.NewEngine(crm.EngineOptions{
			Store:      st,
			Dispatcher: disp,
			Policy:     gate,
			Clock:      clk,
		})

		// User 1 comment at T0 -> Private Reply sent.
		c1Res, err := eng.HandleComment(ctx, "wh_c1", "p1", "acct_1", webhook.IGCommentEvent{
			AccountIGID: "igb_1",
			MediaID:     "m1",
			CommentID:   "cmt_1",
			CommenterID: "igsid_u1",
			Text:        "GUIDE please",
			At:          t0,
		})
		if err != nil || c1Res.SentCount != 1 || c1Res.Status != crm.SessionAwaitingFirstReply {
			t.Fatalf("HandleComment u1 = (%+v, %v)", c1Res, err)
		}

		// User 2 comment at T0+10s -> Private Reply sent (respecting >=5s pacing gap).
		clk.Set(t0.Add(10 * time.Second))
		c2Res, err := eng.HandleComment(ctx, "wh_c2", "p1", "acct_1", webhook.IGCommentEvent{
			AccountIGID: "igb_1",
			MediaID:     "m1",
			CommentID:   "cmt_2",
			CommenterID: "igsid_u2",
			Text:        "GUIDE",
			At:          t0.Add(10 * time.Second),
		})
		if err != nil || c2Res.SentCount != 1 || c2Res.Status != crm.SessionAwaitingFirstReply {
			t.Fatalf("HandleComment u2 = (%+v, %v)", c2Res, err)
		}

		// User 1: inbound DM stamped T0, processed at T0+23h59m -> ALLOWED.
		clk.Set(t0.Add(23*time.Hour + 59*time.Minute))
		dm1Res, err := eng.HandleInboundDM(ctx, "wh_dm1", "p1", "acct_1", webhook.IGMessage{
			AccountIGID: "igb_1",
			SenderIGSID: "igsid_u1",
			MID:         "mid_u1_1",
			Text:        "hello",
			At:          t0, // user message timestamp T0; now is T0+23h59m
		})
		if err != nil {
			t.Fatalf("HandleInboundDM T0+23h59m: %v", err)
		}
		if dm1Res.WindowExpired || dm1Res.SentCount != 1 || dm1Res.Status != crm.SessionActive {
			t.Fatalf("T0+23h59m should be allowed: got %+v", dm1Res)
		}

		// User 2: inbound DM stamped T0, processed at EXACT T0+24h00m -> window_expired with 0 sends!
		sendsBefore := disp.count()
		clk.Set(t0.Add(24 * time.Hour))
		dm2Res, err := eng.HandleInboundDM(ctx, "wh_dm2", "p1", "acct_1", webhook.IGMessage{
			AccountIGID: "igb_1",
			SenderIGSID: "igsid_u2",
			MID:         "mid_u2_1",
			Text:        "hello",
			At:          t0, // T0 + 24h00m == exact window close
		})
		if err != nil {
			t.Fatalf("HandleInboundDM T0+24h00m: %v", err)
		}
		if !dm2Res.WindowExpired || dm2Res.Status != crm.SessionWindowExpired || dm2Res.SentCount != 0 {
			t.Fatalf("T0+24h00m must transition to window_expired with 0 sends: got %+v", dm2Res)
		}
		if disp.count() != sendsBefore {
			t.Fatalf("dispatcher sent %d messages after 24h window closed, want 0", disp.count()-sendsBefore)
		}

		// Verify flow ID used cleanly.
		if flow.ID == "" {
			t.Fatal("expected non-empty flow ID")
		}
	})
}

// FR-319/FR-320: delay_in_window resume guard (resumeAt > window_expires_at - 5m -> window_expired with 0 sends).
func TestEngine_DelayInWindowAndResumeJob(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	t0 := testkit.T0
	clk := testkit.FixedClock(t0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	_, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Delay Flow",
		TriggerKind: crm.TriggerDMKeyword,
		TriggerConfig: crm.TriggerConfig{
			MatchMode: "contains",
			Keywords:  []string{"delay"},
		},
		EntryNodeID: "n_delay",
		Enabled:     true,
	}, crm.DAG{
		Nodes: []crm.Node{
			{ID: "n_delay", Type: crm.NodeDelayInWindow, DelaySeconds: 600, NextNodeID: "n_send"},
			{ID: "n_send", Type: crm.NodeSend, Text: "Delayed follow-up!"},
		},
	})
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}

	disp := &fakeFlowDispatcher{}
	enq := &fakeEnqueuer{}
	gate := crm.NewPolicyGate(crm.PolicyGateConfig{
		Store:       st,
		Clock:       clk,
		IGDMEnabled: true,
		AutoDMOn:    true,
	})
	eng := crm.NewEngine(crm.EngineOptions{
		Store:      st,
		Dispatcher: disp,
		Policy:     gate,
		Enqueuer:   enq,
		Clock:      clk,
	})

	// User 1: delayed 10m within 24h window, then resumes on time -> succeeds.
	r1, err := eng.HandleInboundDM(ctx, "wh_d1", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_d1",
		MID:         "mid_d1",
		Text:        "delay me",
		At:          t0,
	})
	if err != nil || r1.Status != crm.SessionDelayed {
		t.Fatalf("HandleInboundDM delay = (%+v, %v), want delayed", r1, err)
	}
	if len(enq.jobs) != 1 || enq.jobs[0].job.Kind != crm.JobKindCRMResume {
		t.Fatalf("expected 1 crm.resume job enqueued, got %+v", enq.jobs)
	}

	clk.Advance(10 * time.Minute)
	jRes := eng.HandleResumeJob(ctx, jobs.Record{
		Kind:        crm.JobKindCRMResume,
		PayloadJSON: enq.jobs[0].job.PayloadJSON,
	})
	if jRes.Outcome != jobs.OutcomeDone {
		t.Fatalf("HandleResumeJob(on time) outcome = %v, err = %v", jRes.Outcome, jRes.Err)
	}
	if disp.count() != 1 {
		t.Fatalf("disp.count() = %d, want 1", disp.count())
	}

	// User 2: delayed 10m, but worker wakes late at T0 + 23h56m (> window_expires_at - 5m) -> window_expired, 0 sends!
	t1 := clk.Now()
	r2, err := eng.HandleInboundDM(ctx, "wh_d2", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_d2",
		MID:         "mid_d2",
		Text:        "delay me",
		At:          t1,
	})
	if err != nil || r2.Status != crm.SessionDelayed {
		t.Fatalf("HandleInboundDM delay u2 = (%+v, %v)", r2, err)
	}
	payloadLate, _ := json.Marshal(crm.ResumeJobPayload{SessionID: r2.SessionID, ExpectedNodeID: "n_send"})
	clk.Set(t1.Add(23*time.Hour + 56*time.Minute))
	jLate := eng.HandleResumeJob(ctx, jobs.Record{
		Kind:        crm.JobKindCRMResume,
		PayloadJSON: payloadLate,
	})
	if jLate.Outcome != jobs.OutcomeDone {
		t.Fatalf("HandleResumeJob(late) outcome = %v", jLate.Outcome)
	}
	if disp.count() != 1 {
		t.Fatalf("late resume sent a DM (count=%d), want 0 extra sends", disp.count())
	}
	sess2, err := st.GetSessionByID(ctx, r2.SessionID)
	if err != nil || sess2.Status != crm.SessionWindowExpired {
		t.Fatalf("late resumed session = (%+v, %v), want window_expired", sess2, err)
	}
}

// FR-320 AC2: Concurrent double-tap Quick-Reply webhooks contend cleanly on dm_sessions.version CAS
// with ZERO double-sends.
func TestEngine_ConcurrentDoubleTapQuickReply_ZeroDoubleSend(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env))

	_, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Double Tap Flow",
		TriggerKind: crm.TriggerDMKeyword,
		TriggerConfig: crm.TriggerConfig{
			MatchMode: "exact",
			Keywords:  []string{"START"},
		},
		EntryNodeID: "n_qr",
		Enabled:     true,
	}, crm.DAG{
		Nodes: []crm.Node{
			{
				ID:   "n_qr",
				Type: crm.NodeQuickReplyWait,
				Text: "Tap once!",
				Buttons: []crm.QuickReplyButton{
					{Title: "Go", Payload: "tim_qr:dt:n_qr:go", NextNodeID: "n_done"},
				},
			},
			{ID: "n_done", Type: crm.NodeSend, Text: "Sent exactly once!"},
		},
	})
	if err != nil {
		t.Fatalf("UpsertFlow: %v", err)
	}

	disp := &fakeFlowDispatcher{}
	gate := crm.NewPolicyGate(crm.PolicyGateConfig{
		Store:       st,
		Clock:       clk,
		IGDMEnabled: true,
		AutoDMOn:    true,
	})
	eng := crm.NewEngine(crm.EngineOptions{
		Store:      st,
		Dispatcher: disp,
		Policy:     gate,
		Clock:      clk,
	})

	// Start session (moves to quick_reply_wait and sends 1 prompt).
	if _, err := eng.HandleInboundDM(ctx, "wh_start", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_dt",
		MID:         "mid_start",
		Text:        "START",
		At:          clk.Now(),
	}); err != nil {
		t.Fatalf("start DM: %v", err)
	}
	if disp.count() != 1 {
		t.Fatalf("expected 1 prompt send, got %d", disp.count())
	}

	// Advance past 5s pacing gap so follow-up send is allowed.
	clk.Advance(10 * time.Second)

	// Fire 4 concurrent double-tap quick-reply webhooks simultaneously.
	const workers = 4
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		mid := "mid_tap_" + string(rune('a'+i))
		go func(m string) {
			defer wg.Done()
			<-startCh
			_, _ = eng.HandleInboundDM(ctx, "wh_"+m, "p1", "acct_1", webhook.IGMessage{
				AccountIGID:       "igb_1",
				SenderIGSID:       "igsid_dt",
				MID:               m,
				Text:              "Go",
				QuickReplyPayload: "tim_qr:dt:n_qr:go",
				At:                clk.Now(),
			})
		}(mid)
	}
	close(startCh)
	wg.Wait()

	// Total sends MUST be 2 (1 initial prompt + 1 final DM), NEVER > 2!
	if got := disp.count(); got != 2 {
		t.Fatalf("concurrent double-tap produced %d total sends, want exactly 2 (1 prompt + 1 final)", got)
	}
}

// FR-319/FR-320: handoff_human writes inbox_items needs_human, emits SSE, suppresses bot triggers;
// --readonly halts immediately; duplicate comment claim blocked.
func TestEngine_HandoffSuppression_ReadOnlyHalt_DuplicateClaim(t *testing.T) {
	ctx := context.Background()
	tdb := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)
	env := newTestEnvelope()
	auditLog := audit.NewLog(tdb.DB, audit.WithClock(clk))
	st := crm.NewStore(tdb.DB, crm.WithClock(clk), crm.WithEnvelope(env), crm.WithAudit(auditLog))

	_, err := st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Handoff Flow",
		TriggerKind: crm.TriggerDMKeyword,
		TriggerConfig: crm.TriggerConfig{
			MatchMode: "contains",
			Keywords:  []string{"help"},
		},
		EntryNodeID: "n_ho",
		Enabled:     true,
	}, crm.DAG{
		Nodes: []crm.Node{
			{ID: "n_ho", Type: crm.NodeHandoffHuman, Reason: "Billing question", Message: "Connecting you with a human."},
		},
	})
	if err != nil {
		t.Fatalf("UpsertFlow handoff: %v", err)
	}

	var sseEvents []crm.HandoffSSEEvent
	disp := &fakeFlowDispatcher{}
	gate := crm.NewPolicyGate(crm.PolicyGateConfig{
		Store:       st,
		Clock:       clk,
		IGDMEnabled: true,
		AutoDMOn:    true,
	})
	eng := crm.NewEngine(crm.EngineOptions{
		Store:      st,
		Dispatcher: disp,
		Policy:     gate,
		Clock:      clk,
		OnHandoffSSE: func(_ context.Context, ev crm.HandoffSSEEvent) {
			sseEvents = append(sseEvents, ev)
		},
	})

	r1, err := eng.HandleInboundDM(ctx, "wh_ho1", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_ho",
		MID:         "mid_ho1",
		Text:        "I need help",
		At:          clk.Now(),
	})
	if err != nil || r1.Status != crm.SessionHandedOff || r1.SentCount != 1 {
		t.Fatalf("handoff result = (%+v, %v)", r1, err)
	}
	if len(sseEvents) != 1 || sseEvents[0].SessionID != r1.SessionID {
		t.Fatalf("expected 1 SSE handoff event, got %+v", sseEvents)
	}

	// Verify inbox_items row with kind='needs_human'.
	var inboxCount int
	if err := tdb.SQL().QueryRowContext(ctx,
		`SELECT COUNT(1) FROM inbox_items WHERE account_id = 'acct_1' AND kind = ?`, crm.InboxKindNeedsHuman,
	).Scan(&inboxCount); err != nil || inboxCount != 1 {
		t.Fatalf("needs_human inbox_items count = %d, err = %v", inboxCount, err)
	}

	// Subsequent DM from same user within 24h is suppressed (0 sends).
	clk.Advance(1 * time.Hour)
	rSuppressed, err := eng.HandleInboundDM(ctx, "wh_ho2", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_ho",
		MID:         "mid_ho2",
		Text:        "help again",
		At:          clk.Now(),
	})
	if err != nil || !rSuppressed.Suppressed || rSuppressed.SentCount != 0 {
		t.Fatalf("expected suppressed bot trigger after handoff, got (%+v, %v)", rSuppressed, err)
	}

	// --readonly halts immediately with 0 sends.
	roGate := crm.NewPolicyGate(crm.PolicyGateConfig{
		Store:       st,
		Clock:       clk,
		IGDMEnabled: true,
		AutoDMOn:    true,
		ReadOnly:    true,
	})
	roEng := crm.NewEngine(crm.EngineOptions{
		Store:      st,
		Dispatcher: disp,
		Policy:     roGate,
		Clock:      clk,
	})
	sendsBeforeRO := disp.count()
	roRes, err := roEng.HandleInboundDM(ctx, "wh_ro", "p1", "acct_1", webhook.IGMessage{
		AccountIGID: "igb_1",
		SenderIGSID: "igsid_other",
		MID:         "mid_ro",
		Text:        "help",
		At:          clk.Now(),
	})
	if err != nil || !roRes.Halted || disp.count() != sendsBeforeRO {
		t.Fatalf("--readonly did not halt cleanly: res=%+v err=%v", roRes, err)
	}

	// Comment already claimed by legacy autodm_rule blocks dm_flow from sending a 2nd private reply.
	_, err = st.UpsertFlow(ctx, crm.Flow{
		PrincipalID: "p1",
		AccountID:   "acct_1",
		Name:        "Comment Flow",
		TriggerKind: crm.TriggerCommentKeyword,
		TriggerConfig: crm.TriggerConfig{
			MediaID:   "*",
			MatchMode: "any",
		},
		EntryNodeID: "n_pr",
		Enabled:     true,
	}, crm.DAG{Nodes: []crm.Node{{ID: "n_pr", Type: crm.NodeSend, Text: "Private reply"}}})
	if err != nil {
		t.Fatalf("UpsertFlow comment: %v", err)
	}
	wonLegacy, err := st.ClaimPrivateReply(ctx, crm.PrivateReplyClaim{
		AccountID:      "acct_1",
		CommentID:      "cmt_shared_99",
		PrincipalID:    "p1",
		WebhookEventID: "wh_legacy_99",
		OwnerKind:      "autodm_rule",
		OwnerID:        "rule_legacy",
	})
	if err != nil || !wonLegacy {
		t.Fatalf("legacy claim failed: (%v, %v)", wonLegacy, err)
	}
	sendsBeforeDup := disp.count()
	dupRes, err := eng.HandleComment(ctx, "wh_crm_99", "p1", "acct_1", webhook.IGCommentEvent{
		AccountIGID: "igb_1",
		MediaID:     "m1",
		CommentID:   "cmt_shared_99",
		CommenterID: "igsid_new",
		Text:        "hello",
		At:          clk.Now(),
	})
	if err != nil || !dupRes.Deduped || disp.count() != sendsBeforeDup {
		t.Fatalf("duplicate comment claim was not blocked: res=%+v err=%v", dupRes, err)
	}
}
