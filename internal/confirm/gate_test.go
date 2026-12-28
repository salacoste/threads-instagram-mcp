package confirm_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

func testStateKey() []byte {
	return []byte("0123456789abcdef0123456789abcdef")
}

func sampleOpMeta() confirm.OpMeta {
	return confirm.OpMeta{
		ID:        "op_0001",
		Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Principal: "p1",
		Preview:   "Hello world",
		ExpiresAt: testkit.T0.Add(15 * time.Minute),
	}
}

func capsFromName(name string) confirm.Caps {
	switch name {
	case "mrtr":
		return confirm.Caps{MRTRForm: true}
	case "elicitation":
		return confirm.Caps{ElicitationForm: true}
	default:
		return confirm.Caps{}
	}
}

type matrixRow struct {
	Class    string `json:"class"`
	Caps     string `json:"caps"`
	Era      string `json:"era"`
	Transport string `json:"transport"`
	Mode     string `json:"mode"`
	ToolCode bool   `json:"tool_code"`
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Channel  string `json:"channel"`
	Reason   string `json:"reason"`
}

// T-05-03-1
// FR-033 AC1
func TestGate_ChannelMatrix(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "gate_matrix.golden.json"))
	if err != nil {
		t.Fatalf("read gate_matrix.golden.json: %v", err)
	}
	var rows []matrixRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("unmarshal gate_matrix.golden.json: %v", err)
	}
	if len(rows) != 288 {
		t.Fatalf("gate_matrix.golden.json has %d rows, want 288", len(rows))
	}

	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	for i, row := range rows {
		name := fmt.Sprintf("%03d_%s_%s_%s_%s_%s_tc%v_%s",
			i, row.Class, row.Caps, row.Era, row.Transport, row.Mode, row.ToolCode, row.Source)
		t.Run(name, func(t *testing.T) {
			dec := gate.Decide(confirm.GateInput{
				Class:           confirm.Class(row.Class),
				Caps:            capsFromName(row.Caps),
				Era:             confirm.Era(row.Era),
				Transport:       confirm.Transport(row.Transport),
				Mode:            confirm.Mode(row.Mode),
				ToolCodeEnabled: row.ToolCode,
				Source:          confirm.Source(row.Source),
				Op:              op,
				Now:             testkit.T0,
			})

			if string(dec.Kind()) != row.Kind {
				t.Fatalf("Kind = %q, want %q (dec=%#v)", dec.Kind(), row.Kind, dec)
			}

			switch d := dec.(type) {
			case confirm.NeedInput:
				if string(d.Channel) != row.Channel {
					t.Errorf("NeedInput.Channel = %q, want %q", d.Channel, row.Channel)
				}
				if d.RequestState == "" {
					t.Error("NeedInput.RequestState is empty, want signed state")
				}
			case confirm.Pending:
				if string(d.Channel) != row.Channel {
					t.Errorf("Pending.Channel = %q, want %q", d.Channel, row.Channel)
				}
			case confirm.Deny:
				if row.Channel != "" {
					t.Errorf("expected channel %q, got Deny(%q)", row.Channel, d.Reason)
				}
				if d.Reason != row.Reason {
					t.Errorf("Deny.Reason = %q, want %q", d.Reason, row.Reason)
				}
				if d.Err().Code != errs.CodeConfirmationDenied {
					t.Errorf("Deny.Err().Code = %q, want %q", d.Err().Code, errs.CodeConfirmationDenied)
				}
			case confirm.Proceed:
				t.Fatalf("round 1 must never return Proceed: %#v", d)
			}
		})
	}
}

