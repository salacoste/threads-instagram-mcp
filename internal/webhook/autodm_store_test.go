package webhook_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

func openAutoDMTestDB(t *testing.T) *store.DB {
	t.Helper()
	ctx := context.Background()
	dbURL := testkit.DBURL(t)
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("store.Open(%q): %v", dbURL, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	return db
}

type sentDMCall struct {
	AccountID string
	CommentID string
	Text      string
}

type sentReplyCall struct {
	AccountID string
	CommentID string
	Text      string
}

type stubAutoDMDispatcher struct {
	mu      sync.Mutex
	dms     []sentDMCall
	replies []sentReplyCall
	dmErr   error
}

func (d *stubAutoDMDispatcher) SendPrivateReply(_ context.Context, accountID, commentID, text string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.dmErr != nil {
		return "", d.dmErr
	}
	d.dms = append(d.dms, sentDMCall{AccountID: accountID, CommentID: commentID, Text: text})
	return "mid_auto_" + commentID, nil
}

func (d *stubAutoDMDispatcher) ReplyComment(_ context.Context, accountID, commentID, text string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.replies = append(d.replies, sentReplyCall{AccountID: accountID, CommentID: commentID, Text: text})
	return "rep_auto_" + commentID, nil
}

func (d *stubAutoDMDispatcher) DMCalls() []sentDMCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]sentDMCall, len(d.dms))
	copy(out, d.dms)
	return out
}

func (d *stubAutoDMDispatcher) ReplyCalls() []sentReplyCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]sentReplyCall, len(d.replies))
	copy(out, d.replies)
	return out
}

type stubAutoDMBreaker struct {
	err error
}

func (b stubAutoDMBreaker) Check(_ context.Context, _ string, _ domain.Bucket) error {
	return b.err
}

func signWebhookBody(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestAutoDMStore_CRUDAndPrincipalIsolation(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	st := webhook.NewAutoDMStore(db, clk, idgen.NewULID(clk, nil))

	created, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID:          "prn_a",
		AccountID:            "acc_ig_1",
		MediaID:              "media_100",
		MatchMode:            "word",
		Keywords:             []string{"guide", "link"},
		Exclude:              []string{"spam"},
		DMTemplates:          []string{"Here is your link!"},
		PublicReplyTemplates: []string{"Sent you a DM!"},
		Enabled:              true,
	})
	if err != nil {
		t.Fatalf("UpsertRule(create): %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected generated rule ID")
	}

	got, err := st.GetRule(ctx, "prn_a", created.ID)
	if err != nil {
		t.Fatalf("GetRule(prn_a): %v", err)
	}
	if got.MediaID != "media_100" || got.MatchMode != "word" || !got.Enabled {
		t.Fatalf("unexpected rule: %+v", got)
	}

	// Principal B cannot read, list, update, or delete Principal A's rule.
	if _, err := st.GetRule(ctx, "prn_b", created.ID); err == nil {
		t.Fatal("expected NotFound for prn_b GetRule")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Fatalf("expected CodeNotFound, got %v", err)
	}

	listB, err := st.ListRules(ctx, "prn_b", "acc_ig_1")
	if err != nil {
		t.Fatalf("ListRules(prn_b): %v", err)
	}
	if len(listB) != 0 {
		t.Fatalf("expected 0 rules for prn_b, got %d", len(listB))
	}

	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		ID:          created.ID,
		PrincipalID: "prn_b",
		AccountID:   "acc_ig_1",
		MediaID:     "*",
		MatchMode:   "any",
		DMTemplates: []string{"Hijack"},
		Enabled:     true,
	}); err == nil {
		t.Fatal("expected cross-principal UpsertRule to fail")
	}

	deletedB, err := st.DeleteRule(ctx, "prn_b", created.ID)
	if err != nil {
		t.Fatalf("DeleteRule(prn_b): %v", err)
	}
	if deletedB {
		t.Fatal("prn_b must not delete prn_a rule")
	}

	// Update by prn_a succeeds.
	clk.Advance(time.Minute)
	updated, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		ID:          created.ID,
		PrincipalID: "prn_a",
		AccountID:   "acc_ig_1",
		MediaID:     "*",
		MatchMode:   "contains",
		Keywords:    []string{"promo"},
		DMTemplates: []string{"Updated template"},
		Enabled:     false,
	})
	if err != nil {
		t.Fatalf("UpsertRule(update): %v", err)
	}
	if updated.MediaID != "*" || updated.Enabled {
		t.Fatalf("unexpected updated rule: %+v", updated)
	}

	deletedA, err := st.DeleteRule(ctx, "prn_a", created.ID)
	if err != nil || !deletedA {
		t.Fatalf("DeleteRule(prn_a) = (%v, %v), want (true, nil)", deletedA, err)
	}
}

