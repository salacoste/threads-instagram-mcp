package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-03-02-6
// FR-011 AC1
// FR-003 AC3
func TestMCP_Both_AllReadAndLocalTools_NoMarkerSecrets(t *testing.T) {
	rawArgs, err := os.ReadFile("testdata/redaction/args.json")
	if err != nil {
		t.Fatalf("reading testdata/redaction/args.json: %v", err)
	}
	var argsTable map[string]map[string]any
	if err := json.Unmarshal(rawArgs, &argsTable); err != nil {
		t.Fatalf("decoding testdata/redaction/args.json: %v", err)
	}

	// Enforce completeness: every read or local tool in tools.Catalog() MUST be present
	// in testdata/redaction/args.json so newly added tools can never skip the sweep.
	var sweepTools []string
	for _, entry := range tools.Catalog() {
		if entry.Class != tools.ClassRead && entry.Class != tools.ClassLocal {
			continue
		}
		if _, ok := argsTable[entry.Name]; !ok {
			t.Fatalf("catalog tool %q (class=%s) is missing from spec/mcp/testdata/redaction/args.json", entry.Name, entry.Class)
		}
		sweepTools = append(sweepTools, entry.Name)
	}
	sort.Strings(sweepTools)

	markers := testkit.MarkerSecrets()
	cases := []struct {
		name string
		era  string
		kind transportKind
	}{
		{"modern-stdio", eraModern, tpStdio},
		{"legacy-httpStateful", eraLegacy, tpHTTPStateful},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t,
				withMarkerSecrets(),
				withMetafakeSeed("post-with-thread"),
				withToolsets("accounts", "media", "ops", "threads.read", "threads.write", "insights"),
			)
			// Register the marker token on the metafake account and in the local vault.
			ts.mf.SeedAccount(metafake.Account{
				ID:            metafake.OneAccountID,
				Handle:        metafake.OneAccountHandle,
				Token:         markers.MetaToken,
				Scopes:        allThreadsScopes(),
				Followers:     1000,
				KeywordSearch: true,
			})
			ts.mf.SeedMention(metafake.OneAccountID, "mentioning @metafake_one", "stranger")
			ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, markers.MetaToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			// Seed op_0001 so operation_get, operation_cancel, and operations/{id} all exercise real rows.
			op, err := ts.opsSvc.Prepare(context.Background(), ops.PrepareInput{
				Principal: "local",
				AccountID: "acct_0001",
				Intent:    domain.PostIntent{Text: "redaction sweep op"},
				Preview:   "redaction sweep op",
			})
			if err != nil {
				t.Fatalf("Prepare op: %v", err)
			}

			c := connect(t, ts, tc.era, tc.kind)

			// Run operation_get before operation_cancel so both hit active state cleanly.
			ordered := make([]string, 0, len(sweepTools))
			for _, name := range sweepTools {
				if name != "operation_cancel" {
					ordered = append(ordered, name)
				}
			}
			ordered = append(ordered, "operation_cancel")

			for _, name := range ordered {
				res := c.call(name, argsTable[name])
				if res.IsError {
					t.Errorf("%s (%s): unexpected isError: %+v", name, tc.name, res.StructuredContent)
				}
				scanCallResult(t, tc.name+"/"+name, res)
			}

			// Also trigger an error path (TokenExpired) and scan the error payload.
			ts.mf.Faults().Add(metafake.Fault{Kind: metafake.TokenExpired, Endpoint: "me", Times: 1})
			errRes := c.call("threads_me", map[string]any{})
			if !errRes.IsError {
				t.Errorf("%s: expected isError on TokenExpired fault", tc.name)
			}
			scanCallResult(t, tc.name+"/threads_me_error", errRes)

			// Scan both resources: accounts and operations/{id}.
			for _, uri := range []string{mcpserver.AccountsResourceURI, ops.OperationResourceURI(op.ID)} {
				readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
				if err != nil {
					t.Fatalf("%s: ReadResource(%s): %v", tc.name, uri, err)
				}
				for _, item := range readRes.Contents {
					testkit.ScanForMarkers(t, tc.name+"/resource/"+uri, []byte(item.Text))
				}
			}

			// Scan captured stderr logs.
			testkit.ScanForMarkers(t, tc.name+"/stderr", ts.stderr.Bytes())
		})
	}
}

func scanCallResult(t *testing.T, label string, res *mcp.CallToolResult) {
	t.Helper()
	for i, block := range res.Content {
		if tc, ok := block.(*mcp.TextContent); ok {
			testkit.ScanForMarkers(t, label+"/text", []byte(tc.Text))
		} else {
			b, _ := json.Marshal(block)
			testkit.ScanForMarkers(t, label+"/content["+string(rune('0'+i))+"]", b)
		}
	}
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("%s: marshal structuredContent: %v", label, err)
		}
		testkit.ScanForMarkers(t, label+"/structured", b)
	}
}
