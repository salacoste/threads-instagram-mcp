package ops_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type releaseRecorder struct {
	mu  sync.Mutex
	ids []string
}

func (r *releaseRecorder) Release(_ context.Context, opID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, opID)
	return nil
}

func (r *releaseRecorder) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.ids))
	copy(out, r.ids)
	return out
}

type auditRecorder struct {
	mu     sync.Mutex
	events []ops.AuditEvent
}

func (a *auditRecorder) RecordOpEvent(_ context.Context, ev ops.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

func (a *auditRecorder) Events() []ops.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ops.AuditEvent, len(a.events))
	copy(out, a.events)
	return out
}

func testGateKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

// approveViaGate obtains a genuine confirm.Approval through round 1 + round 2 of confirm.Gate.
// It is unexported to comply with import-graph rule R5.
func approveViaGate(t *testing.T, gate confirm.Gate, op domain.Operation, now time.Time) confirm.Approval {
	t.Helper()
	meta := confirm.OpMeta{
		ID:        op.ID,
		Digest:    op.PayloadDigest,
		Principal: op.PrincipalID,
		Preview:   op.PreviewText,
		ExpiresAt: op.ExpiresAt,
	}
	in := confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op:        meta,
		Now:       now,
	}
	ni, ok := gate.Decide(in).(confirm.NeedInput)
	if !ok {
		t.Fatal("approveViaGate: round 1 did not return NeedInput")
	}
	in.RequestState = ni.RequestState
	in.Responses = &confirm.Responses{Decision: "approve"}
	proc, ok := gate.Decide(in).(confirm.Proceed)
	if !ok {
		t.Fatal("approveViaGate: round 2 did not return Proceed")
	}
	return proc.Approval
}

type dbEvent struct {
	from   string
	to     string
	actor  string
	detail string
}

