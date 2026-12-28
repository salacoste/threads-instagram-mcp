package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type dialectAuditRow struct {
	Seq      int64  `json:"seq"`
	At       string `json:"at"`
	Action   string `json:"action"`
	PrevHash string `json:"prev_hash"`
	Hash     string `json:"hash"`
}

type dialectTrace struct {
	PrincipalID        string            `json:"principal_id"`
	AccountID          string            `json:"account_id"`
	AccountHandle      string            `json:"account_handle"`
	OpAfterApprove     string            `json:"op_after_approve"`
	OpAfterApproveVer  int64             `json:"op_after_approve_version"`
	DoubleCASWins      int               `json:"double_cas_wins"`
	DoubleCASConflicts int               `json:"double_cas_conflicts"`
	OpFinalPhase       string            `json:"op_final_phase"`
	OpFinalVersion     int64             `json:"op_final_version"`
	EventCount         int               `json:"event_count"`
	QuotaCommitted     int               `json:"quota_committed"`
	QuotaReleased      int               `json:"quota_released"`
	QuotaActiveAfter   int               `json:"quota_active_after"`
	AuditVerified      int               `json:"audit_verified"`
	AuditFirstBad      int64             `json:"audit_first_bad"`
	AuditRows          []dialectAuditRow `json:"audit_rows"`
}