func TestAutoDM_ReplayCommentOrEventFiresOnce(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	st := webhook.NewAutoDMStore(db, clk, ids)
	disp := &stubAutoDMDispatcher{}

	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID: "local",
		AccountID:   "acc_ig_1",
		MediaID:     "media_1",
		MatchMode:   "word",
		Keywords:    []string{"link"},
		DMTemplates: []string{"Here is your link!"},
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	eval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
		Store:      st,
		Dispatcher: disp,
		Clock:      clk,
		IDs:        ids,
		Enabled:    true,
	})

	comment := webhook.IGCommentEvent{
		AccountIGID: "igb_1",
		MediaID:     "media_1",
		CommentID:   "cmt_001",
		CommenterID: "usr_001",
		Text:        "Please send the LINK!",
	}

	// First delivery fires 1 DM.
	res1, err := eval.EvaluateComment(ctx, "wh_ev_1", "local", "acc_ig_1", comment)
	if err != nil {
		t.Fatalf("EvaluateComment[1]: %v", err)
	}
	if res1.Sent != 1 {
		t.Fatalf("res1.Sent = %d, want 1", res1.Sent)
	}

	// Advance clock past pacing window so dedup (not pacing) is what blocks replays.
	clk.Advance(10 * time.Second)

	// Replay same comment_id with new webhook_event_id -> UNIQUE(rule_id, comment_id) blocks it.
	res2, err := eval.EvaluateComment(ctx, "wh_ev_2", "local", "acc_ig_1", comment)
	if err != nil {
		t.Fatalf("EvaluateComment[2]: %v", err)
	}
	if res2.Sent != 0 || res2.Deduped != 1 {
		t.Fatalf("res2 = %+v, want Sent=0 Deduped=1", res2)
	}

	// Replay same webhook_event_id with different comment_id & commenter_id -> UNIQUE(webhook_event_id) blocks it.
	clk.Advance(10 * time.Second)
	comment2 := webhook.IGCommentEvent{
		AccountIGID: "igb_1",
		MediaID:     "media_1",
		CommentID:   "cmt_002",
		CommenterID: "usr_002",
		Text:        "link please",
	}
	res3, err := eval.EvaluateComment(ctx, "wh_ev_1", "local", "acc_ig_1", comment2)
	if err != nil {
		t.Fatalf("EvaluateComment[3]: %v", err)
	}
	if res3.Sent != 0 || res3.Deduped != 1 {
		t.Fatalf("res3 = %+v, want Sent=0 Deduped=1", res3)
	}

	if got := len(disp.DMCalls()); got != 1 {
		t.Fatalf("total DM sends = %d, want 1", got)
	}
}

func TestAutoDM_SameCommenterSameMediaFiresOnce(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	st := webhook.NewAutoDMStore(db, clk, ids)
	disp := &stubAutoDMDispatcher{}

	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID: "local",
		AccountID:   "acc_ig_1",
		MediaID:     "*",
		MatchMode:   "contains",
		Keywords:    []string{"send"},
		DMTemplates: []string{"DM sent!"},
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	eval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
		Store:      st,
		Dispatcher: disp,
		Clock:      clk,
		IDs:        ids,
		Enabled:    true,
	})

	// First comment from usr_1 on media_A -> fires.
	r1, err := eval.EvaluateComment(ctx, "wh_1", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_A",
		CommentID:   "cmt_1",
		CommenterID: "usr_1",
		Text:        "send it!",
	})
	if err != nil || r1.Sent != 1 {
		t.Fatalf("r1 = (%+v, %v), want Sent=1", r1, err)
	}

	// Second comment from same usr_1 on same media_A (new comment_id + new webhook_event_id, after 10s) -> deduped!
	clk.Advance(10 * time.Second)
	r2, err := eval.EvaluateComment(ctx, "wh_2", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_A",
		CommentID:   "cmt_2",
		CommenterID: "usr_1",
		Text:        "send again!",
	})
	if err != nil || r2.Sent != 0 || r2.Deduped != 1 {
		t.Fatalf("r2 = (%+v, %v), want Sent=0 Deduped=1", r2, err)
	}

	// Same usr_1 commenting on a DIFFERENT media_B -> allowed!
	clk.Advance(10 * time.Second)
	r3, err := eval.EvaluateComment(ctx, "wh_3", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_B",
		CommentID:   "cmt_3",
		CommenterID: "usr_1",
		Text:        "send for reel B!",
	})
	if err != nil || r3.Sent != 1 {
		t.Fatalf("r3 = (%+v, %v), want Sent=1", r3, err)
	}

	if got := len(disp.DMCalls()); got != 2 {
		t.Fatalf("total DM sends = %d, want 2", got)
	}
}

