package confirm_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-05-05-3
// FR-035 AC1, FR-035 AC2
func TestGate_SecondRound_OpBindingMismatch(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	opA := confirm.OpMeta{
		ID:        "op_0001",
		Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Principal: "p1",
		Preview:   "Hello A",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}

	r1, ok := gate.Decide(confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op:        opA,
		Now:       testkit.T0,
	}).(confirm.NeedInput)
	if !ok {
		t.Fatal("round 1 did not return NeedInput")
	}

	cases := []struct {
		name string
		op   confirm.OpMeta
	}{
		{
			name: "digest_changed",
			op: confirm.OpMeta{
				ID:        opA.ID,
				Digest:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				Principal: opA.Principal,
				Preview:   "Hello B",
				ExpiresAt: opA.ExpiresAt,
			},
		},
		{
			name: "id_changed",
			op: confirm.OpMeta{
				ID:        "op_0002",
				Digest:    opA.Digest,
				Principal: opA.Principal,
				Preview:   opA.Preview,
				ExpiresAt: opA.ExpiresAt,
			},
		},
		{
			name: "foreign_principal",
			op: confirm.OpMeta{
				ID:        opA.ID,
				Digest:    opA.Digest,
				Principal: "p2",
				Preview:   opA.Preview,
				ExpiresAt: opA.ExpiresAt,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := gate.Decide(confirm.GateInput{
				Class:        confirm.ClassWrite,
				Caps:         confirm.Caps{MRTRForm: true},
				Era:          confirm.EraModern,
				Transport:    confirm.TransportStdio,
				Mode:         confirm.ModeLocal,
				Source:       confirm.SourceInteractive,
				Op:           tc.op,
				Now:          testkit.T0.Add(time.Minute),
				RequestState: r1.RequestState,
				Responses:    &confirm.Responses{Decision: "approve"},
			})
			deny, ok := dec.(confirm.Deny)
			if !ok {
				t.Fatalf("Decide() = %#v, want Deny{confirmation_mismatch}", dec)
			}
			if deny.Reason != "confirmation_mismatch" {
				t.Errorf("Deny.Reason = %q, want confirmation_mismatch", deny.Reason)
			}
			if deny.Err().Code != errs.CodeConfirmationMismatch {
				t.Errorf("Deny.Err().Code = %q, want %q", deny.Err().Code, errs.CodeConfirmationMismatch)
			}
		})
	}
}

// T-05-05-5
// FR-033 AC2
func TestGate_SecondRound_ApproveProceeds(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	cases := []struct {
		name        string
		era         confirm.Era
		caps        confirm.Caps
		transport   confirm.Transport
		wantChannel string
	}{
		{
			name:        "modern_mrtr",
			era:         confirm.EraModern,
			caps:        confirm.Caps{MRTRForm: true},
			transport:   confirm.TransportHTTPStateless,
			wantChannel: "mrtr",
		},
		{
			name:        "legacy_elicitation",
			era:         confirm.EraLegacy,
			caps:        confirm.Caps{ElicitationForm: true},
			transport:   confirm.TransportHTTPStateful,
			wantChannel: "elicitation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r1, ok := gate.Decide(confirm.GateInput{
				Class:     confirm.ClassWrite,
				Caps:      tc.caps,
				Era:       tc.era,
				Transport: tc.transport,
				Mode:      confirm.ModeLocal,
				Source:    confirm.SourceInteractive,
				Op:        op,
				Now:       testkit.T0,
			}).(confirm.NeedInput)
			if !ok {
				t.Fatal("round 1 did not return NeedInput")
			}

			r2Now := testkit.T0.Add(2 * time.Minute)
			dec := gate.Decide(confirm.GateInput{
				Class:        confirm.ClassWrite,
				Caps:         tc.caps,
				Era:          tc.era,
				Transport:    tc.transport,
				Mode:         confirm.ModeLocal,
				Source:       confirm.SourceInteractive,
				Op:           op,
				Now:          r2Now,
				RequestState: r1.RequestState,
				Responses:    &confirm.Responses{Decision: "approve"},
			})

			proc, ok := dec.(confirm.Proceed)
			if !ok {
				t.Fatalf("round 2 Decide() = %#v, want Proceed", dec)
			}
			a := proc.Approval
			if !a.Valid() {
				t.Fatal("Approval.Valid() = false, want true")
			}
			if a.OpID() != op.ID || a.Digest() != op.Digest || a.Principal() != op.Principal {
				t.Errorf("Approval binding mismatch: op=%q digest=%q principal=%q", a.OpID(), a.Digest(), a.Principal())
			}
			if a.Channel() != tc.wantChannel {
				t.Errorf("Approval.Channel() = %q, want %q", a.Channel(), tc.wantChannel)
			}
			if !a.ApprovedAt().Equal(r2Now) {
				t.Errorf("Approval.ApprovedAt() = %v, want %v", a.ApprovedAt(), r2Now)
			}
		})
	}
}

// T-05-05-6
// FR-038 AC1
func TestGate_SecondRound_RejectDenies(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	r1, ok := gate.Decide(confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op:        op,
		Now:       testkit.T0,
	}).(confirm.NeedInput)
	if !ok {
		t.Fatal("round 1 did not return NeedInput")
	}

	dec := gate.Decide(confirm.GateInput{
		Class:        confirm.ClassWrite,
		Caps:         confirm.Caps{MRTRForm: true},
		Era:          confirm.EraModern,
		Transport:    confirm.TransportStdio,
		Mode:         confirm.ModeLocal,
		Source:       confirm.SourceInteractive,
		Op:           op,
		Now:          testkit.T0.Add(time.Minute),
		RequestState: r1.RequestState,
		Responses:    &confirm.Responses{Decision: "reject"},
	})

	deny, ok := dec.(confirm.Deny)
	if !ok {
		t.Fatalf("Decide(reject) = %#v, want Deny{rejected_by_human}", dec)
	}
	if deny.Reason != "rejected_by_human" {
		t.Errorf("Deny.Reason = %q, want rejected_by_human", deny.Reason)
	}
}
