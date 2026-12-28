package mcp_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-03-07-6
// FR-016 AC1
// FR-016 AC3
// FR-003 AC2
func TestMCP_Both_ServerDiagnostics_GrantAndRule2027Warnings(t *testing.T) {
	raw, err := os.ReadFile("testdata/server_diagnostics/warnings_w1.golden.json")
	if err != nil {
		t.Fatalf("reading golden: %v", err)
	}
	var want any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("decoding golden: %v", err)
	}

	now := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withNow(now), withMetafakeSeed("two-accounts"))
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, now.Add(10*24*time.Hour), allThreadsScopes())
			ts.seedAccount("local", metafake.SecondAccountID, "bob", metafake.SecondAccountToken, now.Add(60*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)
			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}

			body := structured(t, res)
			got := normalize(t, body["warnings"])
			got = substituteSentinels(t, "$.warnings", got, want)
			if !reflect.DeepEqual(got, want) {
				gb, _ := json.MarshalIndent(got, "", "  ")
				wb, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("server_diagnostics.warnings differs from warnings_w1.golden.json\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
			}
		})
	}
}

// T-05-07-7
// FR-037 AC3
func TestMCP_Both_ServerDiagnostics_ToolCodeWarning(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/tool_code_on", func(t *testing.T) {
			ts := newServer(t, withMode("local"), withToolCode(true))
			c := connect(t, ts, era, tpStdio)

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			confirmSec, ok := body["confirm"].(map[string]any)
			if !ok {
				t.Fatalf("confirm section missing when tool_code=true: %+v", body)
			}
			channels, ok := confirmSec["channels"].([]any)
			if !ok || len(channels) != 1 {
				t.Fatalf("confirm.channels = %+v, want 1 channel", confirmSec["channels"])
			}
			ch, _ := channels[0].(map[string]any)
			if ch["name"] != "tool_code" {
				t.Errorf("channel name = %v, want tool_code", ch["name"])
			}
			if ch["warning"] != confirm.ToolCodeWarning {
				t.Errorf("channel warning = %q, want %q", ch["warning"], confirm.ToolCodeWarning)
			}
		})

		t.Run(era+"/tool_code_off", func(t *testing.T) {
			ts := newServer(t, withMode("local"), withToolCode(false))
			c := connect(t, ts, era, tpStdio)

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics returned isError: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			if _, exists := body["confirm"]; exists {
				t.Errorf("confirm section should be absent when tool_code=false, got %+v", body["confirm"])
			}
		})
	}
}