func TestAutoDM_PerAccountFiveSecondPacing(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	st := webhook.NewAutoDMStore(db, clk, ids)
	disp := &stubAutoDMDispatcher{}

	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID: "local",
		AccountID:   "acc_ig_1",
		MediaID:     "media_1",
		MatchMode:   "any",
		DMTemplates: []string{"Thanks for commenting!"},
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	eval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
		Store:      st,
		Dispatcher: disp,
		Clock:      clk,
		IDs:        ids,
		Enabled:    true,
	})

	// Commenter A at t0 -> fires immediately.
	r1, err := eval.EvaluateComment(ctx, "wh_p1", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_1",
		CommentID:   "cmt_p1",
		CommenterID: "usr_A",
		Text:        "hello!",
	})
	if err != nil || r1.Sent != 1 {
		t.Fatalf("r1 = (%+v, %v), want Sent=1", r1, err)
	}

	// Commenter B at t0 + 2s (< 5s pacing) -> paced (NOT sent).
	clk.Advance(2 * time.Second)
	r2, err := eval.EvaluateComment(ctx, "wh_p2", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_1",
		CommentID:   "cmt_p2",
		CommenterID: "usr_B",
		Text:        "me too!",
	})
	if err != nil || r2.Sent != 0 || r2.Paced != 1 {
		t.Fatalf("r2 = (%+v, %v), want Sent=0 Paced=1", r2, err)
	}
	if got := len(disp.DMCalls()); got != 1 {
		t.Fatalf("DM calls at +2s = %d, want 1", got)
	}

	// Advance +3s (total +5s since t0) -> Commenter B now fires!
	clk.Advance(3 * time.Second)
	r3, err := eval.EvaluateComment(ctx, "wh_p2", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_1",
		CommentID:   "cmt_p2",
		CommenterID: "usr_B",
		Text:        "me too!",
	})
	if err != nil || r3.Sent != 1 {
		t.Fatalf("r3 = (%+v, %v), want Sent=1", r3, err)
	}
	if got := len(disp.DMCalls()); got != 2 {
		t.Fatalf("DM calls at +5s = %d, want 2", got)
	}
}

func TestAutoDM_UnsignedWebhookRejected401(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	auditLog := audit.NewLog(db, audit.WithClock(clk))
	sched := jobs.New(db, clk, ids, jobs.DefaultConfig())

	// Seed IG account.
	_, err := db.SQL().ExecContext(ctx, `
INSERT INTO accounts (id, principal_id, platform, meta_user_id, handle, auth_profile, is_default, status)
VALUES ('acc_ig_1', 'local', 'instagram', 'igb_1', 'biz_ig', 'unified', 1, 'active')`)
	if err != nil {
		t.Fatalf("seed ig account: %v", err)
	}

	st := webhook.NewAutoDMStore(db, clk, ids)
	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID:          "local",
		AccountID:            "acc_ig_1",
		MediaID:              "media_99",
		MatchMode:            "word",
		Keywords:             []string{"recipe"},
		DMTemplates:          []string{"Here is the recipe!"},
		PublicReplyTemplates: []string{"Check your DMs!"},
		Enabled:              true,
	}); err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	disp := &stubAutoDMDispatcher{}
	eval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
		Store:      st,
		Dispatcher: disp,
		Audit:      auditLog,
		Clock:      clk,
		IDs:        ids,
		Enabled:    true,
	})

	sched.Register(jobs.KindWebhookProcess, webhook.NewProcessHandlerWithAutoDM(webhook.ProcessDeps{
		DB:          db,
		Audit:       auditLog,
		Clock:       clk,
		IDs:         ids,
		IGDMEnabled: true,
	}, eval))

	sink := webhook.NewSinkWithOptions(db, clk, sched, nil, webhook.SinkOptions{IGDMEnabled: true})
	secret := []byte("test_meta_app_secret_123")
	handler := webhook.NewPostHandler(webhook.PostDeps{
		Secrets: webhook.SecretSourceFunc(func(_ context.Context, _ webhook.Platform) ([]byte, error) {
			return secret, nil
		}),
		Sink:  sink,
		Audit: auditLog,
		Clock: clk,
	})

	payload := []byte(`{"object":"instagram","entry":[{"id":"igb_1","time":1796126100,"changes":[{"field":"comments","value":{"id":"cmt_sig_1","text":"Send the recipe please!","from":{"id":"usr_sig_1","username":"alice"},"media":{"id":"media_99"}}}]}]}`)

	// 1. Unsigned request -> HTTP 401 and 0 AutoDMs fired.
	reqBad := httptest.NewRequest(http.MethodPost, "/webhooks/instagram", bytes.NewReader(payload))
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook status = %d, want 401", recBad.Code)
	}
	if _, err := sched.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce(after unsigned): %v", err)
	}
	if got := len(disp.DMCalls()); got != 0 {
		t.Fatalf("DM calls after unsigned webhook = %d, want 0", got)
	}

	// 2. Properly signed request -> HTTP 200 and 1 AutoDM + 1 public reply fired.
	reqOK := httptest.NewRequest(http.MethodPost, "/webhooks/instagram", bytes.NewReader(payload))
	reqOK.Header.Set("X-Hub-Signature-256", signWebhookBody(secret, payload))
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("signed webhook status = %d, want 200", recOK.Code)
	}
	if _, err := sched.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce(after signed): %v", err)
	}
	if got := len(disp.DMCalls()); got != 1 {
		t.Fatalf("DM calls after signed webhook = %d, want 1", got)
	}
	if got := len(disp.ReplyCalls()); got != 1 {
		t.Fatalf("public reply calls after signed webhook = %d, want 1", got)
	}
}

