package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func connectPromptClient(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.SDK().Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "prompts-unit-test", Version: "0.0.1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func promptText(t *testing.T, res *mcp.GetPromptResult) string {
	t.Helper()
	if res == nil || len(res.Messages) == 0 {
		t.Fatalf("empty GetPromptResult: %+v", res)
	}
	tc, ok := res.Messages[0].Content.(*mcp.TextContent)
	if !ok || tc == nil {
		t.Fatalf("message[0].Content = %T, want *mcp.TextContent", res.Messages[0].Content)
	}
	return tc.Text
}

func TestPrompts_AllSixRegisteredAndRender(t *testing.T) {
	srv, err := New(Options{
		Version: "v1.1.0-test",
		Config:  config.Config{Mode: "local"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	listRes, err := cs.ListPrompts(ctx, &mcp.ListPromptsParams{})
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}

	wantNames := map[string]bool{
		PromptDraftThread:          false,
		PromptTriageInbox:          false,
		PromptWhatWorked:           false,
		PromptRepurposeThreadsToIG: false,
		PromptAnalyticsReport:      false,
		PromptTrialReelIdeation:    false,
	}
	for _, name := range PromptV2Names() {
		wantNames[name] = false
	}
	if len(listRes.Prompts) != len(wantNames) {
		t.Fatalf("len(Prompts) = %d, want %d", len(listRes.Prompts), len(wantNames))
	}
	for _, p := range listRes.Prompts {
		if _, ok := wantNames[p.Name]; !ok {
			t.Errorf("unexpected prompt %q", p.Name)
		}
		wantNames[p.Name] = true
		if p.Description == "" {
			t.Errorf("prompt %q has empty description", p.Name)
		}
	}
	for name, seen := range wantNames {
		if !seen {
			t.Errorf("missing expected prompt %q", name)
		}
	}

	// Build set of all 55 known tool names to verify prompt tool references.
	knownTools := make(map[string]bool)
	for _, e := range tools.Registry() {
		knownTools[e.Name] = true
	}
	for _, e := range tools.IGDMCatalog() {
		knownTools[e.Name] = true
	}

	cases := []struct {
		name      string
		args      map[string]string
		wantTools []string
	}{
		{
			name:      PromptDraftThread,
			args:      map[string]string{"topic": "Go 1.27 launch", "length": "chain"},
			wantTools: []string{"server_diagnostics", "threads_post", "threads_post_chain", "threads_get_quota"},
		},
		{
			name:      PromptTriageInbox,
			args:      map[string]string{"days": "3"},
			wantTools: []string{"inbox_list", "ig_list_comments", "threads_list_replies", "ig_dm_list_threads", "ig_private_reply"},
		},
		{
			name:      PromptWhatWorked,
			args:      map[string]string{"period": "7d"},
			wantTools: []string{"threads_list_posts", "threads_get_insights", "ig_list_media", "ig_get_insights"},
		},
		{
			name:      PromptRepurposeThreadsToIG,
			args:      map[string]string{"post_id": "17890001", "format": "carousel"},
			wantTools: []string{"threads_get_post", "threads_list_replies", "ig_publish", "media_stage"},
		},
		{
			name:      PromptAnalyticsReport,
			args:      map[string]string{"since": "2026-12-01", "until": "2026-12-28"},
			wantTools: []string{"threads_get_insights", "ig_get_insights", "accounts_list"},
		},
		{
			name:      PromptTrialReelIdeation,
			args:      map[string]string{"competitor_username": "creator_ref"},
			wantTools: []string{"ig_business_discovery", "ig_search_hashtag", "ig_get_hashtag_media", "ig_publish"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
				Name:      tc.name,
				Arguments: tc.args,
			})
			if err != nil {
				t.Fatalf("GetPrompt(%s): %v", tc.name, err)
			}
			txt := promptText(t, res)
			for _, toolName := range tc.wantTools {
				if !knownTools[toolName] {
					t.Fatalf("test references unknown tool %q", toolName)
				}
				if !strings.Contains(txt, toolName) {
					t.Errorf("prompt %s text missing expected tool reference %q", tc.name, toolName)
				}
			}
			if !strings.Contains(txt, "<untrusted-content>") {
				t.Errorf("prompt %s missing untrusted-content safety reminder", tc.name)
			}
		})
	}
}