// T-05-03-2
// FR-036 AC1
func TestGate_DestructiveNeverToolCodeOrScheduled(t *testing.T) {
	type tc struct {
		name      string
		caps      confirm.Caps
		era       confirm.Era
		transport confirm.Transport
		mode      confirm.Mode
		toolCode  bool
		source    confirm.Source
	}

	// Explicit 24-row table covering local+tool_code=on without usable forms (10 rows)
	// and scheduled destructive combinations across caps/era/transport/mode/tool_code (14 rows).
	cases := []tc{
		// Interactive local + tool_code=on with no usable form channel (10 rows):
		{"interactive_modern_none_stdio", confirm.Caps{}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_modern_none_stateless", confirm.Caps{}, confirm.EraModern, confirm.TransportHTTPStateless, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_modern_none_stateful", confirm.Caps{}, confirm.EraModern, confirm.TransportHTTPStateful, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_modern_elicit_stdio", confirm.Caps{ElicitationForm: true}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_modern_elicit_stateless", confirm.Caps{ElicitationForm: true}, confirm.EraModern, confirm.TransportHTTPStateless, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_modern_elicit_stateful", confirm.Caps{ElicitationForm: true}, confirm.EraModern, confirm.TransportHTTPStateful, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_legacy_none_stdio", confirm.Caps{}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_legacy_none_stateful", confirm.Caps{}, confirm.EraLegacy, confirm.TransportHTTPStateful, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_legacy_mrtr_stdio", confirm.Caps{MRTRForm: true}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceInteractive},
		{"interactive_legacy_mrtr_stateful", confirm.Caps{MRTRForm: true}, confirm.EraLegacy, confirm.TransportHTTPStateful, confirm.ModeLocal, true, confirm.SourceInteractive},

		// Scheduled destructive (14 rows across caps/era/transport/mode/tool_code):
		{"sched_modern_mrtr_stdio_local_on", confirm.Caps{MRTRForm: true}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_modern_mrtr_stdio_local_off", confirm.Caps{MRTRForm: true}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, false, confirm.SourceScheduled},
		{"sched_modern_mrtr_stateless_remote_on", confirm.Caps{MRTRForm: true}, confirm.EraModern, confirm.TransportHTTPStateless, confirm.ModeRemote, true, confirm.SourceScheduled},
		{"sched_modern_mrtr_stateful_remote_off", confirm.Caps{MRTRForm: true}, confirm.EraModern, confirm.TransportHTTPStateful, confirm.ModeRemote, false, confirm.SourceScheduled},
		{"sched_modern_none_stdio_local_on", confirm.Caps{}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_modern_none_stateless_remote_off", confirm.Caps{}, confirm.EraModern, confirm.TransportHTTPStateless, confirm.ModeRemote, false, confirm.SourceScheduled},
		{"sched_modern_elicit_stdio_local_on", confirm.Caps{ElicitationForm: true}, confirm.EraModern, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_legacy_elicit_stdio_local_on", confirm.Caps{ElicitationForm: true}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_legacy_elicit_stdio_local_off", confirm.Caps{ElicitationForm: true}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, false, confirm.SourceScheduled},
		{"sched_legacy_elicit_stateful_remote_on", confirm.Caps{ElicitationForm: true}, confirm.EraLegacy, confirm.TransportHTTPStateful, confirm.ModeRemote, true, confirm.SourceScheduled},
		{"sched_legacy_none_stdio_local_on", confirm.Caps{}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_legacy_none_stateful_remote_off", confirm.Caps{}, confirm.EraLegacy, confirm.TransportHTTPStateful, confirm.ModeRemote, false, confirm.SourceScheduled},
		{"sched_legacy_none_stateless_local_on", confirm.Caps{}, confirm.EraLegacy, confirm.TransportHTTPStateless, confirm.ModeLocal, true, confirm.SourceScheduled},
		{"sched_legacy_mrtr_stdio_local_off", confirm.Caps{MRTRForm: true}, confirm.EraLegacy, confirm.TransportStdio, confirm.ModeLocal, false, confirm.SourceScheduled},
	}

	if len(cases) != 24 {
		t.Fatalf("expected 24 explicit rows, got %d", len(cases))
	}

	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dec := gate.Decide(confirm.GateInput{
				Class:           confirm.ClassDestructive,
				Caps:            c.caps,
				Era:             c.era,
				Transport:       c.transport,
				Mode:            c.mode,
				ToolCodeEnabled: c.toolCode,
				Source:          c.source,
				Op:              op,
				Now:             testkit.T0,
			})
			deny, ok := dec.(confirm.Deny)
			if !ok {
				t.Fatalf("Decide() = %#v, want Deny{destructive_requires_human}", dec)
			}
			if deny.Reason != "destructive_requires_human" {
				t.Errorf("Deny.Reason = %q, want destructive_requires_human", deny.Reason)
			}
		})
	}
}

// T-05-03-3
// FR-033 AC3
func TestGate_NoChannel_DenyWithHint(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	t.Run("local_write_no_forms_tool_code_off", func(t *testing.T) {
		dec := gate.Decide(confirm.GateInput{
			Class:           confirm.ClassWrite,
			Caps:            confirm.Caps{},
			Era:             confirm.EraModern,
			Transport:       confirm.TransportStdio,
			Mode:            confirm.ModeLocal,
			ToolCodeEnabled: false,
			Source:          confirm.SourceInteractive,
			Op:              op,
			Now:             testkit.T0,
		})
		deny, ok := dec.(confirm.Deny)
		if !ok {
			t.Fatalf("Decide() = %#v, want Deny", dec)
		}
		if deny.Hint == "" {
			t.Fatal("Deny.Hint is empty")
		}
		if !strings.Contains(deny.Hint, "confirm.tool_code=true") {
			t.Errorf("Deny.Hint = %q, must mention confirm.tool_code=true", deny.Hint)
		}
		if !strings.Contains(strings.ToLower(deny.Hint), "form") {
			t.Errorf("Deny.Hint = %q, must mention form", deny.Hint)
		}
	})

	t.Run("destructive_no_forms", func(t *testing.T) {
		for _, tcEnabled := range []bool{false, true} {
			dec := gate.Decide(confirm.GateInput{
				Class:           confirm.ClassDestructive,
				Caps:            confirm.Caps{},
				Era:             confirm.EraModern,
				Transport:       confirm.TransportStdio,
				Mode:            confirm.ModeLocal,
				ToolCodeEnabled: tcEnabled,
				Source:          confirm.SourceInteractive,
				Op:              op,
				Now:             testkit.T0,
			})
			deny, ok := dec.(confirm.Deny)
			if !ok {
				t.Fatalf("tool_code=%v: Decide() = %#v, want Deny", tcEnabled, dec)
			}
			if !strings.Contains(deny.Hint, "MRTR") {
				t.Errorf("tool_code=%v: Deny.Hint = %q, must mention MRTR", tcEnabled, deny.Hint)
			}
			if !strings.Contains(deny.Hint, "elicitation") {
				t.Errorf("tool_code=%v: Deny.Hint = %q, must mention elicitation", tcEnabled, deny.Hint)
			}
			if strings.Contains(deny.Hint, "tool_code") {
				t.Errorf("tool_code=%v: Deny.Hint = %q, must NOT mention tool_code for destructive", tcEnabled, deny.Hint)
			}
		}
	})
}

