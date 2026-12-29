package publish_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type engagementAuditHook struct {
	log *audit.Log
}

func (h engagementAuditHook) RecordOpEvent(ctx context.Context, ev ops.AuditEvent) error {
	_, err := h.log.Append(ctx, audit.Entry{
		PrincipalID: ev.PrincipalID,
		Actor:       ev.Actor,
		Action:      "op." + string(ev.ToPhase),
		Target:      ev.OpID,
		OpID:        ev.OpID,
		Detail: map[string]any{
			"from":     string(ev.FromPhase),
			"to":       string(ev.ToPhase),
			"media_id": ev.Detail.MediaID,
			"reason":   ev.Detail.Reason,
		},
	})
	return err
}

type igEngagementTestEnv struct {
	db         *store.DB
	clk        *testkit.Clock
	codes      *confirm.Codes
	ops        *ops.Service
	exec       *publish.Executor
	reconciler *publish.Reconciler
	auditLog   *audit.Log
	acctID     string
}

func newIGEngagementEnv(t *testing.T, handler http.Handler) *igEngagementTestEnv {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	clk := testkit.FixedClock(now)
	db := testkit.NewDB(t, store.WithClock(clk)).DB
	idg := testkit.SeqIDGen()
	secReg := obs.NewSecretRegistry()
	auditLog := audit.NewLog(db, audit.WithClock(clk), audit.WithRegistry(secReg))
	hook := engagementAuditHook{log: auditLog}
	notifier := &testkit.RecordingNotifier{}

	key := make([]byte, secrets.KEKSize)
	for i := range key {
		key[i] = 0x7A
	}
	codes := confirm.NewCodes(db, clk, key, secReg)

	opsSvc := ops.New(db, clk, idg, nil,
		ops.WithNotifier(notifier),
		ops.WithCodes(codes),
		ops.WithAuditHook(hook),
	)

	prof, _ := instagram.ProfileFor(domain.AuthUnified)
	igClient := instagram.NewClient(instagram.ClientConfig{
		Doer:     srv.Client(),
		Profile:  prof,
		Token:    "tok_eng_test",
		IGUserID: "igb_1",
		BaseURL:  srv.URL,
		Clock:    clk,
	})
	factory := func(_ context.Context, _ string) (instagram.Client, error) {
		return igClient, nil
	}

	exec := publish.NewExecutor(publish.ExecutorDeps{
		DB:              db,
		IGClientFactory: factory,
		Clock:           clk,
		Notifier:        notifier,
		AuditHook:       hook,
	})

	rec := publish.NewReconciler(publish.ReconcilerDeps{
		DB:              db,
		IGClientFactory: factory,
		Clock:           clk,
		Notifier:        notifier,
		AuditHook:       hook,
	})

	return &igEngagementTestEnv{
		db:         db,
		clk:        clk,
		codes:      codes,
		ops:        opsSvc,
		exec:       exec,
		reconciler: rec,
		auditLog:   auditLog,
		acctID:     "acct_ig_1",
	}
}

func (e *igEngagementTestEnv) prepareAndApprove(t *testing.T, intent domain.Intent) (domain.Operation, confirm.Approval) {
	t.Helper()
	ctx := context.Background()
	op, err := e.ops.Prepare(ctx, ops.PrepareInput{
		Principal: testPrincipal,
		AccountID: e.acctID,
		Intent:    intent,
		Preview:   "test preview",
		Actor:     ops.ActorAgent,
	})
	if err != nil {
		t.Fatalf("Prepare(%s): %v", intent.Kind(), err)
	}
	approval := testkit.ApproveViaToolCode(t, e.codes, op)
	approved, err := e.ops.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("Approve(%s): %v", op.ID, err)
	}
	return approved, approval
}

func verifyAuditChain(t *testing.T, db *store.DB) {
	t.Helper()
	n, firstBad, err := audit.Verify(context.Background(), db)
	if err != nil {
		t.Fatalf("audit.Verify failed (n=%d, firstBad=%d): %v", n, firstBad, err)
	}
	if n == 0 {
		t.Errorf("expected >0 audit entries, got 0")
	}
}

