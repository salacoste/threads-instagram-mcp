package mcp_test

import (
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// T-01-10-9
// FR-005 AC1
func TestMCP_Both_UnknownTool_JSONRPCError(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t)
			c := connect(t, ts, era, tpStdio)

			res, err := c.cs.CallTool(opCtx(t), &mcp.CallToolParams{Name: "no_such_tool", Arguments: map[string]any{}})
			if err == nil {
				t.Fatalf("CallTool(no_such_tool) returned a result, want a JSON-RPC error; result = %+v", res)
			}
			var rpcErr *jsonrpc.Error
			if !errors.As(err, &rpcErr) {
				t.Fatalf("error = %v (%T), want *jsonrpc.Error", err, err)
			}
			if rpcErr.Code != jsonrpc.CodeInvalidParams {
				t.Errorf("JSON-RPC code = %d, want %d (invalid params)", rpcErr.Code, jsonrpc.CodeInvalidParams)
			}
		})
	}
}
