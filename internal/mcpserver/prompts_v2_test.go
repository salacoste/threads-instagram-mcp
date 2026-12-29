package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func connectPromptsV2Client(t *testing.T, sdk *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := sdk.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "prompts-v2-unit-test", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func allKnownToolNames() map[string]bool {
	known := make(map[string]bool)
	for _, e := range tools.Registry() {
		known[e.Name] = true
	}
	for _, e := range tools.IGDMCatalog() {
		known[e.Name] = true
	}
	for _, e := range tools.IGAutoDMCatalog() {
		known[e.Name] = true
	}
	for _, e := range tools.CRMCatalog() {
		known[e.Name] = true
	}
	return known
}

func TestPromptsV2_NilServerNoPanic(t *testing.T) {
	RegisterPromptsV2(nil)
	if got := len(PromptV2Names()); got != 6 {
		t.Fatalf("PromptV2Names() len = %d, want 6", got)
	}
}

func TestPromptsV2_ListAllSixAndCoexistWithV1(t *testing.T) {
	sdk := mcp.NewServer(&mcp.Implementation{Name: "prompts-v2-test", Version: "v1.7.0-test"}, nil)
	RegisterPromptsV2(sdk)

	cs := connectPromptsV2Client(t, sdk)
	ctx := context.Background()

	listRes, err := cs.ListPrompts(ctx, &mcp.ListPromptsParams{})
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}

	wantNames := PromptV2Names()
	if len(wantNames) != 6 {
		t.Fatalf("len(PromptV2Names()) = %d, want 6", len(wantNames))
	}
	if len(listRes.Prompts) != len(wantNames) {
		t.Fatalf("len(Prompts) = %d, want %d", len(listRes.Prompts), len(wantNames))
	}

	seen := make(map[string]bool, len(wantNames))
	for _, n := range wantNames {
		seen[n] = false
	}
	for _, p := range listRes.Prompts {
		if _, ok := seen[p.Name]; !ok {
			t.Errorf("unexpected prompt %q", p.Name)
		}
		seen[p.Name] = true
		if p.Title == "" {
			t.Errorf("prompt %q has empty title", p.Name)
		}
		if p.Description == "" {
			t.Errorf("prompt %q has empty description", p.Name)
		}
	}
	for name, ok := range seen {
		if !ok {
			t.Errorf("missing expected v2 prompt %q", name)
		}
	}

	// Verify all 6 v2 prompts coexist cleanly with the 6 v1 prompts (12 total).
	srv, err := New(Options{
		Version: "v1.7.0-test",
		Config:  config.Config{Mode: "local"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	RegisterPromptsV2(srv.SDK())
	csAll := connectPromptClient(t, srv)
	allRes, err := csAll.ListPrompts(ctx, &mcp.ListPromptsParams{})
	if err != nil {
		t.Fatalf("ListPrompts(all): %v", err)
	}
	if len(allRes.Prompts) != 12 {
		t.Fatalf("len(all prompts) = %d, want 12", len(allRes.Prompts))
	}
}

func TestPromptsV2_RenderFullAndDefaultArgs(t *testing.T) {
	sdk := mcp.NewServer(&mcp.Implementation{Name: "prompts-v2-test", Version: "v1.7.0-test"}, nil)
	RegisterPromptsV2(sdk)

	cs := connectPromptsV2Client(t, sdk)
	ctx := context.Background()
	knownTools := allKnownToolNames()

	cases := []struct {
		name           string
		fullArgs       map[string]string
		minimalArgs    map[string]string
		wantTools      []string
		wantSubstrings []string
		wantDefaults   []string
	}{
		{
			name: PromptCompetitorBenchmarkAudit,
			fullArgs: map[string]string{
				"account":     "acme_studio",
				"platform":    "instagram",
				"window_days": "14",
			},
			minimalArgs: map[string]string{
				"account": "acme_studio",
			},
			wantTools: []string{
				"server_diagnostics",
				"intel_quota_status",
				"intel_watchlist_sync",
				"intel_watchlist_benchmark",
				"intel_inspiration_manage",
				"draft_save",
			},
			wantSubstrings: []string{
				"source_inspiration_id",
				"zero HTML scraping",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"30-day", "instagram and threads"},
		},
		{
			name: PromptDMLeadFunnelBlueprint,
			fullArgs: map[string]string{
				"account":     "acme_ig",
				"goal":        "deliver PDF lead magnet",
				"keyword":     "GUIDE",
				"destination": "hubspot",
			},
			minimalArgs: map[string]string{
				"account": "acme_ig",
				"goal":    "deliver PDF lead magnet",
				"keyword": "GUIDE",
			},
			wantTools: []string{
				"server_diagnostics",
				"ig_dm_flow_set",
				"ig_dm_flow_simulate",
				"crm_leads_list",
				"crm_lead_delete",
			},
			wantSubstrings: []string{
				"Follow-Gate",
				"HUMAN_AGENT",
				"24-hour",
				"HMAC-SHA256",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"HMAC-SHA256 webhook outbox (generic)"},
		},
		{
			name: PromptAdLibraryCreativeTeardown,
			fullArgs: map[string]string{
				"countries": "DE,FR",
				"query":     "running shoes",
				"platform":  "instagram",
			},
			minimalArgs: map[string]string{
				"countries": "US",
				"query":     "running shoes",
			},
			wantTools: []string{
				"server_diagnostics",
				"intel_quota_status",
				"meta_ad_library_search",
				"intel_inspiration_manage",
				"draft_save",
			},
			wantSubstrings: []string{
				"days_active",
				"EU/UK DSA",
				"ad_snapshot_url",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"all Meta publisher platforms"},
		},
		{
			name: PromptSponsorMediaKitPitch,
			fullArgs: map[string]string{
				"account":     "creator_main",
				"brand_name":  "Acme Outdoor",
				"window_days": "90",
			},
			minimalArgs: map[string]string{
				"account":    "creator_main",
				"brand_name": "Acme Outdoor",
			},
			wantTools: []string{
				"server_diagnostics",
				"analytics_snapshot",
				"analytics_growth_report",
				"analytics_best_time",
				"analytics_media_kit",
			},
			wantSubstrings: []string{
				`format: "both"`,
				"threads-instagram-mcp://media-kit/{id}.pdf",
				"Acme Outdoor",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"30-day"},
		},
		{
			name: PromptReelsCoverAndHookReview,
			fullArgs: map[string]string{
				"video_path": "/tmp/reel-cut.mp4",
				"account":    "creator_ig",
				"topic":      "behind the scenes studio tour",
			},
			minimalArgs: map[string]string{
				"video_path": "/tmp/reel-cut.mp4",
				"account":    "creator_ig",
			},
			wantTools: []string{
				"server_diagnostics",
				"media_prepare_video",
				"media_extract_cover",
				"media_stage",
				"ig_search_audio",
				"ig_publish",
			},
			wantSubstrings: []string{
				"contact_sheet_count: 4",
				"audio_configuration",
				"first_comment",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"/tmp/reel-cut.mp4"},
		},
		{
			name: PromptAgencyClientApprovalBatch,
			fullArgs: map[string]string{
				"account":        "client_alpha",
				"campaign_label": "Q4-Launch",
				"count":          "5",
			},
			minimalArgs: map[string]string{
				"account":        "client_alpha",
				"campaign_label": "Q4-Launch",
			},
			wantTools: []string{
				"server_diagnostics",
				"draft_list",
				"draft_promote",
			},
			wantSubstrings: []string{
				"/api/v1/review-links",
				"ClassDestructive",
				"pending_op_id",
				"flow.autobound",
				"<untrusted-content>",
				"dry_run",
				"human confirmation",
			},
			wantDefaults: []string{"3 draft(s)"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/full", func(t *testing.T) {
			res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
				Name:      tc.name,
				Arguments: tc.fullArgs,
			})
			if err != nil {
				t.Fatalf("GetPrompt(%s, full): %v", tc.name, err)
			}
			txt := promptText(t, res)
			for _, toolName := range tc.wantTools {
				if !knownTools[toolName] {
					t.Fatalf("test references unknown tool %q", toolName)
				}
				if !strings.Contains(txt, toolName) {
					t.Errorf("prompt %s missing expected tool reference %q", tc.name, toolName)
				}
			}
			for _, sub := range tc.wantSubstrings {
				if !strings.Contains(txt, sub) {
					t.Errorf("prompt %s missing expected content %q", tc.name, sub)
				}
			}
		})

		t.Run(tc.name+"/defaults", func(t *testing.T) {
			res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
				Name:      tc.name,
				Arguments: tc.minimalArgs,
			})
			if err != nil {
				t.Fatalf("GetPrompt(%s, minimal): %v", tc.name, err)
			}
			txt := promptText(t, res)
			for _, def := range tc.wantDefaults {
				if !strings.Contains(txt, def) {
					t.Errorf("prompt %s default render missing %q", tc.name, def)
				}
			}
		})
	}
}