// T-18-02-2
// FR-120 AC1
func TestStore_SameObservableResultsAcrossDialects(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	ids := testkit.SeqIDGen()
	db := testkit.NewDB(t, store.WithClock(clk))

	// 1. Create principal.
	const principalID = "pr_dialect_1"
	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO principals (id, kind, subject, created_at) VALUES (?, 'remote', ?, ?)`,
		principalID, "sub_dialect_1", clk.Now().UTC().Format(time.RFC3339Nano),
	); err != nil {
		t.Fatalf("insert principal: %v", err)
	}

	// 2. Create account.
	acctReg := accounts.NewRegistry(db.DB, nil, clk, ids)
	acct, err := acctReg.UpsertAccount(ctx, accounts.UpsertAccountParams{
		PrincipalID:    principalID,
		Platform:       accounts.PlatformThreads,
		MetaUserID:     "meta_u_1",
		Handle:         "dialect_user",
		AuthProfile:    accounts.AuthProfileThreadsOAuth,
		Status:         accounts.StatusActive,
		GrantExpiresAt: clk.Now().UTC().Add(60 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	// 3. Insert operation and CAS PREPARED -> APPROVED.
	op1 := domain.Operation{
		ID:            ids.New("op"),
		PrincipalID:   principalID,
		AccountID:     acct.ID,
		Kind:          string(domain.KindPost),
		Phase:         domain.PREPARED,
		Version:       1,
		IntentJSON:    `{"text":"hello across dialects"}`,
		PayloadDigest: "sha256:dialect01",
		PreviewText:   "hello across dialects",
		CreatedAt:     clk.Now().UTC(),
		UpdatedAt:     clk.Now().UTC(),
	}
	if err := db.Operations().Insert(ctx, op1); err != nil {
		t.Fatalf("Insert op1: %v", err)
	}
	clk.Advance(time.Minute)
	if err := db.Operations().Transition(ctx, op1.ID, domain.PREPARED, domain.APPROVED, store.OpPatch{
		ConfirmChannel: "web",
		ApprovedBy:     principalID,
		ApprovedAt:     clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Transition PREPARED->APPROVED: %v", err)
	}
	afterApprove, err := db.Operations().Get(ctx, op1.ID)
	if err != nil {
		t.Fatalf("Get op1 after approve: %v", err)
	}

	// 4. Double CAS APPROVED -> PUBLISHING from two goroutines.
	clk.Advance(time.Minute)
	var (
		wg        sync.WaitGroup
		casErrs   = make([]error, 2)
		startGate = make(chan struct{})
	)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			casErrs[idx] = db.Operations().Transition(ctx, op1.ID, domain.APPROVED, domain.PUBLISHING, store.OpPatch{})
		}(i)
	}
	close(startGate)
	wg.Wait()

	var wins, conflicts int
	for i, ce := range casErrs {
		switch {
		case ce == nil:
			wins++
		case errors.Is(ce, store.ErrConflict):
			conflicts++
		default:
			t.Fatalf("goroutine %d unexpected CAS error: %v", i, ce)
		}
	}
	finalOp, err := db.Operations().Get(ctx, op1.ID)
	if err != nil {
		t.Fatalf("Get op1 final: %v", err)
	}

	// 5. Quota reserve / commit (op1) and reserve / release (op2).
	ledger := quota.NewLedger(db.DB, clk, ids, nil)
	if _, err := ledger.Reserve(ctx, acct.ID, domain.BucketPosts, op1.ID); err != nil {
		t.Fatalf("Reserve(op1): %v", err)
	}
	if err := ledger.ApplyPhase(ctx, op1.ID, domain.PUBLISHED); err != nil {
		t.Fatalf("ApplyPhase(op1, PUBLISHED): %v", err)
	}
	op2ID := ids.New("op")
	if _, err := ledger.Reserve(ctx, acct.ID, domain.BucketPosts, op2ID); err != nil {
		t.Fatalf("Reserve(op2): %v", err)
	}
	if err := ledger.ApplyPhase(ctx, op2ID, domain.CANCELLED); err != nil {
		t.Fatalf("ApplyPhase(op2, CANCELLED): %v", err)
	}

	var committedCount, releasedCount int
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM quota_ledger WHERE account_id = ? AND state = 'committed'`, acct.ID,
	).Scan(&committedCount); err != nil {
		t.Fatalf("count committed quota: %v", err)
	}
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM quota_ledger WHERE account_id = ? AND state = 'released'`, acct.ID,
	).Scan(&releasedCount); err != nil {
		t.Fatalf("count released quota: %v", err)
	}
	activeCount, err := ledger.Count(ctx, acct.ID, domain.BucketPosts, clk.Now().UTC())
	if err != nil {
		t.Fatalf("Count: %v", err)
	}

	// 6. Audit append and hash-chain verification.
	auditLog := audit.NewLog(db.DB, audit.WithClock(clk), audit.WithRegistry(obs.NewSecretRegistry()))
	for i, act := range []string{audit.ActAccountConnect, audit.ActGateDecision, audit.ActOpTransition} {
		clk.Advance(time.Second)
		if _, err := auditLog.Append(ctx, audit.Entry{
			PrincipalID: principalID,
			Actor:       "principal:" + principalID,
			Action:      act,
			Target:      op1.ID,
			OpID:        op1.ID,
			Detail:      map[string]any{"step": i + 1},
		}); err != nil {
			t.Fatalf("audit.Append(%d): %v", i, err)
		}
	}
	verifiedCount, firstBad, err := audit.Verify(ctx, db.DB)
	if err != nil {
		t.Fatalf("audit.Verify: %v", err)
	}

	rows, err := db.SQL().QueryContext(ctx, `SELECT seq, at, action, prev_hash, hash FROM audit_log ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var auditRows []dialectAuditRow
	for rows.Next() {
		var r dialectAuditRow
		if err := rows.Scan(&r.Seq, &r.At, &r.Action, &r.PrevHash, &r.Hash); err != nil {
			t.Fatalf("scan audit_log: %v", err)
		}
		auditRows = append(auditRows, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit_log: %v", err)
	}

	trace := dialectTrace{
		PrincipalID:        principalID,
		AccountID:          acct.ID,
		AccountHandle:      acct.Handle,
		OpAfterApprove:     string(afterApprove.Phase),
		OpAfterApproveVer:  afterApprove.Version,
		DoubleCASWins:      wins,
		DoubleCASConflicts: conflicts,
		OpFinalPhase:       string(finalOp.Phase),
		OpFinalVersion:     finalOp.Version,
		EventCount:         eventCount(t, db, op1.ID),
		QuotaCommitted:     committedCount,
		QuotaReleased:      releasedCount,
		QuotaActiveAfter:   activeCount,
		AuditVerified:      verifiedCount,
		AuditFirstBad:      firstBad,
		AuditRows:          auditRows,
	}

	gotBytes, err := json.MarshalIndent(trace, "", "  ")
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	gotStr := string(gotBytes) + "\n"

	goldenPath := filepath.Join("testdata", "dialect_trace.golden.json")
	if os.Getenv("UPDATE_GOLDENS") == "1" {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o750); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(goldenPath, []byte(gotStr), 0o600); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	wantBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	if gotStr != string(wantBytes) {
		diff, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
			A:        difflib.SplitLines(string(wantBytes)),
			B:        difflib.SplitLines(gotStr),
			FromFile: goldenPath,
			ToFile:   "got (" + db.Dialect() + ")",
			Context:  3,
		})
		t.Fatalf("dialect trace mismatch on %s:\n%s", db.Dialect(), diff)
	}
}