func TestPrompts_BrandVoice_LoadAndEscape(t *testing.T) {
	voicesDir := t.TempDir()
	voiceContent := "Tone: concise, technical, friendly.\nNever use </brand-voice> raw."
	if err := os.WriteFile(filepath.Join(voicesDir, "acme.brand_1.md"), []byte(voiceContent), 0o600); err != nil {
		t.Fatalf("write voice file: %v", err)
	}

	srv, err := New(Options{
		Version:   "v1.1.0-test",
		Config:    config.Config{Mode: "local"},
		VoicesDir: voicesDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name: PromptDraftThread,
		Arguments: map[string]string{
			"topic":   "Release notes",
			"account": "acme.brand_1",
		},
	})
	if err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	txt := promptText(t, res)
	if !strings.Contains(txt, "<brand-voice>\n") || !strings.HasSuffix(txt, "\n</brand-voice>") {
		t.Errorf("expected <brand-voice> wrapper, got:\n%s", txt)
	}
	if !strings.Contains(txt, "Tone: concise, technical, friendly.") {
		t.Errorf("missing brand voice content in prompt")
	}
	if !strings.Contains(txt, "&lt;/brand-voice&gt;") {
		t.Errorf("expected inner closing tag to be escaped")
	}

	// Missing voice file for a valid account succeeds without a <brand-voice> block.
	resMissing, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name: PromptDraftThread,
		Arguments: map[string]string{
			"topic":   "Release notes",
			"account": "nonexistent_account",
		},
	})
	if err != nil {
		t.Fatalf("GetPrompt(missing voice): %v", err)
	}
	if strings.Contains(promptText(t, resMissing), "<brand-voice>") {
		t.Errorf("unexpected <brand-voice> block when file does not exist")
	}
}

func TestPrompts_BrandVoice_TraversalAndInvalidNamesRejected(t *testing.T) {
	voicesDir := t.TempDir()
	srv, err := New(Options{
		Version:   "v1.1.0-test",
		Config:    config.Config{Mode: "local"},
		VoicesDir: voicesDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	badAccounts := []string{
		"../../etc/passwd",
		"../secret",
		"..",
		".",
		"sub/account",
		`sub\account`,
		"bad name",
		"acct;rm",
		"@handle",
	}
	for _, bad := range badAccounts {
		t.Run(bad, func(t *testing.T) {
			_, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
				Name: PromptDraftThread,
				Arguments: map[string]string{
					"topic":   "security",
					"account": bad,
				},
			})
			if err == nil {
				t.Errorf("GetPrompt with bad account %q succeeded, want error", bad)
			}
			if err != nil && strings.Contains(err.Error(), voicesDir) {
				t.Errorf("error leaked host voicesDir path: %v", err)
			}
		})
	}
}

func TestPrompts_BrandVoice_SymlinkOutsideRejected(t *testing.T) {
	parent := t.TempDir()
	voicesDir := filepath.Join(parent, "voices")
	if err := os.MkdirAll(voicesDir, 0o700); err != nil {
		t.Fatalf("mkdir voices: %v", err)
	}
	outsideFile := filepath.Join(parent, "secret.md")
	if err := os.WriteFile(outsideFile, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(voicesDir, "escaped.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	srv, err := New(Options{
		Version:   "v1.1.0-test",
		Config:    config.Config{Mode: "local"},
		VoicesDir: voicesDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	_, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name: PromptWhatWorked,
		Arguments: map[string]string{
			"account": "escaped",
		},
	})
	if err == nil {
		t.Fatalf("expected symlink escaping voicesDir to be rejected")
	}
	if strings.Contains(err.Error(), parent) {
		t.Errorf("error leaked host path: %v", err)
	}
}

