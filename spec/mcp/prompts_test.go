package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-25-01-1
// FR-221 AC1
// NFR-25-1
// NFR-25-3
func TestMCP_Both_Prompts_ListAndGet(t *testing.T) {
	wantPrompts := []struct {
		name         string
		args         map[string]string
		wantSubstrs  []string
		requiredArgs []string
	}{
		{
			name:         mcpserver.PromptDraftThread,
			args:         map[string]string{"topic": "Ship v1.1.0", "length": "chain"},
			wantSubstrs:  []string{"threads_post", "threads_post_chain", mcpserver.PlatformLimitsResourceURI},
			requiredArgs: []string{"topic"},
		},
		{
			name:        mcpserver.PromptTriageInbox,
			args:        map[string]string{"days": "5"},
			wantSubstrs: []string{"inbox_list", "ig_list_comments", "threads_list_replies", "ig_private_reply"},
		},
		{
			name:        mcpserver.PromptWhatWorked,
			args:        map[string]string{"period": "28d"},
			wantSubstrs: []string{"threads_get_insights", "ig_get_insights", mcpserver.PlatformLimitsResourceURI},
		},
		{
			name:         mcpserver.PromptRepurposeThreadsToIG,
			args:         map[string]string{"post_id": "179000123", "format": "trial_reel"},
			wantSubstrs:  []string{"threads_get_post", "ig_publish", "179000123"},
			requiredArgs: []string{"post_id"},
		},
		{
			name:        mcpserver.PromptAnalyticsReport,
			args:        map[string]string{"since": "2026-12-01", "until": "2026-12-29"},
			wantSubstrs: []string{"threads_get_insights", "ig_get_insights", "views"},
		},
		{
			name:        mcpserver.PromptTrialReelIdeation,
			args:        map[string]string{"competitor_username": "acme_creator"},
			wantSubstrs: []string{"ig_business_discovery", "ig_search_hashtag", "ig_publish", "acme_creator"},
		},
	}

	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave1(), withMode("local"))
			c := connect(t, ts, era, tpStdio)

			listRes, err := c.cs.ListPrompts(opCtx(t), &mcp.ListPromptsParams{})
			if err != nil {
				t.Fatalf("ListPrompts: %v", err)
			}
			wantTotal := len(wantPrompts) + len(mcpserver.PromptV2Names())
			if len(listRes.Prompts) != wantTotal {
				t.Fatalf("len(ListPrompts) = %d, want %d", len(listRes.Prompts), wantTotal)
			}

			byName := make(map[string]*mcp.Prompt, len(listRes.Prompts))
			for _, p := range listRes.Prompts {
				byName[p.Name] = p
			}

			for _, wp := range wantPrompts {
				p, ok := byName[wp.name]
				if !ok {
					t.Errorf("ListPrompts missing %q", wp.name)
					continue
				}
				if p.Description == "" {
					t.Errorf("prompt %q has empty description", wp.name)
				}
				for _, reqArg := range wp.requiredArgs {
					found := false
					for _, a := range p.Arguments {
						if a.Name == reqArg && a.Required {
							found = true
							break
						}
					}
					if !found {
						t.Errorf("prompt %q missing required argument %q", wp.name, reqArg)
					}
				}

				got, err := c.cs.GetPrompt(opCtx(t), &mcp.GetPromptParams{
					Name:      wp.name,
					Arguments: wp.args,
				})
				if err != nil {
					t.Fatalf("GetPrompt(%s): %v", wp.name, err)
				}
				if len(got.Messages) == 0 {
					t.Fatalf("GetPrompt(%s) returned 0 messages", wp.name)
				}
				tc, ok := got.Messages[0].Content.(*mcp.TextContent)
				if !ok || tc == nil || tc.Text == "" {
					t.Fatalf("GetPrompt(%s) message[0] has no text content", wp.name)
				}
				for _, sub := range wp.wantSubstrs {
					if !strings.Contains(tc.Text, sub) {
						t.Errorf("GetPrompt(%s) missing substring %q", wp.name, sub)
					}
				}
			}

			// Path traversal in account argument must be rejected safely on both eras.
			if _, err := c.cs.GetPrompt(opCtx(t), &mcp.GetPromptParams{
				Name: mcpserver.PromptDraftThread,
				Arguments: map[string]string{
					"topic":   "Traversal check",
					"account": "../../etc/passwd",
				},
			}); err == nil {
				t.Errorf("GetPrompt accepted path traversal account ../../etc/passwd")
			}
		})
	}
}