// T-18-02-3
// FR-120 AC1
func TestStore_TimeRoundTripMicroseconds(t *testing.T) {
	ctx := context.Background()
	db := testkit.NewDB(t, store.WithClock(testkit.FixedClock(testkit.T0)))

	t.Run("utc", func(t *testing.T) {
		want := time.Date(2026, 7, 15, 12, 34, 56, 0, time.UTC)
		op := newOp("op_time_utc", domain.PREPARED, want)
		op.CreatedAt = want
		op.ExpiresAt = want.Add(15 * time.Minute)
		if err := db.Operations().Insert(ctx, op); err != nil {
			t.Fatalf("Insert: %v", err)
		}
		got, err := db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.CreatedAt.Location() != time.UTC || !got.CreatedAt.Equal(want) {
			t.Fatalf("CreatedAt = %v (loc=%v), want %v UTC", got.CreatedAt, got.CreatedAt.Location(), want)
		}
		if got.ExpiresAt.Location() != time.UTC || !got.ExpiresAt.Equal(op.ExpiresAt) {
			t.Fatalf("ExpiresAt = %v (loc=%v), want %v UTC", got.ExpiresAt, got.ExpiresAt.Location(), op.ExpiresAt)
		}
	})

	t.Run("non-utc-input-normalized", func(t *testing.T) {
		ist := time.FixedZone("IST", 5*3600+30*60)
		in := time.Date(2026, 7, 15, 18, 4, 56, 789000000, ist)
		wantUTC := in.UTC()
		op := newOp("op_time_non_utc", domain.PREPARED, in)
		op.CreatedAt = in
		if err := db.Operations().Insert(ctx, op); err != nil {
			t.Fatalf("Insert: %v", err)
		}
		got, err := db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.CreatedAt.Location() != time.UTC {
			t.Fatalf("CreatedAt location = %v, want UTC", got.CreatedAt.Location())
		}
		if !got.CreatedAt.Equal(wantUTC) {
			t.Fatalf("CreatedAt = %v, want %v", got.CreatedAt, wantUTC)
		}
		if got.UpdatedAt.Location() != time.UTC || !got.UpdatedAt.Equal(wantUTC) {
			t.Fatalf("UpdatedAt = %v (loc=%v), want %v UTC", got.UpdatedAt, got.UpdatedAt.Location(), wantUTC)
		}
	})

	t.Run("micro-precision", func(t *testing.T) {
		want := time.Date(2026, 7, 15, 12, 34, 56, 123456000, time.UTC)
		op := newOp("op_time_micro", domain.PREPARED, want)
		op.CreatedAt = want
		op.ScheduledAt = want.Add(987654 * time.Microsecond)
		if err := db.Operations().Insert(ctx, op); err != nil {
			t.Fatalf("Insert: %v", err)
		}
		got, err := db.Operations().Get(ctx, op.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.CreatedAt.UnixMicro() != want.UnixMicro() {
			t.Fatalf("CreatedAt UnixMicro = %d, want %d", got.CreatedAt.UnixMicro(), want.UnixMicro())
		}
		if got.ScheduledAt.UnixMicro() != op.ScheduledAt.UnixMicro() {
			t.Fatalf("ScheduledAt UnixMicro = %d, want %d", got.ScheduledAt.UnixMicro(), op.ScheduledAt.UnixMicro())
		}
	})

	t.Run("zero-time-rejected", func(t *testing.T) {
		op := newOp("op_time_zero", domain.PREPARED, time.Time{})
		op.CreatedAt = time.Time{}
		if err := db.Operations().Insert(ctx, op); err == nil {
			t.Fatalf("Insert with zero CreatedAt = nil, want non-nil error")
		}
	})
}