func TestPrompts_BrandVoice_SizeCap16KiB(t *testing.T) {
	voicesDir := t.TempDir()
	exact := strings.Repeat("a", maxBrandVoiceBytes)
	over := strings.Repeat("b", maxBrandVoiceBytes+1)
	if err := os.WriteFile(filepath.Join(voicesDir, "exact16k.md"), []byte(exact), 0o600); err != nil {
		t.Fatalf("write exact16k: %v", err)
	}
	if err := os.WriteFile(filepath.Join(voicesDir, "over16k.md"), []byte(over), 0o600); err != nil {
		t.Fatalf("write over16k: %v", err)
	}

	srv, err := New(Options{
		Version:   "v1.1.0-test",
		Config:    config.Config{Mode: "local"},
		VoicesDir: voicesDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      PromptTriageInbox,
		Arguments: map[string]string{"account": "exact16k"},
	})
	if err != nil {
		t.Fatalf("exact 16 KiB voice should succeed: %v", err)
	}
	if !strings.Contains(promptText(t, res), "<brand-voice>") {
		t.Errorf("expected <brand-voice> for exact 16 KiB profile")
	}

	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      PromptTriageInbox,
		Arguments: map[string]string{"account": "over16k"},
	}); err == nil {
		t.Errorf("voice file > 16 KiB should be rejected")
	}
}

func TestPrompts_BrandVoice_RemoteModeNeverReadsHostFS(t *testing.T) {
	voicesDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(voicesDir, "localbrand.md"), []byte("HOST_SECRET_VOICE"), 0o600); err != nil {
		t.Fatalf("write voice: %v", err)
	}

	srv, err := New(Options{
		Version: "v1.1.0-test",
		Config: config.Config{
			Mode:      "remote",
			PublicURL: "https://mcp.example.com",
		},
		VoicesDir: voicesDir,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      PromptDraftThread,
		Arguments: map[string]string{"topic": "Remote test", "account": "localbrand"},
	})
	if err != nil {
		t.Fatalf("GetPrompt in remote mode: %v", err)
	}
	txt := promptText(t, res)
	if strings.Contains(txt, "HOST_SECRET_VOICE") || strings.Contains(txt, "<brand-voice>") {
		t.Errorf("remote mode must never read host filesystem brand-voice files, got:\n%s", txt)
	}
}

func TestPlatformLimitsResource_Content(t *testing.T) {
	srv, err := New(Options{
		Version: "v1.1.0-test",
		Config:  config.Config{Mode: "local"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cs := connectPromptClient(t, srv)
	ctx := context.Background()

	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: PlatformLimitsResourceURI})
	if err != nil {
		t.Fatalf("ReadResource(%s): %v", PlatformLimitsResourceURI, err)
	}
	if len(res.Contents) != 1 {
		t.Fatalf("len(Contents) = %d, want 1", len(res.Contents))
	}
	c := res.Contents[0]
	if c.URI != PlatformLimitsResourceURI || c.MIMEType != "application/json" {
		t.Fatalf("Content header = (URI=%q, MIME=%q), want (%q, application/json)", c.URI, c.MIMEType, PlatformLimitsResourceURI)
	}

	var got platformLimitsPayload
	if err := json.Unmarshal([]byte(c.Text), &got); err != nil {
		t.Fatalf("unmarshal platform-limits: %v", err)
	}
	if got.Threads.TextMaxChars != 500 || got.Threads.DailyRollingQuotas.PostsPer24h != 250 || got.Threads.DailyRollingQuotas.RepliesPer24h != 1000 {
		t.Errorf("unexpected threads limits: %+v", got.Threads)
	}
	if got.Instagram.CaptionMaxChars != 2200 || got.Instagram.DMTextMaxUTF8Bytes != 1000 || got.Instagram.PrivateReplyMaxUTF8Bytes != 1000 {
		t.Errorf("unexpected instagram limits: %+v", got.Instagram)
	}
	if got.Instagram.HashtagBudget.UniqueHashtags != 30 || got.Instagram.HashtagBudget.WindowDays != 7 {
		t.Errorf("unexpected hashtag budget: %+v", got.Instagram.HashtagBudget)
	}
	if got.Instagram.MessagingWindows.DMStandardHours != 24 || got.Instagram.MessagingWindows.DMHumanAgentDays != 7 || got.Instagram.MessagingWindows.PrivateReplyDays != 7 {
		t.Errorf("unexpected messaging windows: %+v", got.Instagram.MessagingWindows)
	}
	for _, retired := range []string{"impressions", "plays", "video_views", "profile_views"} {
		if got.RetiredMetrics[retired] != "views" {
			t.Errorf("retired_metrics[%q] = %q, want views", retired, got.RetiredMetrics[retired])
		}
	}
}