func readAllEvents(t *testing.T, db *testkit.DB, opID string) []dbEvent {
	t.Helper()
	rows, err := db.SQL().QueryContext(context.Background(),
		`SELECT from_phase, to_phase, actor, detail_json FROM operation_events WHERE op_id = ? ORDER BY id ASC`,
		opID,
	)
	if err != nil {
		t.Fatalf("query operation_events: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []dbEvent
	for rows.Next() {
		var e dbEvent
		if err := rows.Scan(&e.from, &e.to, &e.actor, &e.detail); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	return out
}

// T-05-02-1
// FR-030 AC1
func TestOps_Prepare_PersistsDigestPreviewExpiry(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	audit := &auditRecorder{}
	notifier := &testkit.RecordingNotifier{}
	svc := ops.New(db.DB, clk, ids, &releaseRecorder{}, ops.WithAuditHook(audit), ops.WithNotifier(notifier))

	intent := domain.PostIntent{Text: "Hi"}
	wantDigest, err := domain.PayloadDigest(intent)
	if err != nil {
		t.Fatalf("PayloadDigest: %v", err)
	}

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    intent,
		Preview:   "Hi",
		Actor:     ops.ActorAgent,
	})
	if err != nil {
		t.Fatalf("Prepare() = %v", err)
	}

	if op.ID != "op_0001" {
		t.Errorf("op.ID = %q, want op_0001", op.ID)
	}
	if op.Phase != domain.PREPARED {
		t.Errorf("op.Phase = %q, want PREPARED", op.Phase)
	}
	if op.Version != 1 {
		t.Errorf("op.Version = %d, want 1", op.Version)
	}
	if op.PayloadDigest != wantDigest {
		t.Errorf("op.PayloadDigest = %q, want %q", op.PayloadDigest, wantDigest)
	}
	if op.PreviewText != "Hi" {
		t.Errorf("op.PreviewText = %q, want Hi", op.PreviewText)
	}
	wantExp := testkit.T0.Add(15 * time.Minute)
	if !op.ExpiresAt.Equal(wantExp) {
		t.Errorf("op.ExpiresAt = %v, want %v", op.ExpiresAt, wantExp)
	}

	stored, err := db.Operations().Get(ctx, op.ID)
	if err != nil {
		t.Fatalf("db.Get(op_0001) = %v", err)
	}
	if stored.PayloadDigest != wantDigest || stored.PreviewText != "Hi" || !stored.ExpiresAt.Equal(wantExp) {
		t.Errorf("stored op mismatch: %+v", stored)
	}

	events := readAllEvents(t, db, op.ID)
	if len(events) != 1 {
		t.Fatalf("events count = %d, want 1", len(events))
	}
	if events[0].from != "" || events[0].to != "PREPARED" || events[0].actor != "agent" {
		t.Errorf("event[0] = %+v, want {from:\"\", to:PREPARED, actor:agent}", events[0])
	}
	if len(audit.Events()) != 1 || audit.Events()[0].ToPhase != domain.PREPARED {
		t.Errorf("audit events = %+v, want 1 PREPARED event", audit.Events())
	}
	if len(notifier.Notifications()) != 1 || notifier.Notifications()[0].Message != ops.OperationResourceURI(op.ID) {
		t.Errorf("notifications = %+v, want 1 resource_updated for %s", notifier.Notifications(), op.ID)
	}
}

// T-05-02-2
// FR-030 AC3
func TestOps_ExpireDue_After15MinReleases(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	ids := testkit.SeqIDGen()
	rel := &releaseRecorder{}
	svc := ops.New(db.DB, clk, ids, rel)
	gate := confirm.NewGate(testGateKey())

	op1, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "will expire"},
		Preview:   "will expire",
	})
	if err != nil {
		t.Fatalf("Prepare op1: %v", err)
	}
	op2, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "will approve"},
		Preview:   "will approve",
	})
	if err != nil {
		t.Fatalf("Prepare op2: %v", err)
	}

	// Approve op2 so it has the same expires_at as op1, but is in APPROVED phase.
	a2 := approveViaGate(t, gate, op2, clk.Now())
	if _, err := svc.Approve(ctx, a2); err != nil {
		t.Fatalf("Approve op2: %v", err)
	}

	// At T0 + 14m59s, nothing expires.
	clk.Advance(14*time.Minute + 59*time.Second)
	n, err := svc.ExpireDue(ctx)
	if err != nil {
		t.Fatalf("ExpireDue(14m59s) = %v", err)
	}
	if n != 0 {
		t.Fatalf("ExpireDue(14m59s) = %d, want 0", n)
	}
	if got, _ := db.Operations().Get(ctx, op1.ID); got.Phase != domain.PREPARED {
		t.Errorf("op1 phase at 14m59s = %q, want PREPARED", got.Phase)
	}

	// At T0 + 15m, op1 expires with actor "system" and Release("op_0001") is called once; op2 stays APPROVED.
	clk.Advance(time.Second)
	n, err = svc.ExpireDue(ctx)
	if err != nil {
		t.Fatalf("ExpireDue(15m) = %v", err)
	}
	if n != 1 {
		t.Fatalf("ExpireDue(15m) = %d, want 1", n)
	}

	got1, err := db.Operations().Get(ctx, op1.ID)
	if err != nil {
		t.Fatalf("Get(op1): %v", err)
	}
	if got1.Phase != domain.EXPIRED {
		t.Errorf("op1 phase = %q, want EXPIRED", got1.Phase)
	}

	got2, err := db.Operations().Get(ctx, op2.ID)
	if err != nil {
		t.Fatalf("Get(op2): %v", err)
	}
	if got2.Phase != domain.APPROVED {
		t.Errorf("op2 phase = %q, want APPROVED (must not be expired)", got2.Phase)
	}

	calls := rel.Calls()
	if len(calls) != 1 || calls[0] != "op_0001" {
		t.Errorf("Release calls = %v, want [op_0001]", calls)
	}

	events := readAllEvents(t, db, op1.ID)
	last := events[len(events)-1]
	if last.from != "PREPARED" || last.to != "EXPIRED" || last.actor != ops.ActorSystem {
		t.Errorf("expire event = %+v, want PREPARED->EXPIRED actor=system", last)
	}
}

