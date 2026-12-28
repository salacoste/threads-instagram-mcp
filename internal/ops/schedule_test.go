package ops_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type spyReleaser struct {
	released []string
}

func (r *spyReleaser) Release(_ context.Context, opID string) error {
	r.released = append(r.released, opID)
	return nil
}

// T-14-02-1
// FR-093 AC2
func TestValidateScheduleAt_Horizon(t *testing.T) {
	now := testkit.T0
	cases := []struct {
		name       string
		runAt      time.Time
		wantErr    bool
		wantReason string
	}{
		{name: "zero_time", runAt: time.Time{}, wantErr: true, wantReason: "format"},
		{name: "equal_now", runAt: now, wantErr: true, wantReason: "in_past"},
		{name: "past_1s", runAt: now.Add(-time.Second), wantErr: true, wantReason: "in_past"},
		{name: "future_1s", runAt: now.Add(time.Second), wantErr: false},
		{name: "exact_60d", runAt: now.Add(ops.MaxScheduleHorizon), wantErr: false},
		{name: "beyond_60d_1s", runAt: now.Add(ops.MaxScheduleHorizon + time.Second), wantErr: true, wantReason: "beyond_horizon"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ops.ValidateScheduleAt(now, tc.runAt)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("ValidateScheduleAt(%s) = %v, want nil", tc.name, err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument {
				t.Fatalf("ValidateScheduleAt(%s) = %v, want invalid_argument", tc.name, err)
			}
			if de.Details["field"] != "schedule_at" {
				t.Errorf("details.field = %v, want schedule_at", de.Details["field"])
			}
			if de.Details["reason"] != tc.wantReason {
				t.Errorf("details.reason = %v, want %q", de.Details["reason"], tc.wantReason)
			}
		})
	}
}

// T-14-02-3
// FR-093 AC1
func TestOps_ScheduleIsAtomicWithJob(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	key := bytes.Repeat([]byte{0x33}, 32)
	codec := confirm.NewStateCodec(key)
	codes := confirm.NewCodes(db.DB, clk, key, obs.NewSecretRegistry())
	rel := &spyReleaser{}

	svc := ops.New(db.DB, clk, ids, rel, ops.WithCodes(codes))
	sched := jobs.New(db.DB, clk, ids, jobs.DefaultConfig())
	sched.Register(jobs.KindPublishScheduled, func(_ context.Context, _ jobs.Record) jobs.Result {
		return jobs.Done()
	})

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "pr_a",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "scheduled post"},
		Preview:   "scheduled post",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	approval := testkit.ApproveViaToolCode(t, codes, op)
	if _, err := svc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	runAt := testkit.T0.Add(24 * time.Hour)

	// Inject commit failure on the APPROVED -> SCHEDULED transaction.
	db.FailNextCommit()
	if _, _, err := svc.Schedule(ctx, approval, runAt, &codec, sched); err == nil {
		t.Fatalf("expected Schedule to fail when commit fails")
	}

	// Verify rollback: phase still APPROVED, 0 jobs, reservation still open (not released).
	afterFail, err := db.Operations().Get(ctx, op.ID)
	if err != nil {
		t.Fatalf("Get after failed commit: %v", err)
	}
	if afterFail.Phase != domain.APPROVED {
		t.Errorf("phase after failed commit = %s, want APPROVED", afterFail.Phase)
	}
	var jobCount int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&jobCount); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 0 {
		t.Errorf("jobs count after failed commit = %d, want 0", jobCount)
	}
	if len(rel.released) != 0 {
		t.Errorf("released after failed commit = %v, want empty", rel.released)
	}

	// Retry Schedule without fault: phase SCHEDULED, 1 job, reservation released.
	scheduledOp, jobID, err := svc.Schedule(ctx, approval, runAt, &codec, sched)
	if err != nil {
		t.Fatalf("Schedule retry: %v", err)
	}
	if scheduledOp.Phase != domain.SCHEDULED {
		t.Errorf("phase = %s, want SCHEDULED", scheduledOp.Phase)
	}
	if !scheduledOp.ScheduledAt.Equal(runAt) {
		t.Errorf("scheduled_at = %v, want %v", scheduledOp.ScheduledAt, runAt)
	}
	if jobID == "" {
		t.Fatalf("expected non-empty jobID")
	}
	if len(rel.released) != 1 || rel.released[0] != op.ID {
		t.Errorf("released = %v, want [%s]", rel.released, op.ID)
	}
	jobRec, err := sched.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("sched.Get: %v", err)
	}
	if jobRec.Kind != jobs.KindPublishScheduled || jobRec.State != jobs.StatePending || !jobRec.RunAt.Equal(runAt) {
		t.Fatalf("unexpected job record: %+v", jobRec)
	}

	// CancelScheduled cancels both the operation and the pending job.
	cancelled, err := svc.CancelScheduled(ctx, "pr_a", op.ID, "human:pr_a", "changed_mind", sched)
	if err != nil {
		t.Fatalf("CancelScheduled: %v", err)
	}
	if cancelled.Phase != domain.CANCELLED {
		t.Errorf("cancelled phase = %s, want CANCELLED", cancelled.Phase)
	}
	cancelledJob, err := sched.Get(ctx, jobID)
	if err != nil {
		t.Fatalf("sched.Get after cancel: %v", err)
	}
	if cancelledJob.State != jobs.StateCancelled {
		t.Errorf("job state after cancel = %s, want cancelled", cancelledJob.State)
	}
}