func TestExecuteIGPrivateReply_WindowAndSuccess(t *testing.T) {
	t.Run("within-7d-succeeds", func(t *testing.T) {
		var postCalls atomic.Int32
		env := newIGEngagementEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igb_1" {
				_, _ = w.Write([]byte(`{"id":"igb_1","username":"biz_acct"}`))
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igc_fresh" {
				_, _ = w.Write([]byte(`{"id":"igc_fresh","text":"link please","username":"fan","timestamp":"2026-12-28T12:00:00+0000"}`))
				return
			}
			if r.Method == http.MethodPost && r.URL.Path == "/v22.0/igb_1/messages" {
				postCalls.Add(1)
				body, _ := io.ReadAll(r.Body)
				var payload map[string]any
				_ = json.Unmarshal(body, &payload)
				recip, _ := payload["recipient"].(map[string]any)
				if recip["comment_id"] != "igc_fresh" {
					t.Errorf("recipient.comment_id = %v, want igc_fresh", recip["comment_id"])
				}
				_, _ = w.Write([]byte(`{"recipient_id":"igsid_100","message_id":"mid_priv_1"}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))

		_, approval := env.prepareAndApprove(t, domain.IGPrivateReply{
			AccountID: domain.AccountID(env.acctID),
			CommentID: "igc_fresh",
			Text:      "Here is the link!",
		})

		finalOp, err := env.exec.ExecuteIGEngagement(context.Background(), approval)
		if err != nil {
			t.Fatalf("ExecuteIGEngagement: %v", err)
		}
		if finalOp.Phase != domain.PUBLISHED || finalOp.MediaID != "mid_priv_1" {
			t.Fatalf("finalOp = phase:%s media_id:%s, want PUBLISHED/mid_priv_1", finalOp.Phase, finalOp.MediaID)
		}
		if postCalls.Load() != 1 {
			t.Errorf("postCalls = %d, want 1", postCalls.Load())
		}
		verifyAuditChain(t, env.db)
	})

	t.Run("older-than-7d-rejected-before-post", func(t *testing.T) {
		var postCalls atomic.Int32
		env := newIGEngagementEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igb_1" {
				_, _ = w.Write([]byte(`{"id":"igb_1","username":"biz_acct"}`))
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igc_old" {
				// 8 days before 2026-12-29T12:00:00Z
				_, _ = w.Write([]byte(`{"id":"igc_old","text":"old comment","username":"fan","timestamp":"2026-12-21T11:59:59+0000"}`))
				return
			}
			if r.Method == http.MethodPost {
				postCalls.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
		}))

		_, approval := env.prepareAndApprove(t, domain.IGPrivateReply{
			AccountID: domain.AccountID(env.acctID),
			CommentID: "igc_old",
			Text:      "Too late",
		})

		finalOp, err := env.exec.ExecuteIGEngagement(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected policy_violation error, got nil (phase=%s)", finalOp.Phase)
		}
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodePolicyViolation || e.Details["reason"] != "private_reply_window_closed" {
			t.Fatalf("err = %v, want policy_violation(private_reply_window_closed)", err)
		}
		if postCalls.Load() != 0 {
			t.Errorf("postCalls = %d, want 0", postCalls.Load())
		}
	})
}

func TestExecuteIGToggleComments(t *testing.T) {
	var gotEnabled string
	env := newIGEngagementEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v22.0/igm_42" {
			gotEnabled = r.URL.Query().Get("comment_enabled")
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))

	_, approval := env.prepareAndApprove(t, domain.IGToggleComments{
		AccountID:      domain.AccountID(env.acctID),
		MediaID:        "igm_42",
		CommentEnabled: false,
	})

	finalOp, err := env.exec.ExecuteIGEngagement(context.Background(), approval)
	if err != nil {
		t.Fatalf("ExecuteIGEngagement: %v", err)
	}
	if finalOp.Phase != domain.PUBLISHED || gotEnabled != "false" {
		t.Fatalf("phase=%s gotEnabled=%q, want PUBLISHED/false", finalOp.Phase, gotEnabled)
	}
	verifyAuditChain(t, env.db)
}

func TestExecuteIGDeleteMedia_U35PostErrorProbe(t *testing.T) {
	var deleteCalls, getCalls atomic.Int32
	env := newIGEngagementEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete && r.URL.Path == "/v22.0/igm_u35" {
			deleteCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"An unexpected error has occurred","type":"OAuthException","code":2}}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igm_u35" {
			getCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported get request. Object with ID 'igm_u35' does not exist","type":"GraphMethodException","code":100,"error_subcode":33}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))

	_, approval := env.prepareAndApprove(t, domain.IGDeleteMedia{
		AccountID: domain.AccountID(env.acctID),
		MediaID:   "igm_u35",
	})

	finalOp, err := env.exec.ExecuteIGEngagement(context.Background(), approval)
	if err != nil {
		t.Fatalf("ExecuteIGEngagement(U35): %v", err)
	}
	if finalOp.Phase != domain.PUBLISHED {
		t.Fatalf("phase = %s, want PUBLISHED", finalOp.Phase)
	}
	res := publish.ParseIGDeleteMediaResult(finalOp)
	if !res.Deleted || !res.AlreadyAbsent || !res.U35Verified {
		t.Errorf("delete result = %+v, want Deleted=true AlreadyAbsent=true U35Verified=true", res)
	}
	if deleteCalls.Load() != 1 || getCalls.Load() != 1 {
		t.Errorf("calls: DELETE=%d GET=%d, want 1/1", deleteCalls.Load(), getCalls.Load())
	}
	verifyAuditChain(t, env.db)
}

func TestExecuteIGCollabRespond(t *testing.T) {
	var gotAccept any
	env := newIGEngagementEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v22.0/igb_1" {
			_, _ = w.Write([]byte(`{"id":"igb_1","username":"biz_acct"}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v22.0/igb_1/collaboration_invites" {
			body, _ := io.ReadAll(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)
			gotAccept = payload["accept"]
			_, _ = w.Write([]byte(`{"success":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))

	_, approval := env.prepareAndApprove(t, domain.IGCollabRespond{
		AccountID: domain.AccountID(env.acctID),
		MediaID:   "igm_collab_1",
		Accept:    true,
	})

	finalOp, err := env.exec.ExecuteIGEngagement(context.Background(), approval)
	if err != nil {
		t.Fatalf("ExecuteIGEngagement: %v", err)
	}
	if finalOp.Phase != domain.PUBLISHED || gotAccept != true {
		t.Fatalf("phase=%s gotAccept=%v, want PUBLISHED/true", finalOp.Phase, gotAccept)
	}
	verifyAuditChain(t, env.db)
}
