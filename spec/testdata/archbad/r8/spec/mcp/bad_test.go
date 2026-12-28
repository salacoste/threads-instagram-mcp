package mcp_test

import (
	"testing"

	_ "github.com/mark3labs/mcp-go/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBad(t *testing.T) {
	_ = mcp.NewClient(nil, nil)
	_ = mcp.NewServer(nil, nil)
	var _ *mcp.Server
	mcp.AddTool(nil, nil, nil)
	var _ mcp.ClientSession
}