// T-05-03-4
// FR-033 AC1
func TestGate_PureAndDeterministic(t *testing.T) {
	testkit.NoNetwork(t)
	gate := confirm.NewGate(testStateKey())

	in := confirm.GateInput{
		Class:           confirm.ClassWrite,
		Caps:            confirm.Caps{MRTRForm: true},
		Era:             confirm.EraModern,
		Transport:       confirm.TransportStdio,
		Mode:            confirm.ModeLocal,
		ToolCodeEnabled: true,
		Source:          confirm.SourceInteractive,
		Op:              sampleOpMeta(),
		Now:             testkit.T0,
	}

	d1 := gate.Decide(in)
	d2 := gate.Decide(in)
	if !reflect.DeepEqual(d1, d2) {
		t.Fatalf("two calls with identical input differed:\n  d1=%#v\n  d2=%#v", d1, d2)
	}

	inLater := in
	inLater.Now = testkit.T0.Add(time.Hour)
	dLater := gate.Decide(inLater)

	ni1, ok1 := d1.(confirm.NeedInput)
	ni2, ok2 := dLater.(confirm.NeedInput)
	if !ok1 || !ok2 {
		t.Fatalf("expected NeedInput for both calls: d1=%#v dLater=%#v", d1, dLater)
	}
	if ni1.Channel != ni2.Channel {
		t.Errorf("changing in.Now by +1h changed channel from %q to %q", ni1.Channel, ni2.Channel)
	}
}

// T-05-03-5
// FR-033 AC1
func TestGate_ReadAndLocalNotConfirmable(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	for _, cls := range []confirm.Class{confirm.ClassRead, confirm.ClassLocal} {
		t.Run(string(cls), func(t *testing.T) {
			dec := gate.Decide(confirm.GateInput{
				Class:           cls,
				Caps:            confirm.Caps{MRTRForm: true, ElicitationForm: true},
				Era:             confirm.EraModern,
				Transport:       confirm.TransportStdio,
				Mode:            confirm.ModeLocal,
				ToolCodeEnabled: true,
				Source:          confirm.SourceInteractive,
				Op:              op,
				Now:             testkit.T0,
			})
			deny, ok := dec.(confirm.Deny)
			if !ok {
				t.Fatalf("Decide(%s) = %#v, want Deny", cls, dec)
			}
			if deny.Reason != "class_not_confirmable" {
				t.Errorf("Deny.Reason = %q, want class_not_confirmable", deny.Reason)
			}
		})
	}
}

// T-05-03-7
// FR-037 AC1
func TestGate_ToolCodeOnlyLocal(t *testing.T) {
	gate := confirm.NewGate(testStateKey())
	op := sampleOpMeta()

	t.Run("remote_uses_approval_link_not_tool_code", func(t *testing.T) {
		dec := gate.Decide(confirm.GateInput{
			Class:           confirm.ClassWrite,
			Caps:            confirm.Caps{},
			Era:             confirm.EraModern,
			Transport:       confirm.TransportHTTPStateless,
			Mode:            confirm.ModeRemote,
			ToolCodeEnabled: true,
			Source:          confirm.SourceInteractive,
			Op:              op,
			Now:             testkit.T0,
		})
		pending, ok := dec.(confirm.Pending)
		if !ok || pending.Channel != confirm.ChannelApprovalLink {
			t.Fatalf("Decide(remote) = %#v, want Pending{approval_link}", dec)
		}
	})

	t.Run("local_daemon_denies_not_tool_code", func(t *testing.T) {
		for _, mode := range []confirm.Mode{confirm.ModeLocalDaemon, confirm.Mode("daemon")} {
			dec := gate.Decide(confirm.GateInput{
				Class:           confirm.ClassWrite,
				Caps:            confirm.Caps{},
				Era:             confirm.EraModern,
				Transport:       confirm.TransportHTTPStateless,
				Mode:            mode,
				ToolCodeEnabled: true,
				Source:          confirm.SourceInteractive,
				Op:              op,
				Now:             testkit.T0,
			})
			if _, ok := dec.(confirm.Deny); !ok {
				t.Fatalf("Decide(%q) = %#v, want Deny", mode, dec)
			}
		}
	})
}