func TestAutoDM_SafetyHaltsReadOnlyDisabledBreaker(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	st := webhook.NewAutoDMStore(db, clk, ids)

	if _, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID: "local",
		AccountID:   "acc_ig_1",
		MediaID:     "*",
		MatchMode:   "any",
		DMTemplates: []string{"Hello!"},
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	comment := webhook.IGCommentEvent{
		MediaID:     "media_1",
		CommentID:   "cmt_halt_1",
		CommenterID: "usr_halt_1",
		Text:        "hi!",
	}

	cases := []struct {
		name string
		opts webhook.AutoDMOptions
	}{
		{
			name: "readonly_true",
			opts: webhook.AutoDMOptions{
				Store:    st,
				Clock:    clk,
				IDs:      ids,
				Enabled:  true,
				ReadOnly: true,
			},
		},
		{
			name: "enabled_false",
			opts: webhook.AutoDMOptions{
				Store:    st,
				Clock:    clk,
				IDs:      ids,
				Enabled:  false,
				ReadOnly: false,
			},
		},
		{
			name: "breaker_open",
			opts: webhook.AutoDMOptions{
				Store:   st,
				Clock:   clk,
				IDs:     ids,
				Enabled: true,
				Breaker: stubAutoDMBreaker{err: errors.New("circuit_open")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			disp := &stubAutoDMDispatcher{}
			tc.opts.Dispatcher = disp
			eval := webhook.NewAutoDMEvaluator(tc.opts)
			res, err := eval.EvaluateComment(ctx, "wh_"+tc.name, "local", "acc_ig_1", comment)
			if err != nil {
				t.Fatalf("EvaluateComment: %v", err)
			}
			if !res.Halted || res.Sent != 0 {
				t.Fatalf("res = %+v, want Halted=true Sent=0", res)
			}
			if got := len(disp.DMCalls()); got != 0 {
				t.Fatalf("DM calls = %d, want 0", got)
			}
		})
	}
}

func TestAutoDM_TemplateRotationAndExclude(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(t0)
	db := openAutoDMTestDB(t)
	ids := idgen.NewULID(clk, nil)
	st := webhook.NewAutoDMStore(db, clk, ids)
	disp := &stubAutoDMDispatcher{}

	rule, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		PrincipalID:          "local",
		AccountID:            "acc_ig_1",
		MediaID:              "media_rot",
		MatchMode:            "word",
		Keywords:             []string{"info"},
		Exclude:              []string{"spam", "no thanks"},
		DMTemplates:          []string{"Template 0", "Template 1", "Template 2"},
		PublicReplyTemplates: []string{"Reply A", "Reply B"},
		Enabled:              true,
	})
	if err != nil {
		t.Fatalf("UpsertRule: %v", err)
	}

	eval := webhook.NewAutoDMEvaluator(webhook.AutoDMOptions{
		Store:      st,
		Dispatcher: disp,
		Clock:      clk,
		IDs:        ids,
		Enabled:    true,
	})

	// Excluded comment does NOT fire even though it contains keyword "info".
	resExcl, err := eval.EvaluateComment(ctx, "wh_excl", "local", "acc_ig_1", webhook.IGCommentEvent{
		MediaID:     "media_rot",
		CommentID:   "cmt_excl",
		CommenterID: "usr_excl",
		Text:        "info please, no thanks actually",
	})
	if err != nil {
		t.Fatalf("EvaluateComment(exclude): %v", err)
	}
	if resExcl.Matched != 0 || resExcl.Sent != 0 {
		t.Fatalf("excluded comment should not match: %+v", resExcl)
	}

	// 4 distinct commenters spaced by 5s cycle through 3 DM templates and 2 reply templates.
	wantDMs := []string{"Template 0", "Template 1", "Template 2", "Template 0"}
	wantReplies := []string{"Reply A", "Reply B", "Reply A", "Reply B"}
	for i := 0; i < 4; i++ {
		if i > 0 {
			clk.Advance(5 * time.Second)
		}
		res, err := eval.EvaluateComment(ctx, "wh_rot_"+string(rune('0'+i)), "local", "acc_ig_1", webhook.IGCommentEvent{
			MediaID:     "media_rot",
			CommentID:   "cmt_rot_" + string(rune('0'+i)),
			CommenterID: "usr_rot_" + string(rune('0'+i)),
			Text:        "Send me INFO!",
		})
		if err != nil || res.Sent != 1 {
			t.Fatalf("iter %d: res=(%+v, %v), want Sent=1", i, res, err)
		}
	}

	dms := disp.DMCalls()
	if len(dms) != 4 {
		t.Fatalf("len(dms) = %d, want 4", len(dms))
	}
	for i, want := range wantDMs {
		if dms[i].Text != want {
			t.Errorf("dms[%d].Text = %q, want %q", i, dms[i].Text, want)
		}
	}

	replies := disp.ReplyCalls()
	if len(replies) != 4 {
		t.Fatalf("len(replies) = %d, want 4", len(replies))
	}
	for i, want := range wantReplies {
		if replies[i].Text != want {
			t.Errorf("replies[%d].Text = %q, want %q", i, replies[i].Text, want)
		}
	}

	// Verify counters persisted in ig_autodm_rules.
	after, err := st.GetRule(ctx, "local", rule.ID)
	if err != nil {
		t.Fatalf("GetRule(after): %v", err)
	}
	if after.MatchedCount != 4 || after.SentCount != 4 || after.LastFiredAt == "" {
		t.Fatalf("unexpected counters: matched=%d sent=%d last_fired_at=%q", after.MatchedCount, after.SentCount, after.LastFiredAt)
	}
}