// T-25-01-2
// FR-222 AC1
func TestMCP_Both_PlatformLimitsResource(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t, withWave1(), withMode("local"))
			c := connect(t, ts, era, tpStdio)

			listRes, err := c.cs.ListResources(opCtx(t), &mcp.ListResourcesParams{})
			if err != nil {
				t.Fatalf("ListResources: %v", err)
			}
			found := false
			for _, r := range listRes.Resources {
				if r.URI == mcpserver.PlatformLimitsResourceURI {
					found = true
					if r.MIMEType != "application/json" {
						t.Errorf("platform-limits MIME = %q, want application/json", r.MIMEType)
					}
				}
			}
			if !found {
				t.Fatalf("ListResources missing %s", mcpserver.PlatformLimitsResourceURI)
			}

			readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{
				URI: mcpserver.PlatformLimitsResourceURI,
			})
			if err != nil {
				t.Fatalf("ReadResource(%s): %v", mcpserver.PlatformLimitsResourceURI, err)
			}
			if len(readRes.Contents) != 1 {
				t.Fatalf("len(Contents) = %d, want 1", len(readRes.Contents))
			}

			var doc map[string]any
			if err := json.Unmarshal([]byte(readRes.Contents[0].Text), &doc); err != nil {
				t.Fatalf("unmarshal platform-limits JSON: %v", err)
			}

			threadsSec, _ := doc["threads"].(map[string]any)
			if threadsSec["text_max_chars"] != float64(500) {
				t.Errorf("threads.text_max_chars = %v, want 500", threadsSec["text_max_chars"])
			}
			igSec, _ := doc["instagram"].(map[string]any)
			if igSec["caption_max_chars"] != float64(2200) {
				t.Errorf("instagram.caption_max_chars = %v, want 2200", igSec["caption_max_chars"])
			}
			if igSec["dm_text_max_utf8_bytes"] != float64(1000) || igSec["private_reply_max_utf8_bytes"] != float64(1000) {
				t.Errorf("instagram DM/private_reply UTF-8 limit = (%v, %v), want (1000, 1000)",
					igSec["dm_text_max_utf8_bytes"], igSec["private_reply_max_utf8_bytes"])
			}
			retired, _ := doc["retired_metrics"].(map[string]any)
			for _, k := range []string{"impressions", "plays", "video_views", "profile_views"} {
				if retired[k] != "views" {
					t.Errorf("retired_metrics[%q] = %v, want views", k, retired[k])
				}
			}
		})
	}
}

// T-25-02-1
// FR-224 AC1
func TestMCP_Both_ServerDiagnostics_DMStatusAndDefaultAccount(t *testing.T) {
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for _, era := range bothEras {
		t.Run(era+"/dm_human_agent_on", func(t *testing.T) {
			ts := newServer(t,
				withMode("local"),
				withEnableIGDM(),
				withIGDMHumanAgent(),
			)
			c := connect(t, ts, era, tpStdio)
			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
			}
			body := structured(t, res)

			dmStatus, ok := body["dm_status"].(map[string]any)
			if !ok {
				t.Fatalf("missing dm_status: %+v", body)
			}
			if dmStatus["enabled"] != true || dmStatus["human_agent_enabled"] != true {
				t.Errorf("dm_status = %+v, want enabled=true human_agent_enabled=true", dmStatus)
			}
			if dmStatus["setup_doc_url"] != "docs/guides/instagram-dms.md" {
				t.Errorf("dm_status.setup_doc_url = %v, want docs/guides/instagram-dms.md", dmStatus["setup_doc_url"])
			}
			if _, exists := body["default_account_summary"]; exists {
				t.Errorf("default_account_summary should be omitted when no default account exists, got %+v", body["default_account_summary"])
			}
		})

		t.Run(era+"/default_account_summary", func(t *testing.T) {
			ts := newServer(t,
				withWave1(),
				withNow(now),
				withMode("local"),
				withEnableIGDM(),
			)
			ts.seedAccount("local", metafake.OneAccountID, "alice", metafake.OneAccountToken, now.Add(30*24*time.Hour), allThreadsScopes())

			c := connect(t, ts, era, tpStdio)
			setRes := c.call("accounts_set_default", map[string]any{"account": "alice"})
			if setRes.IsError {
				t.Fatalf("accounts_set_default isError: %+v", setRes.StructuredContent)
			}

			res := c.call("server_diagnostics", map[string]any{})
			if res.IsError {
				t.Fatalf("server_diagnostics isError: %+v", res.StructuredContent)
			}
			body := structured(t, res)

			dmStatus, ok := body["dm_status"].(map[string]any)
			if !ok {
				t.Fatalf("missing dm_status: %+v", body)
			}
			if dmStatus["enabled"] != true {
				t.Errorf("dm_status.enabled = %v, want true", dmStatus["enabled"])
			}

			defAcct, ok := body["default_account_summary"].(map[string]any)
			if !ok {
				t.Fatalf("missing default_account_summary: %+v", body)
			}
			if defAcct["platform"] != "threads" || defAcct["handle"] != "alice" || defAcct["auth_profile"] != "threads" {
				t.Errorf("default_account_summary = %+v, want threads/alice/threads", defAcct)
			}
		})
	}
}