func TestPromptsV2_MissingRequiredArgsRejected(t *testing.T) {
	sdk := mcp.NewServer(&mcp.Implementation{Name: "prompts-v2-test", Version: "v1.7.0-test"}, nil)
	RegisterPromptsV2(sdk)

	cs := connectPromptsV2Client(t, sdk)
	ctx := context.Background()

	cases := []struct {
		name      string
		args      map[string]string
		missingOf string
	}{
		{
			name:      PromptCompetitorBenchmarkAudit,
			args:      map[string]string{"account": "   "},
			missingOf: "account",
		},
		{
			name:      PromptDMLeadFunnelBlueprint,
			args:      map[string]string{"goal": "quiz", "keyword": "START"},
			missingOf: "account",
		},
		{
			name:      PromptDMLeadFunnelBlueprint,
			args:      map[string]string{"account": "acme", "keyword": "START"},
			missingOf: "goal",
		},
		{
			name:      PromptDMLeadFunnelBlueprint,
			args:      map[string]string{"account": "acme", "goal": "quiz"},
			missingOf: "keyword",
		},
		{
			name:      PromptAdLibraryCreativeTeardown,
			args:      map[string]string{"query": "coffee"},
			missingOf: "countries",
		},
		{
			name:      PromptAdLibraryCreativeTeardown,
			args:      map[string]string{"countries": "DE,FR"},
			missingOf: "query",
		},
		{
			name:      PromptSponsorMediaKitPitch,
			args:      map[string]string{"brand_name": "Acme"},
			missingOf: "account",
		},
		{
			name:      PromptSponsorMediaKitPitch,
			args:      map[string]string{"account": "creator"},
			missingOf: "brand_name",
		},
		{
			name:      PromptReelsCoverAndHookReview,
			args:      map[string]string{"account": "creator"},
			missingOf: "video_path",
		},
		{
			name:      PromptReelsCoverAndHookReview,
			args:      map[string]string{"video_path": "/tmp/v.mp4"},
			missingOf: "account",
		},
		{
			name:      PromptAgencyClientApprovalBatch,
			args:      map[string]string{"campaign_label": "Q4"},
			missingOf: "account",
		},
		{
			name:      PromptAgencyClientApprovalBatch,
			args:      map[string]string{"account": "client"},
			missingOf: "campaign_label",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/missing_"+tc.missingOf, func(t *testing.T) {
			_, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
				Name:      tc.name,
				Arguments: tc.args,
			})
			if err == nil {
				t.Fatalf("GetPrompt(%s) missing %q succeeded, want error", tc.name, tc.missingOf)
			}
			if !strings.Contains(err.Error(), tc.missingOf) {
				t.Errorf("error %q should mention missing arg %q", err.Error(), tc.missingOf)
			}
		})
	}
}