// T-05-02-3
// FR-035 AC1
func TestOps_Approve_DigestMatch(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Hello Threads"},
		Preview:   "Hello Threads",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	clk.Advance(time.Minute)
	approval := approveViaGate(t, gate, op, clk.Now())

	approved, err := svc.Approve(ctx, approval)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if approved.Phase != domain.APPROVED {
		t.Errorf("Phase = %q, want APPROVED", approved.Phase)
	}
	if approved.ConfirmChannel != string(confirm.ChannelMRTR) {
		t.Errorf("ConfirmChannel = %q, want mrtr", approved.ConfirmChannel)
	}
	if approved.ApprovedBy != "p1" {
		t.Errorf("ApprovedBy = %q, want p1", approved.ApprovedBy)
	}

	events := readAllEvents(t, db, op.ID)
	if len(events) != 2 {
		t.Fatalf("events count = %d, want 2", len(events))
	}
	ev := events[1]
	if ev.from != "PREPARED" || ev.to != "APPROVED" || ev.actor != "human:p1" {
		t.Errorf("approve event = %+v, want PREPARED->APPROVED actor=human:p1", ev)
	}
	var detail ops.EventDetail
	if err := json.Unmarshal([]byte(ev.detail), &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if detail.Channel != "mrtr" {
		t.Errorf("detail.Channel = %q, want mrtr", detail.Channel)
	}
}

// T-05-02-4
// FR-035 AC1
func TestOps_Approve_DigestOrPrincipalMismatch(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Original text"},
		Preview:   "Original text",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	checkUnchanged := func(t *testing.T) {
		t.Helper()
		got, getErr := db.Operations().Get(ctx, op.ID)
		if getErr != nil {
			t.Fatalf("Get: %v", getErr)
		}
		if got.Phase != domain.PREPARED || got.Version != 1 {
			t.Errorf("op mutated on rejected Approve: phase=%q version=%d", got.Phase, got.Version)
		}
		if evs := readAllEvents(t, db, op.ID); len(evs) != 1 {
			t.Errorf("events count = %d, want 1 (unchanged)", len(evs))
		}
	}

	t.Run("digest", func(t *testing.T) {
		otherOp := op
		otherOp.PayloadDigest = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
		approval := approveViaGate(t, gate, otherOp, clk.Now())

		_, err := svc.Approve(ctx, approval)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeConfirmationMismatch {
			t.Fatalf("Approve(wrong digest) = %v, want confirmation_mismatch", err)
		}
		checkUnchanged(t)
	})

	t.Run("zero", func(t *testing.T) {
		var zero confirm.Approval
		_, err := svc.Approve(ctx, zero)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeConfirmationMismatch {
			t.Fatalf("Approve(zero) = %v, want confirmation_mismatch", err)
		}
		checkUnchanged(t)
	})

	t.Run("principal", func(t *testing.T) {
		foreignOp := op
		foreignOp.PrincipalID = "p2"
		approval := approveViaGate(t, gate, foreignOp, clk.Now())

		_, err := svc.Approve(ctx, approval)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeConfirmationMismatch {
			t.Fatalf("Approve(foreign principal) = %v, want confirmation_mismatch", err)
		}
		checkUnchanged(t)
	})
}

// T-05-02-5
// FR-030 AC3
func TestOps_Approve_AtExpiry_ConflictExpired(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	rel := &releaseRecorder{}
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), rel)
	gate := confirm.NewGate(testGateKey())

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "At boundary"},
		Preview:   "At boundary",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	// Obtain a valid approval before expiry, then advance clock to exact expires_at.
	approval := approveViaGate(t, gate, op, testkit.T0.Add(time.Minute))
	clk.Set(op.ExpiresAt)

	_, err = svc.Approve(ctx, approval)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeConflict {
		t.Fatalf("Approve at expires_at = %v, want conflict", err)
	}
	if e.Details["phase"] != string(domain.EXPIRED) {
		t.Errorf("details.phase = %#v, want EXPIRED", e.Details["phase"])
	}

	got, err := db.Operations().Get(ctx, op.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Phase != domain.EXPIRED {
		t.Errorf("op phase = %q, want EXPIRED", got.Phase)
	}
	if calls := rel.Calls(); len(calls) != 1 || calls[0] != op.ID {
		t.Errorf("Release calls = %v, want [%s]", calls, op.ID)
	}
}

