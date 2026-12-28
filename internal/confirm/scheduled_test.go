package confirm_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-14-02-2
// FR-093 AC1, NFR-SAFE-1
func TestScheduledGrant_RoundTripAndTamper(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	codec := confirm.NewStateCodec(key)
	gate := confirm.NewGate(key)

	now := testkit.T0
	schedAt := now.Add(24 * time.Hour)
	op := domain.Operation{
		ID:            "op_sched_1",
		PrincipalID:   "pr_alice",
		PayloadDigest: "sha256:abcdef0123456789",
		ScheduledAt:   schedAt,
		ExpiresAt:     now.Add(15 * time.Minute),
	}

	// Obtain a genuine Approval via Gate (rule R5).
	in := confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op: confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   "hello scheduled",
			ExpiresAt: op.ExpiresAt,
		},
		Now: now,
	}
	ni, ok := gate.Decide(in).(confirm.NeedInput)
	if !ok {
		t.Fatalf("round 1 did not return NeedInput")
	}
	in.RequestState = ni.RequestState
	in.Responses = &confirm.Responses{Decision: "approve"}
	proc, ok := gate.Decide(in).(confirm.Proceed)
	if !ok || !proc.Approval.Valid() {
		t.Fatalf("round 2 did not return valid Proceed approval")
	}

	grant, err := confirm.SealScheduled(&codec, proc.Approval, op)
	if err != nil {
		t.Fatalf("SealScheduled: %v", err)
	}
	if grant == "" {
		t.Fatalf("SealScheduled returned empty grant")
	}

	// Case 1: untouched -> valid Approval with channel "scheduled".
	opened, err := confirm.OpenScheduled(&codec, grant, op, schedAt)
	if err != nil {
		t.Fatalf("OpenScheduled(valid): %v", err)
	}
	if !opened.Valid() {
		t.Fatalf("opened approval is not valid")
	}
	if opened.Channel() != string(confirm.ChannelScheduled) {
		t.Errorf("channel = %q, want %q", opened.Channel(), confirm.ChannelScheduled)
	}
	if opened.OpID() != op.ID || opened.Digest() != op.PayloadDigest || opened.Principal() != op.PrincipalID {
		t.Errorf("opened binding mismatch: %+v", opened)
	}

	// Case 2: tamper cases must all return confirmation_mismatch and invalid Approval.
	tamperCases := []struct {
		name  string
		grant confirm.ScheduledGrant
		op    domain.Operation
		at    time.Time
		codec *confirm.StateCodec
	}{
		{
			name:  "digest_changed",
			grant: grant,
			op:    func() domain.Operation { c := op; c.PayloadDigest = "sha256:tampered"; return c }(),
			at:    schedAt,
			codec: &codec,
		},
		{
			name:  "op_id_changed",
			grant: grant,
			op:    func() domain.Operation { c := op; c.ID = "op_other"; return c }(),
			at:    schedAt,
			codec: &codec,
		},
		{
			name:  "principal_changed",
			grant: grant,
			op:    func() domain.Operation { c := op; c.PrincipalID = "pr_mallory"; return c }(),
			at:    schedAt,
			codec: &codec,
		},
		{
			name: "hmac_byte_flipped",
			grant: func() confirm.ScheduledGrant {
				b := []byte(grant)
				last := len(b) - 1
				if b[last] == 'A' {
					b[last] = 'B'
				} else {
					b[last] = 'A'
				}
				return confirm.ScheduledGrant(b)
			}(),
			op:    op,
			at:    schedAt,
			codec: &codec,
		},
		{
			name:  "expired_past_grace_window",
			grant: grant,
			op:    op,
			at:    schedAt.Add(48*time.Hour + time.Second),
			codec: &codec,
		},
		{
			name:  "wrong_key",
			grant: grant,
			op:    op,
			at:    schedAt,
			codec: func() *confirm.StateCodec { c := confirm.NewStateCodec(bytes.Repeat([]byte{0x99}, 32)); return &c }(),
		},
		{
			name:  "request_state_replay_rejected",
			grant: confirm.ScheduledGrant(ni.RequestState),
			op:    op,
			at:    now,
			codec: &codec,
		},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			app, err := confirm.OpenScheduled(tc.codec, tc.grant, tc.op, tc.at)
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeConfirmationMismatch {
				t.Fatalf("OpenScheduled(%s) = (%+v, %v), want confirmation_mismatch", tc.name, app, err)
			}
			if app.Valid() {
				t.Fatalf("OpenScheduled(%s) returned valid approval on failure", tc.name)
			}
		})
	}

	// Case 3: RewrapScheduled rotates the HMAC key cleanly.
	newKey := bytes.Repeat([]byte{0x77}, 32)
	newCodec := confirm.NewStateCodec(newKey)
	rewrapped, err := confirm.RewrapScheduled(&codec, &newCodec, grant)
	if err != nil {
		t.Fatalf("RewrapScheduled: %v", err)
	}
	if _, err := confirm.OpenScheduled(&codec, rewrapped, op, schedAt); err == nil {
		t.Errorf("old codec should not open rewrapped grant")
	}
	reopened, err := confirm.OpenScheduled(&newCodec, rewrapped, op, schedAt)
	if err != nil || !reopened.Valid() || reopened.Channel() != string(confirm.ChannelScheduled) {
		t.Fatalf("new codec OpenScheduled(rewrapped) = (%+v, %v)", reopened, err)
	}
}
