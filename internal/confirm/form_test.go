package confirm_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-05-03-6
// FR-033 AC2
func TestGate_NeedInputForm_Golden(t *testing.T) {
	gate := confirm.NewGate(testStateKey())

	dec := gate.Decide(confirm.GateInput{
		Class:     confirm.ClassWrite,
		Caps:      confirm.Caps{MRTRForm: true},
		Era:       confirm.EraModern,
		Transport: confirm.TransportStdio,
		Mode:      confirm.ModeLocal,
		Source:    confirm.SourceInteractive,
		Op: confirm.OpMeta{
			ID:        "op_0001",
			Digest:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Principal: "p1",
			Preview:   "Hello\nworld",
			ExpiresAt: testkit.T0.Add(15 * time.Minute),
		},
		Now: testkit.T0,
	})

	ni, ok := dec.(confirm.NeedInput)
	if !ok {
		t.Fatalf("Decide() = %#v, want NeedInput", dec)
	}
	if ni.Channel != confirm.ChannelMRTR {
		t.Fatalf("NeedInput.Channel = %q, want mrtr", ni.Channel)
	}

	gotBytes, err := json.MarshalIndent(ni.Form, "", "  ")
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	got := string(gotBytes) + "\n"

	wantBytes, err := os.ReadFile(filepath.Join("testdata", "form_mrtr.golden.json"))
	if err != nil {
		t.Fatalf("read form_mrtr.golden.json: %v", err)
	}
	if got != string(wantBytes) {
		t.Fatalf("NeedInput.Form mismatch:\ngot:\n%s\nwant:\n%s", got, string(wantBytes))
	}

	// Verify structural invariants: verbatim preview, required decision enum, no free text.
	if ni.Form.Message != "Hello\nworld" {
		t.Errorf("Form.Message = %q, want verbatim %q", ni.Form.Message, "Hello\nworld")
	}
	props, ok := ni.Form.Schema["properties"].(map[string]any)
	if !ok || len(props) != 1 {
		t.Fatalf("Form.Schema properties = %#v, want only decision", ni.Form.Schema["properties"])
	}
	if ap, ok := ni.Form.Schema["additionalProperties"].(bool); !ok || ap {
		t.Errorf("Form.Schema additionalProperties = %#v, want false", ni.Form.Schema["additionalProperties"])
	}
}
