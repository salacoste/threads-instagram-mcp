package confirm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type studioHarness struct {
	db       *testkit.DB
	clk      *testkit.Clock
	idg      *testkit.IDGen
	auditLog *audit.Log
	opsSvc   *ops.Service
	sched    *jobs.Scheduler
	codec    confirm.StateCodec
	decider  *confirm.StudioDecider
}

func newStudioHarness(t *testing.T) *studioHarness {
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
	codec := confirm.NewStateCodec(bytes.Repeat([]byte{0x55}, 32))

	decider := &confirm.StudioDecider{
		DB:         db.DB,
		Ops:        opsSvc,
		Jobs:       sched,
		Audit:      auditLog,
		Clock:      clk,
		GrantCodec: &codec,
	}
	return &studioHarness{
		db:       db,
		clk:      clk,
		idg:      idg,
		auditLog: auditLog,
		opsSvc:   opsSvc,
		sched:    sched,
		codec:    codec,
		decider:  decider,
	}
}

func (h *studioHarness) prepare(t *testing.T, principal string, intent domain.Intent, preview string) domain.Operation {
	t.Helper()
	op, err := h.opsSvc.Prepare(context.Background(), ops.PrepareInput{
		Principal: principal,
		AccountID: "acc_0001",
		Intent:    intent,
		Preview:   preview,
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return op
}

func TestStudioDecider_ApproveHappyPath(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "Hello Studio"}, "Post: Hello Studio")

	got, jobID, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_human_1",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "approve",
	})
	if err != nil {
		t.Fatalf("Decide(approve): %v", err)
	}
	if got.Phase != domain.APPROVED {
		t.Fatalf("phase = %s, want APPROVED", got.Phase)
	}
	if got.ConfirmChannel != string(confirm.ChannelWebStudio) {
		t.Fatalf("confirm_channel = %q, want %q", got.ConfirmChannel, confirm.ChannelWebStudio)
	}
	if jobID == "" {
		t.Fatalf("expected execute_approved jobID, got empty")
	}

	rec, err := h.sched.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("sched.Get(%s): %v", jobID, err)
	}
	if rec.Kind != jobs.KindExecuteApproved || rec.State != jobs.StatePending {
		t.Fatalf("job = (%s, %s), want (execute_approved, pending)", rec.Kind, rec.State)
	}

	// Verify the sealed grant inside the enqueued job opens cleanly back into a valid Approval.
	var payload struct {
		OpID  string                 `json:"op_id"`
		Grant confirm.ScheduledGrant `json:"grant"`
	}
	if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil {
		t.Fatalf("unmarshal job payload: %v", err)
	}
	approval, err := confirm.OpenApproved(&h.codec, payload.Grant, got, h.clk.Now())
	if err != nil {
		t.Fatalf("OpenApproved: %v", err)
	}
	if !approval.Valid() || approval.Channel() != string(confirm.ChannelWebStudio) {
		t.Fatalf("approval = (valid=%v, ch=%q), want (true, web_studio)", approval.Valid(), approval.Channel())
	}

	// Verify audit chain integrity.
	n, bad, err := audit.Verify(ctx, h.db.DB)
	if err != nil || bad != 0 || n == 0 {
		t.Fatalf("audit.Verify = (n=%d, bad=%d, err=%v)", n, bad, err)
	}
}

func TestStudioDecider_RejectHappyPath(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "Cancel me"}, "Post: Cancel me")

	got, jobID, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_human_1",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "reject",
	})
	if err != nil {
		t.Fatalf("Decide(reject): %v", err)
	}
	if got.Phase != domain.CANCELLED {
		t.Fatalf("phase = %s, want CANCELLED", got.Phase)
	}
	if jobID != "" {
		t.Fatalf("expected empty jobID on reject, got %s", jobID)
	}
}

func TestStudioDecider_ScheduleAndReschedule(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "Scheduled post"}, "Post: Scheduled post")

	runAt1 := h.clk.Now().Add(2 * time.Hour)
	scheduled, jobID1, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_human_1",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "schedule",
		ScheduleAt:     runAt1,
	})
	if err != nil {
		t.Fatalf("Decide(schedule): %v", err)
	}
	if scheduled.Phase != domain.SCHEDULED || jobID1 == "" {
		t.Fatalf("scheduled = (%s, %s), want SCHEDULED + jobID", scheduled.Phase, jobID1)
	}

	// Reschedule to +48h: old job must be cancelled, new job created with updated grant.
	runAt2 := h.clk.Now().Add(48 * time.Hour)
	rescheduled, jobID2, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_human_1",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "reschedule",
		ScheduleAt:     runAt2,
	})
	if err != nil {
		t.Fatalf("Decide(reschedule): %v", err)
	}
	if rescheduled.Phase != domain.SCHEDULED {
		t.Fatalf("rescheduled phase = %s, want SCHEDULED", rescheduled.Phase)
	}
	if jobID2 == "" || jobID2 == jobID1 {
		t.Fatalf("expected distinct new jobID, got %q (old=%q)", jobID2, jobID1)
	}

	oldRec, err := h.sched.Get(ctx, jobID1)
	if err != nil {
		t.Fatalf("sched.Get(old): %v", err)
	}
	if oldRec.State != jobs.StateCancelled {
		t.Fatalf("old job state = %s, want cancelled", oldRec.State)
	}

	newRec, err := h.sched.Get(ctx, jobID2)
	if err != nil {
		t.Fatalf("sched.Get(new): %v", err)
	}
	if newRec.State != jobs.StatePending || !newRec.RunAt.Equal(runAt2.UTC()) {
		t.Fatalf("new job = (%s, %s), want (pending, %s)", newRec.State, newRec.RunAt, runAt2.UTC())
	}

	// Verify rescheduled grant opens at runAt2.
	var payload ops.ScheduledJobPayload
	if err := json.Unmarshal(newRec.PayloadJSON, &payload); err != nil {
		t.Fatalf("unmarshal rescheduled payload: %v", err)
	}
	if _, err := confirm.OpenScheduled(&h.codec, payload.Grant, rescheduled, runAt2); err != nil {
		t.Fatalf("OpenScheduled at runAt2: %v", err)
	}
}

