package mcp_test

import (
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// T-01-10-7
// FR-004 AC3
func TestMCP_Both_ToolsList_RespectsToolsetsFlag(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			t.Run("only-ops", func(t *testing.T) {
				probe, h := writeProbe()
				ts := newServer(t, withToolsets("ops"), withExtraTool(probe, h))
				c := connect(t, ts, era, tpStdio)

				got := c.listNames()
				want := []string{"server_diagnostics"}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("tools/list = %v, want %v", got, want)
				}
			})

			t.Run("default-toolsets-include-threads-write", func(t *testing.T) {
				probe, h := writeProbe()
				ts := newServer(t, withExtraTool(probe, h))
				c := connect(t, ts, era, tpStdio)

				got := c.listNames()
				want := []string{"server_diagnostics", "spec_write_probe"}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("tools/list = %v, want %v", got, want)
				}
			})

			t.Run("call-of-disabled-toolset-tool-is-tool_disabled", func(t *testing.T) {
				probe, h := writeProbe()
				ts := newServer(t, withToolsets("ops"), withExtraTool(probe, h))
				c := connect(t, ts, era, tpStdio)

				res := c.call("spec_write_probe", map[string]any{})
				assertToolDisabled(t, res, "spec_write_probe", "threads.write", "toolset_disabled")
			})
		})
	}
}

// assertToolDisabled checks the wire form of a disabled tool call (architecture section 10):
// a CallToolResult with isError and structuredContent.error.kind "tool_disabled", whose
// details name the tool, its toolset and the reason.
func assertToolDisabled(t *testing.T, res *mcp.CallToolResult, tool, toolset, reason string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("isError = false, want true; result = %+v", res)
	}
	errObj, _ := structured(t, res)["error"].(map[string]any)
	if errObj == nil {
		t.Fatalf("structuredContent has no error object: %+v", res.StructuredContent)
	}
	if got := errObj["kind"]; got != "tool_disabled" {
		t.Errorf("error.kind = %v, want tool_disabled", got)
	}
	details, _ := errObj["details"].(map[string]any)
	if details == nil {
		t.Fatalf("error.details is missing: %+v", errObj)
	}
	want := map[string]any{"tool": tool, "toolset": toolset, "reason": reason}
	for k, v := range want {
		if details[k] != v {
			t.Errorf("error.details.%s = %v, want %v", k, details[k], v)
		}
	}
}

// T-01-10-8
// FR-004 AC4
// FR-005 AC1
func TestMCP_Both_ReadOnly_HidesAndRejects(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			probe, h := writeProbe()
			ts := newServer(t, withReadonly(), withExtraTool(probe, h))
			c := connect(t, ts, era, tpStdio)

			t.Run("list-hides-write-tool", func(t *testing.T) {
				got := c.listNames()
				want := []string{"server_diagnostics"}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("tools/list = %v, want %v", got, want)
				}
			})

			t.Run("direct-call-is-tool_disabled-readonly", func(t *testing.T) {
				res := c.call("spec_write_probe", map[string]any{})
				assertToolDisabled(t, res, "spec_write_probe", "threads.write", "readonly")
			})
		})
	}
}
