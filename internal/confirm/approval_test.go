package confirm_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func approveViaGate(t *testing.T, gate confirm.Gate, op confirm.OpMeta, now time.Time) confirm.Approval {
	t.Helper()
	base := confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op:        op,
		Now:       now,
	}
	r1, ok := gate.Decide(base).(confirm.NeedInput)
	if !ok {
		t.Fatalf("round 1 did not return NeedInput")
	}
	base.RequestState = r1.RequestState
	base.Responses = &confirm.Responses{Decision: "approve"}
	r2, ok := gate.Decide(base).(confirm.Proceed)
	if !ok {
		t.Fatalf("round 2 did not return Proceed")
	}
	return r2.Approval
}

// T-05-04-4
// FR-034 AC1
func TestApproval_ZeroValueInvalid(t *testing.T) {
	var zero confirm.Approval
	if zero.Valid() {
		t.Error("zero Approval.Valid() = true, want false")
	}
	if zero.OpID() != "" {
		t.Errorf("zero Approval.OpID() = %q, want empty", zero.OpID())
	}
	if zero.Digest() != "" {
		t.Errorf("zero Approval.Digest() = %q, want empty", zero.Digest())
	}
	if zero.Principal() != "" {
		t.Errorf("zero Approval.Principal() = %q, want empty", zero.Principal())
	}
	if zero.Channel() != "" {
		t.Errorf("zero Approval.Channel() = %q, want empty", zero.Channel())
	}
	if !zero.ApprovedAt().IsZero() {
		t.Errorf("zero Approval.ApprovedAt() = %v, want zero time", zero.ApprovedAt())
	}

	// Prove via reflection that Approval has zero exported fields (STORY-05-04 AC1(a)).
	rt := reflect.TypeOf(zero)
	for i := 0; i < rt.NumField(); i++ {
		if f := rt.Field(i); f.IsExported() {
			t.Errorf("confirm.Approval has exported field %q; all fields must be unexported", f.Name)
		}
	}
}

// T-05-04-5
// FR-034 AC1
func TestApproval_AccessorsMatchDecision(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := confirm.OpMeta{
		ID:        "op_0001",
		Digest:    "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
		Principal: "p1",
		Preview:   "Post hello",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}
	now := testkit.T0.Add(time.Minute)

	a := approveViaGate(t, gate, op, now)
	if !a.Valid() {
		t.Fatal("Approval.Valid() = false, want true")
	}
	if a.OpID() != op.ID {
		t.Errorf("OpID() = %q, want %q", a.OpID(), op.ID)
	}
	if a.Digest() != op.Digest {
		t.Errorf("Digest() = %q, want %q", a.Digest(), op.Digest)
	}
	if a.Principal() != op.Principal {
		t.Errorf("Principal() = %q, want %q", a.Principal(), op.Principal)
	}
	if a.Channel() != string(confirm.ChannelMRTR) {
		t.Errorf("Channel() = %q, want %q", a.Channel(), confirm.ChannelMRTR)
	}
	if !a.ApprovedAt().Equal(now) {
		t.Errorf("ApprovedAt() = %v, want %v", a.ApprovedAt(), now)
	}
}