func TestStudioDecider_DigestMismatchRejected(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "Digest test"}, "Post: Digest test")

	_, _, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_human_1",
		ExpectedDigest: "0000000000000000000000000000000000000000000000000000000000000000",
		Decision:       "approve",
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConflict {
		t.Fatalf("err = %v, want CodeConflict", err)
	}
}

func TestStudioDecider_RequiresHumanSession(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "No session"}, "Post: No session")

	_, _, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "approve",
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConfirmationDenied {
		t.Fatalf("err = %v, want CodeConfirmationDenied", err)
	}
}

func TestStudioDecider_DestructiveGuards(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		intent domain.Intent
	}{
		{
			name:   "delete_post",
			intent: domain.DeletePostIntent{PostID: "post_99"},
		},
		{
			name: "ig_batch_with_delete",
			intent: domain.IGBatchCommentActionsIntent{
				Actions: []domain.IGBatchCommentAction{
					{Op: domain.IGBatchOpHide, CommentID: "c1"},
					{Op: domain.IGBatchOpDelete, CommentID: "c2"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op := h.prepare(t, "prn_alice", tc.intent, "Destructive op")

			if gotClass := confirm.ClassifyOperation(op); gotClass != confirm.ClassDestructive {
				t.Fatalf("ClassifyOperation = %s, want destructive", gotClass)
			}

			// 1. Scheduling destructive op is forbidden.
			_, _, err := h.decider.Decide(ctx, confirm.StudioDecision{
				OpID:           op.ID,
				PrincipalID:    "prn_alice",
				SessionID:      "sess_human_1",
				ExpectedDigest: op.PayloadDigest,
				Decision:       "schedule",
				ScheduleAt:     h.clk.Now().Add(time.Hour),
				ReauthConfirm:  confirm.DestructiveConfirmPhrase(op.ID),
			})
			if e, ok := errs.As(err); !ok || e.Code != errs.CodeConfirmationDenied {
				t.Fatalf("schedule destructive err = %v, want CodeConfirmationDenied", err)
			}

			// 2. Approving without confirmation phrase is denied.
			_, _, err = h.decider.Decide(ctx, confirm.StudioDecision{
				OpID:           op.ID,
				PrincipalID:    "prn_alice",
				SessionID:      "sess_human_1",
				ExpectedDigest: op.PayloadDigest,
				Decision:       "approve",
				ReauthConfirm:  "DELETE wrong",
			})
			if e, ok := errs.As(err); !ok || e.Code != errs.CodeConfirmationDenied {
				t.Fatalf("approve missing phrase err = %v, want CodeConfirmationDenied", err)
			}

			// 3. Approving with exact "DELETE " + shortID succeeds.
			got, jobID, err := h.decider.Decide(ctx, confirm.StudioDecision{
				OpID:           op.ID,
				PrincipalID:    "prn_alice",
				SessionID:      "sess_human_1",
				ExpectedDigest: op.PayloadDigest,
				Decision:       "approve",
				ReauthConfirm:  confirm.DestructiveConfirmPhrase(op.ID),
			})
			if err != nil {
				t.Fatalf("approve with exact phrase: %v", err)
			}
			if got.Phase != domain.APPROVED || jobID == "" {
				t.Fatalf("got = (%s, %s), want (APPROVED, jobID)", got.Phase, jobID)
			}
		})
	}
}

func TestStudioDecider_ExpiredAndForeignPrincipalRejected(t *testing.T) {
	h := newStudioHarness(t)
	ctx := context.Background()
	op := h.prepare(t, "prn_alice", domain.PostIntent{Text: "Scoped"}, "Post: Scoped")

	// Foreign principal gets not_found + audit record.
	_, _, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_mallory",
		SessionID:      "sess_mallory",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "approve",
	})
	if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
		t.Fatalf("foreign principal err = %v, want CodeNotFound", err)
	}

	// Advance past PreparedTTL (15m) -> CodeApprovalExpired.
	h.clk.Advance(ops.PreparedTTL + time.Second)
	_, _, err = h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "prn_alice",
		SessionID:      "sess_alice",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "approve",
	})
	if e, ok := errs.As(err); !ok || e.Code != errs.CodeApprovalExpired {
		t.Fatalf("expired op err = %v, want CodeApprovalExpired", err)
	}
}