// T-05-02-6
// FR-031 AC2
func TestOps_Events_ActorAndNoSecrets(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	markers := testkit.MarkerSecrets()
	for _, m := range markers.All() {
		obs.DefaultRegistry().Register(m)
	}

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Publish post"},
		Preview:   "Publish post",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	clk.Advance(time.Minute)
	approval := approveViaGate(t, gate, op, clk.Now())
	if _, err := svc.Approve(ctx, approval); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	clk.Advance(time.Minute)
	// Deliberately pass a reason mentioning a marker secret to prove redaction on write.
	if _, err := svc.Cancel(ctx, op.ID, ops.ActorAgent, "cancelled token="+markers.MetaToken); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	allowedKeys := map[string]bool{
		"channel":      true,
		"reason":       true,
		"error_code":   true,
		"container_id": true,
		"media_id":     true,
		"attempt":      true,
	}

	rows, err := db.SQL().QueryContext(ctx,
		`SELECT op_id, at, from_phase, to_phase, actor, detail_json FROM operation_events WHERE op_id = ? ORDER BY id ASC`,
		op.ID,
	)
	if err != nil {
		t.Fatalf("select operation_events: %v", err)
	}
	defer func() { _ = rows.Close() }()

	count := 0
	for rows.Next() {
		count++
		var opID, at, fromP, toP, actor, detailJSON string
		if err := rows.Scan(&opID, &at, &fromP, &toP, &actor, &detailJSON); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if actor != ops.ActorAgent && actor != ops.ActorSystem && !strings.HasPrefix(actor, "human:") {
			t.Errorf("invalid event actor %q", actor)
		}

		var obj map[string]any
		if err := json.Unmarshal([]byte(detailJSON), &obj); err != nil {
			t.Fatalf("unmarshal detail_json %q: %v", detailJSON, err)
		}
		for k := range obj {
			if !allowedKeys[k] {
				t.Errorf("disallowed key %q in detail_json %s", k, detailJSON)
			}
		}

		rawRow := opID + "|" + at + "|" + fromP + "|" + toP + "|" + actor + "|" + detailJSON
		testkit.ScanForMarkers(t, "operation_events row", []byte(rawRow))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	if count != 3 {
		t.Fatalf("event count = %d, want 3 (prepare, approve, cancel)", count)
	}
}

// T-05-02-7
// FR-031 AC3
func TestOps_ConcurrentApprove_ExactlyOneWins(t *testing.T) {
	ctx := context.Background()
	clk := testkit.FixedClock(testkit.T0)
	db := testkit.NewDB(t, store.WithClock(clk))
	svc := ops.New(db.DB, clk, testkit.SeqIDGen(), &releaseRecorder{})
	gate := confirm.NewGate(testGateKey())

	op, err := svc.Prepare(ctx, ops.PrepareInput{
		Principal: "p1",
		AccountID: "acct_1",
		Intent:    domain.PostIntent{Text: "Race test"},
		Preview:   "Race test",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	approval := approveViaGate(t, gate, op, testkit.T0.Add(time.Minute))

	const workers = 8
	results := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, results[idx] = svc.Approve(ctx, approval)
		}(i)
	}
	close(start)
	wg.Wait()

	wins := 0
	conflicts := 0
	for i, err := range results {
		if err == nil {
			wins++
			continue
		}
		if e, ok := errs.As(err); ok && e.Code == errs.CodeConflict {
			conflicts++
			continue
		}
		t.Errorf("worker %d: unexpected error %v (want nil or conflict)", i, err)
	}
	if wins != 1 || conflicts != workers-1 {
		t.Fatalf("got %d wins and %d conflicts, want 1 and %d", wins, conflicts, workers-1)
	}

	var approvedEvents int
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM operation_events WHERE op_id = ? AND from_phase = 'PREPARED' AND to_phase = 'APPROVED'`,
		op.ID,
	).Scan(&approvedEvents); err != nil {
		t.Fatalf("count approved events: %v", err)
	}
	if approvedEvents != 1 {
		t.Errorf("PREPARED->APPROVED event count = %d, want 1", approvedEvents)
	}
}

// T-05-02-8
// FR-032 AC3, FR-038 AC1
func TestOps_Cancel_PhaseRulesAndReject(t *testing.T) {
	ctx := context.Background()

	// Helper to drive an operation from PREPARED to targetPhase using valid store transitions.
	driveToPhase := func(t *testing.T, db *testkit.DB, id string, target domain.Phase) {
		t.Helper()
		paths := map[domain.Phase][]domain.Phase{
			domain.PREPARED:          {},
			domain.APPROVED:          {domain.APPROVED},
			domain.SCHEDULED:         {domain.APPROVED, domain.SCHEDULED},
			domain.CONTAINER_CREATED: {domain.APPROVED, domain.CONTAINER_CREATED},
			domain.CONTAINER_READY:   {domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY},
			domain.PUBLISHING:        {domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY, domain.PUBLISHING},
			domain.PUBLISHED:         {domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY, domain.PUBLISHING, domain.PUBLISHED},
			domain.FAILED:            {domain.APPROVED, domain.FAILED},
			domain.CANCELLED:         {domain.CANCELLED},
			domain.EXPIRED:           {domain.EXPIRED},
			domain.MISSED:            {domain.APPROVED, domain.SCHEDULED, domain.MISSED},
			domain.OUTCOME_UNKNOWN:   {domain.APPROVED, domain.CONTAINER_CREATED, domain.CONTAINER_READY, domain.PUBLISHING, domain.OUTCOME_UNKNOWN},
		}
		cur := domain.PREPARED
		for _, next := range paths[target] {
			if err := db.Operations().Transition(ctx, id, cur, next, store.OpPatch{}); err != nil {
				t.Fatalf("drive %s %s->%s: %v", id, cur, next, err)
			}
			cur = next
		}
	}

	cancellable := map[domain.Phase]bool{
		domain.PREPARED:        true,
		domain.APPROVED:        true,
		domain.SCHEDULED:       true,
		domain.CONTAINER_READY: true,
	}

	for _, phase := range domain.AllPhases() {
		t.Run("phase_"+string(phase), func(t *testing.T) {
			clk := testkit.FixedClock(testkit.T0)
			db := testkit.NewDB(t, store.WithClock(clk))
			rel := &releaseRecorder{}
			svc := ops.New(db.DB, clk, testkit.SeqIDGen(), rel)

			op, err := svc.Prepare(ctx, ops.PrepareInput{
				Principal: "p1",
				AccountID: "acct_1",
				Intent:    domain.PostIntent{Text: "Cancel check"},
				Preview:   "Cancel check",
			})
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}
			driveToPhase(t, db, op.ID, phase)

			got, err := svc.Cancel(ctx, op.ID, ops.ActorAgent, "user_requested")
			if cancellable[phase] {
				if err != nil {
					t.Fatalf("Cancel(%s) = %v, want success", phase, err)
				}
				if got.Phase != domain.CANCELLED {
					t.Errorf("Phase = %q, want CANCELLED", got.Phase)
				}
				if calls := rel.Calls(); len(calls) != 1 || calls[0] != op.ID {
					t.Errorf("Release calls = %v, want [%s]", calls, op.ID)
				}
			} else {
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeConflict {
					t.Fatalf("Cancel(%s) = %v, want conflict", phase, err)
				}
				if e.Details["phase"] != string(phase) {
					t.Errorf("details.phase = %#v, want %q", e.Details["phase"], phase)
				}
				if calls := rel.Calls(); len(calls) != 0 {
					t.Errorf("Release called %v on rejected Cancel(%s), want none", calls, phase)
				}
			}
		})
	}

	t.Run("reject_writes_human_actor_and_reason", func(t *testing.T) {
		clk := testkit.FixedClock(testkit.T0)
		db := testkit.NewDB(t, store.WithClock(clk))
		rel := &releaseRecorder{}
		svc := ops.New(db.DB, clk, testkit.SeqIDGen(), rel)

		op, err := svc.Prepare(ctx, ops.PrepareInput{
			Principal: "alice",
			AccountID: "acct_1",
			Intent:    domain.PostIntent{Text: "Reject me"},
			Preview:   "Reject me",
		})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}

		rejected, err := svc.Reject(ctx, op.ID, "alice")
		if err != nil {
			t.Fatalf("Reject: %v", err)
		}
		if rejected.Phase != domain.CANCELLED {
			t.Errorf("Phase = %q, want CANCELLED", rejected.Phase)
		}

		events := readAllEvents(t, db, op.ID)
		last := events[len(events)-1]
		if last.actor != "human:alice" {
			t.Errorf("reject event actor = %q, want human:alice", last.actor)
		}
		var detail ops.EventDetail
		if err := json.Unmarshal([]byte(last.detail), &detail); err != nil {
			t.Fatalf("unmarshal detail: %v", err)
		}
		if detail.Reason != "rejected_by_human" {
			t.Errorf("reject event reason = %q, want rejected_by_human", detail.Reason)
		}

		// Rejecting for another principal returns not_found.
		if _, err := svc.Reject(ctx, op.ID, "bob"); err == nil {
			t.Fatal("expected not_found error rejecting foreign op")
		} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeNotFound {
			t.Errorf("Reject(foreign) = %v, want not_found", err)
		}
	})
}