func TestMatchComment_ModesAndBoundaries(t *testing.T) {
	cases := []struct {
		name string
		rule webhook.AutoDMRule
		text string
		want bool
	}{
		{
			name: "any_non_empty",
			rule: webhook.AutoDMRule{MatchMode: "any"},
			text: "Hello!",
			want: true,
		},
		{
			name: "any_empty",
			rule: webhook.AutoDMRule{MatchMode: "any"},
			text: "   ",
			want: false,
		},
		{
			name: "contains_case_insensitive",
			rule: webhook.AutoDMRule{MatchMode: "contains", Keywords: []string{"discount"}},
			text: "Got a DISCOUNTcode?",
			want: true,
		},
		{
			name: "word_boundary_blocks_substring",
			rule: webhook.AutoDMRule{MatchMode: "word", Keywords: []string{"price"}},
			text: "These prices are great",
			want: false,
		},
		{
			name: "word_boundary_matches_second_occurrence",
			rule: webhook.AutoDMRule{MatchMode: "word", Keywords: []string{"price"}},
			text: "These prices — what is the PRICE?",
			want: true,
		},
		{
			name: "exact_trimmed_case_insensitive",
			rule: webhook.AutoDMRule{MatchMode: "exact", Keywords: []string{"yes"}},
			text: "  YES  ",
			want: true,
		},
		{
			name: "exact_rejects_extra_words",
			rule: webhook.AutoDMRule{MatchMode: "exact", Keywords: []string{"yes"}},
			text: "yes please",
			want: false,
		},
		{
			name: "exclude_overrides_any",
			rule: webhook.AutoDMRule{MatchMode: "any", Exclude: []string{"stop"}},
			text: "please STOP messaging",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := webhook.MatchComment(tc.rule, tc.text); got != tc.want {
				t.Errorf("MatchComment(%+v, %q) = %v, want %v", tc.rule, tc.text, got, tc.want)
			}
		})
	}
}
