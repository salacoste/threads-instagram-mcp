package confirm_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
)

// T-17-03-1
// FR-114 AC1
// NFR-SAFE-3
func TestGate_IGDeleteCommentHumanChannelsOnly(t *testing.T) {
	if got := ops.KindClass(domain.KindIGCommentDelete); got != confirm.ClassDestructive {
		t.Fatalf("KindClass(KindIGCommentDelete) = %q, want destructive", got)
	}
	if got := ops.KindClass(domain.KindIGCommentHide); got != confirm.ClassWrite {
		t.Fatalf("KindClass(KindIGCommentHide) = %q, want write", got)
	}
	if got := ops.KindClass(domain.KindIGCommentReply); got != confirm.ClassWrite {
		t.Fatalf("KindClass(KindIGCommentReply) = %q, want write", got)
	}

	g := confirm.NewGate(bytes.Repeat([]byte{0x42}, 32))
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	opMeta := confirm.OpMeta{
		ID:        "op_ig_del_1",
		Digest:    "abc123",
		Principal: "local",
		Preview:   "delete igc_002",
		ExpiresAt: now.Add(10 * time.Minute),
	}

	cases := []struct {
		name        string
		in          confirm.GateInput
		wantKind    confirm.DecisionKind
		wantChannel confirm.Channel
		wantCode    errs.Code
	}{
		{
			name: "mrtr-allowed",
			in: confirm.GateInput{
				Class:     ops.KindClass(domain.KindIGCommentDelete),
				Caps:      confirm.Caps{MRTRForm: true},
				Era:       confirm.EraModern,
				Transport: confirm.TransportHTTPStateless,
				Mode:      confirm.ModeLocal,
				Source:    confirm.SourceInteractive,
				Op:        opMeta,
				Now:       now,
			},
			wantKind:    confirm.DecisionNeedInput,
			wantChannel: confirm.ChannelMRTR,
		},
		{
			name: "elicitation-allowed",
			in: confirm.GateInput{
				Class:     ops.KindClass(domain.KindIGCommentDelete),
				Caps:      confirm.Caps{ElicitationForm: true},
				Era:       confirm.EraLegacy,
				Transport: confirm.TransportHTTPStateful,
				Mode:      confirm.ModeLocal,
				Source:    confirm.SourceInteractive,
				Op:        opMeta,
				Now:       now,
			},
			wantKind:    confirm.DecisionNeedInput,
			wantChannel: confirm.ChannelElicitation,
		},
		{
			name: "approval_link-allowed",
			in: confirm.GateInput{
				Class:     ops.KindClass(domain.KindIGCommentDelete),
				Caps:      confirm.Caps{},
				Era:       confirm.EraModern,
				Transport: confirm.TransportHTTPStateless,
				Mode:      confirm.ModeRemote,
				Source:    confirm.SourceInteractive,
				Op:        opMeta,
				Now:       now,
			},
			wantKind:    confirm.DecisionPending,
			wantChannel: confirm.ChannelApprovalLink,
		},
		{
			name: "tool_code-denied",
			in: confirm.GateInput{
				Class:           ops.KindClass(domain.KindIGCommentDelete),
				Caps:            confirm.Caps{},
				Era:             confirm.EraModern,
				Transport:       confirm.TransportStdio,
				Mode:            confirm.ModeLocal,
				ToolCodeEnabled: true,
				Source:          confirm.SourceInteractive,
				Op:              opMeta,
				Now:             now,
			},
			wantKind: confirm.DecisionDeny,
			wantCode: errs.CodeConfirmationDenied,
		},
		{
			name: "scheduled-denied",
			in: confirm.GateInput{
				Class:     ops.KindClass(domain.KindIGCommentDelete),
				Caps:      confirm.Caps{MRTRForm: true},
				Era:       confirm.EraModern,
				Transport: confirm.TransportStdio,
				Mode:      confirm.ModeLocal,
				Source:    confirm.SourceScheduled,
				Op:        opMeta,
				Now:       now,
			},
			wantKind: confirm.DecisionDeny,
			wantCode: errs.CodeConfirmationDenied,
		},
		{
			name: "ig_hide_comment/tool_code-allowed",
			in: confirm.GateInput{
				Class:           ops.KindClass(domain.KindIGCommentHide),
				Caps:            confirm.Caps{},
				Era:             confirm.EraModern,
				Transport:       confirm.TransportStdio,
				Mode:            confirm.ModeLocal,
				ToolCodeEnabled: true,
				Source:          confirm.SourceInteractive,
				Op:              opMeta,
				Now:             now,
			},
			wantKind:    confirm.DecisionPending,
			wantChannel: confirm.ChannelToolCode,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := g.Decide(tc.in)
			if dec.Kind() != tc.wantKind {
				t.Fatalf("Decide() kind = %s (%#v), want %s", dec.Kind(), dec, tc.wantKind)
			}
			switch d := dec.(type) {
			case confirm.NeedInput:
				if d.Channel != tc.wantChannel {
					t.Errorf("NeedInput.Channel = %q, want %q", d.Channel, tc.wantChannel)
				}
			case confirm.Pending:
				if d.Channel != tc.wantChannel {
					t.Errorf("Pending.Channel = %q, want %q", d.Channel, tc.wantChannel)
				}
			case confirm.Deny:
				if d.Code != tc.wantCode {
					t.Errorf("Deny.Code = %q, want %q", d.Code, tc.wantCode)
				}
			case confirm.Proceed:
				t.Errorf("unexpected Proceed on round one: %+v", d)
			}
		})
	}
}
