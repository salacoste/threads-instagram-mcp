package tools_test

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// Hand-written expectations, one list per toolset (architecture section 7.2). They are
// deliberately not derived from tools.Registry().
var (
	setThreadsRead = []string{
		"inbox_list", "threads_get_post", "threads_get_quota", "threads_list_mentions", "threads_list_posts",
		"threads_list_replies", "threads_lookup_profile", "threads_me", "threads_search", "threads_search_locations",
	}
	setThreadsWrite = []string{"threads_post", "threads_post_chain", "threads_reply", "threads_repost"}
	setMedia        = []string{"media_list", "media_release", "media_stage"}
	setAccounts     = []string{"accounts_connect", "accounts_disconnect", "accounts_list", "accounts_set_default"}
	setOps = []string{
		"inbox_mark_handled", "operation_cancel", "operation_confirm", "operation_get", "operations_list", "server_diagnostics",
	}
	setInsights = []string{
		"analytics_best_time", "analytics_growth_report", "analytics_media_kit", "analytics_snapshot", "ig_get_story_insights", "threads_get_insights",
	}
	setDrafts = []string{"draft_delete", "draft_list", "draft_promote", "draft_save"}
	setAudit  = []string{"audit_query"}
	setIGRead = []string{
		"ig_business_discovery", "ig_get_hashtag_media", "ig_get_media", "ig_get_quota",
		"ig_list_collab_invites", "ig_list_comments", "ig_list_media", "ig_list_mentions",
		"ig_list_stories", "ig_me", "ig_search_audio", "ig_search_hashtag",
	}
	setIGWrite      = []string{"ig_publish", "ig_reply_comment", "ig_respond_collab_invite"}
	setIGModeration = []string{"ig_batch_comment_actions", "ig_hide_comment", "ig_toggle_comments"}
	setIGDelete     = []string{"ig_delete_comment", "ig_delete_media"}
	setIGInsights   = []string{"ig_get_insights"}
	setMediaPrep    = []string{"media_extract_cover", "media_prepare_video"}
	setIntel        = []string{
		"intel_inspiration_list", "intel_inspiration_manage", "intel_oembed_lookup",
		"intel_quota_status", "intel_trend_radar", "intel_trend_radar_manage",
		"intel_watchlist_benchmark", "intel_watchlist_manage", "intel_watchlist_sync",
		"meta_ad_library_search",
	}
)

func union(sets ...[]string) []string {
	var out []string
	for _, s := range sets {
		out = append(out, s...)
	}
	sort.Strings(out)
	return out
}

func names(es []tools.Entry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.Name)
	}
	sort.Strings(out)
	return out
}

const (
	envToolsets = "THREADS_INSTAGRAM_MCP_TOOLSETS"
	envReadonly = "THREADS_INSTAGRAM_MCP_READONLY"
)

// T-01-10-5
// FR-004 AC3
func TestToolsets_DefaultsAndOverrides(t *testing.T) {
	cases := []struct {
		name string
		src  config.Sources
		want []string // sorted tool names; ignored when wantKey is set
		// wantKey is the config key of the expected *config.KeyError ("" for success).
		wantKey string
	}{
		{
			name: "default",
			src:  config.Sources{},
			want: union(setThreadsRead, setThreadsWrite, setMedia, setAccounts, setOps),
		},
		{
			name: "flag",
			src:  config.Sources{Args: []string{"--toolsets=threads.read,audit"}},
			want: union(setThreadsRead, setAudit),
		},
		{
			name: "env",
			src:  config.Sources{Env: map[string]string{envToolsets: "insights"}},
			want: union(setInsights),
		},
		{
			name: "flag-over-env",
			src: config.Sources{
				Args: []string{"--toolsets=audit"},
				Env:  map[string]string{envToolsets: "insights"},
			},
			want: union(setAudit),
		},
		{
			// Wave 4 + Wave 5 (EPIC-16/17): ig.* expands to ig.read, ig.write, ig.moderation, ig.delete, and ig.insights.
			name: "ig-glob",
			src:  config.Sources{Args: []string{"--toolsets=threads.read,ig.*"}},
			want: union(setThreadsRead, setIGRead, setIGWrite, setIGModeration, setIGDelete, setIGInsights),
		},
		{
			name: "drafts-opt-in",
			src:  config.Sources{Args: []string{"--toolsets=drafts"}},
			want: union(setDrafts),
		},
		{
			name: "media-prep-opt-in",
			src:  config.Sources{Args: []string{"--toolsets=media.prep"}},
			want: union(setMediaPrep),
		},
		{
			name: "intel-opt-in",
			src:  config.Sources{Args: []string{"--toolsets=intel"}},
			want: union(setIntel),
		},
		{
			name:    "unknown",
			src:     config.Sources{Args: []string{"--toolsets=nope"}},
			wantKey: "toolsets",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(tc.src)
			if err != nil {
				// Load may itself reject an unknown toolset; that is still a KeyError on toolsets.
				var ke *config.KeyError
				if tc.wantKey != "" && errors.As(err, &ke) && ke.Key == tc.wantKey {
					return
				}
				t.Fatalf("config.Load: %v", err)
			}

			got, err := tools.Enabled(tools.Registry(), cfg)
			if tc.wantKey != "" {
				var ke *config.KeyError
				if !errors.As(err, &ke) {
					t.Fatalf("Enabled error = %v (%T), want *config.KeyError", err, err)
				}
				if ke.Key != tc.wantKey {
					t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
				}
				return
			}
			if err != nil {
				t.Fatalf("Enabled: %v", err)
			}
			if gn := names(got); !reflect.DeepEqual(gn, tc.want) {
				t.Errorf("enabled tools differ\n got: %v\nwant: %v", gn, tc.want)
			}
		})
	}
}

// T-01-10-6
// FR-004 AC4
func TestToolsets_ReadOnlyHidesWriteAndDestructive(t *testing.T) {
	cases := []struct {
		name string
		src  config.Sources
		want []string
	}{
		{
			// Default toolsets minus every class write and destructive tool
			// (threads.write, accounts_disconnect, operation_confirm). Read and local stay.
			name: "readonly-default-sets",
			src:  config.Sources{Args: []string{"--readonly"}},
			want: union(
				setThreadsRead,
				setMedia,
				[]string{"accounts_connect", "accounts_list", "accounts_set_default"},
				[]string{"inbox_mark_handled", "operation_cancel", "operation_get", "operations_list", "server_diagnostics"},
			),
		},
		{
			// drafts holds draft_promote (ClassWrite); readonly hides draft_promote and keeps save/list/delete.
			name: "readonly-with-drafts-enabled",
			src: config.Sources{
				Args: []string{"--toolsets=drafts", "--readonly"},
			},
			want: []string{"draft_delete", "draft_list", "draft_save"},
		},
		{
			// insights holds only ClassRead and ClassLocal tools; all remain enabled under --readonly.
			name: "readonly-with-insights-enabled",
			src: config.Sources{
				Args: []string{"--toolsets=insights", "--readonly"},
			},
			want: union(setInsights),
		},
		{
			// intel holds only ClassRead and ClassLocal tools; all 6 remain enabled under --readonly.
			name: "readonly-with-intel-enabled",
			src: config.Sources{
				Args: []string{"--toolsets=intel", "--readonly"},
			},
			want: union(setIntel),
		},
		{
			// media.prep holds only ClassLocal tools; both remain enabled under --readonly.
			name: "readonly-with-media-prep-enabled",
			src: config.Sources{
				Args: []string{"--toolsets=media.prep", "--readonly"},
			},
			want: union(setMediaPrep),
		},
		{
			// threads.delete holds one destructive tool; readonly removes it even though enabled.
			name: "readonly-with-delete-enabled",
			src: config.Sources{
				Args: []string{"--toolsets=threads.read,threads.delete"},
				Env:  map[string]string{envReadonly: "1"},
			},
			want: union(setThreadsRead),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(tc.src)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if !cfg.ReadOnly {
				t.Fatal("config.Load did not set ReadOnly")
			}
			got, err := tools.Enabled(tools.Registry(), cfg)
			if err != nil {
				t.Fatalf("Enabled: %v", err)
			}
			if gn := names(got); !reflect.DeepEqual(gn, tc.want) {
				t.Errorf("enabled tools differ\n got: %v\nwant: %v", gn, tc.want)
			}
			for _, e := range got {
				if e.Class == tools.ClassWrite || e.Class == tools.ClassDestructive {
					t.Errorf("%s (class %s) is enabled in read-only mode", e.Name, e.Class)
				}
			}
		})
	}
}

func TestResolveToolsProfile(t *testing.T) {
	cases := []struct {
		name        string
		profile     string
		igDMEnabled bool
		want        []string
		wantErr     bool
	}{
		{
			name:        "threads-dm-off",
			profile:     "threads",
			igDMEnabled: false,
			want:        []string{"threads.read", "threads.write", "threads.moderation", "threads.delete", "media", "accounts", "ops"},
		},
		{
			name:        "threads-dm-on-still-no-ig-dm",
			profile:     "threads",
			igDMEnabled: true,
			want:        []string{"threads.read", "threads.write", "threads.moderation", "threads.delete", "media", "accounts", "ops"},
		},
		{
			name:        "instagram-dm-off",
			profile:     "instagram",
			igDMEnabled: false,
			want:        []string{"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights", "media", "accounts", "ops"},
		},
		{
			name:        "instagram-dm-on",
			profile:     "instagram",
			igDMEnabled: true,
			want:        []string{"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights", "media", "accounts", "ops", "ig.dm"},
		},
		{
			name:        "read-dm-on-still-no-ig-dm",
			profile:     "read",
			igDMEnabled: true,
			want:        []string{"threads.read", "ig.read", "insights", "ig.insights", "drafts", "intel", "media", "accounts", "ops", "audit"},
		},
		{
			name:        "creator-dm-on-still-no-ig-dm",
			profile:     "creator",
			igDMEnabled: true,
			want:        []string{"threads.read", "threads.write", "ig.read", "ig.write", "drafts", "insights", "ig.insights", "media", "media.prep", "intel", "accounts", "ops"},
		},
		{
			name:        "all-dm-off",
			profile:     "all",
			igDMEnabled: false,
			want: []string{
				"threads.read", "threads.write", "threads.moderation", "threads.delete",
				"insights",
				"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights",
				"drafts", "media", "media.prep", "intel", "accounts", "ops", "audit",
			},
		},
		{
			name:        "all-dm-on",
			profile:     "all",
			igDMEnabled: true,
			want: []string{
				"threads.read", "threads.write", "threads.moderation", "threads.delete",
				"insights",
				"ig.read", "ig.write", "ig.moderation", "ig.delete", "ig.insights",
				"drafts", "media", "media.prep", "intel", "accounts", "ops", "audit", "ig.dm",
			},
		},
		{
			name:    "unknown-profile",
			profile: "unknown",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.ResolveToolsProfile(tc.profile, tc.igDMEnabled)
			if tc.wantErr {
				var ke *config.KeyError
				if !errors.As(err, &ke) || ke.Key != "tools" {
					t.Fatalf("ResolveToolsProfile(%q) err = %v, want *config.KeyError(tools)", tc.profile, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveToolsProfile(%q, %v) = %v, want nil", tc.profile, tc.igDMEnabled, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ResolveToolsProfile(%q, %v)\n got: %v\nwant: %v", tc.profile, tc.igDMEnabled, got, tc.want)
			}
		})
	}
}

func TestToolsets_ProfilesEndToEnd(t *testing.T) {
	fullReg := append(tools.Registry(), tools.IGDMCatalog()...)

	// --tools=read forces ReadOnly=true and strips every write & destructive tool.
	cfgRead, err := config.Load(config.Sources{Args: []string{"--tools=read"}})
	if err != nil {
		t.Fatalf("config.Load(--tools=read): %v", err)
	}
	readEntries, err := tools.Enabled(fullReg, cfgRead)
	if err != nil {
		t.Fatalf("tools.Enabled(read): %v", err)
	}
	if len(readEntries) == 0 {
		t.Fatal("read profile returned 0 tools")
	}
	for _, e := range readEntries {
		if e.Class == tools.ClassWrite || e.Class == tools.ClassDestructive {
			t.Errorf("read profile leaked %s (class=%s)", e.Name, e.Class)
		}
		if e.Toolset == "ig.dm" {
			t.Errorf("read profile leaked ig.dm tool %s", e.Name)
		}
	}

	// --tools=instagram without --enable-ig-dm excludes ig.dm; with --enable-ig-dm includes ig.dm.
	cfgIGNoDM, err := config.Load(config.Sources{Args: []string{"--tools=instagram"}})
	if err != nil {
		t.Fatalf("config.Load(--tools=instagram): %v", err)
	}
	igNoDM, err := tools.Enabled(fullReg, cfgIGNoDM)
	if err != nil {
		t.Fatalf("tools.Enabled(instagram): %v", err)
	}
	for _, e := range igNoDM {
		if e.Toolset == "ig.dm" {
			t.Errorf("instagram profile without --enable-ig-dm leaked ig.dm tool %s", e.Name)
		}
		if e.Toolset == "threads.read" || e.Toolset == "threads.write" {
			t.Errorf("instagram profile leaked threads tool %s", e.Name)
		}
	}

	cfgIGWithDM, err := config.Load(config.Sources{Args: []string{"--tools=instagram", "--enable-ig-dm"}})
	if err != nil {
		t.Fatalf("config.Load(--tools=instagram --enable-ig-dm): %v", err)
	}
	igWithDM, err := tools.Enabled(fullReg, cfgIGWithDM)
	if err != nil {
		t.Fatalf("tools.Enabled(instagram+dm): %v", err)
	}
	foundDM := false
	for _, e := range igWithDM {
		if e.Toolset == "ig.dm" {
			foundDM = true
			break
		}
	}
	if !foundDM {
		t.Error("instagram profile with --enable-ig-dm did not include any ig.dm tools")
	}

	// --tools=threads with --enable-ig-dm MUST NOT include ig.dm tools.
	cfgThreadsDM, err := config.Load(config.Sources{Args: []string{"--tools=threads", "--enable-ig-dm"}})
	if err != nil {
		t.Fatalf("config.Load(--tools=threads --enable-ig-dm): %v", err)
	}
	threadsEntries, err := tools.Enabled(fullReg, cfgThreadsDM)
	if err != nil {
		t.Fatalf("tools.Enabled(threads+dm): %v", err)
	}
	for _, e := range threadsEntries {
		if e.Toolset == "ig.dm" {
			t.Errorf("threads profile leaked ig.dm tool %s", e.Name)
		}
	}
}

func TestFilterDisabled(t *testing.T) {
	reg := tools.Registry()

	// Empty disabled list returns all entries and empty non-nil map.
	all, blocked := tools.FilterDisabled(reg, nil)
	if len(all) != len(reg) {
		t.Fatalf("FilterDisabled(nil) len = %d, want %d", len(all), len(reg))
	}
	if blocked == nil || len(blocked) != 0 {
		t.Fatalf("FilterDisabled(nil) blocked = %v, want empty non-nil map", blocked)
	}

	// Case-insensitive + whitespace trimming.
	filtered, blocked := tools.FilterDisabled(reg, []string{" Threads_Post ", "IG_DELETE_MEDIA", ""})
	if !blocked["threads_post"] || !blocked["ig_delete_media"] {
		t.Fatalf("blocked map missing expected entries: %v", blocked)
	}
	if len(blocked) != 2 {
		t.Fatalf("blocked map len = %d, want 2", len(blocked))
	}
	for _, e := range filtered {
		if e.Name == "threads_post" || e.Name == "ig_delete_media" {
			t.Errorf("FilterDisabled failed to remove %s", e.Name)
		}
	}
	if len(filtered) != len(reg)-2 {
		t.Errorf("FilterDisabled len = %d, want %d", len(filtered), len(reg)-2)
	}

	// tools.Enabled also honors cfg.Policy.DisabledActions.
	cfg, err := config.Load(config.Sources{
		Args: []string{"--disabled-actions=threads_post,accounts_disconnect"},
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	enabled, err := tools.Enabled(reg, cfg)
	if err != nil {
		t.Fatalf("tools.Enabled: %v", err)
	}
	for _, e := range enabled {
		if e.Name == "threads_post" || e.Name == "accounts_disconnect" {
			t.Errorf("tools.Enabled leaked disabled action %s", e.Name)
		}
	}
}

func TestToolsets_DefaultCountAndTotals(t *testing.T) {
	cfg, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	def, err := tools.Enabled(tools.Registry(), cfg)
	if err != nil {
		t.Fatalf("tools.Enabled(default): %v", err)
	}
	if len(def) != 27 {
		t.Fatalf("default startup tool count = %d, want 27 (%v)", len(def), names(def))
	}
	if got := len(tools.Catalog()); got != 77 {
		t.Fatalf("Catalog() len = %d, want 77", got)
	}
	if got := len(tools.Registry()); got != 77 {
		t.Fatalf("Registry() len = %d, want 77", got)
	}
	total := len(tools.Catalog()) + len(tools.IGDMCatalog()) + len(tools.IGAutoDMCatalog()) + len(tools.CRMCatalog()) + len(tools.IntelBYOKTools())
	if total != 91 {
		t.Fatalf("total tool surface = %d, want 91", total)
	}
}

func TestToolsets_IntelBYOKDoubleOptIn(t *testing.T) {
	allWithBYOK := append(tools.Registry(), tools.IntelBYOKTools()...)

	// Default startup, --tools=all, explicit --toolsets=intel.byok, and partial BYOK flags must ALL exclude intel_byok_enrich.
	blockedCases := []config.Config{
		{},
		{Tools: "all"},
		{Toolsets: []string{tools.ToolsetIntelBYOK}},
		{IntelBYOK: config.IntelBYOKConfig{Enabled: true}},
		{IntelBYOK: config.IntelBYOKConfig{Enabled: true, Ack: true}},
		{IntelBYOK: config.IntelBYOKConfig{Enabled: true, Ack: true, ProviderURL: "https://enrich.example.com"}},
		{IntelBYOK: config.IntelBYOKConfig{Enabled: true, Ack: true, ProviderAllowHosts: []string{"enrich.example.com"}}},
		{Tools: "all", IntelBYOK: config.IntelBYOKConfig{Enabled: true, Ack: true, ProviderURL: "https://enrich.example.com"}},
	}
	for i, cfg := range blockedCases {
		got, err := tools.Enabled(allWithBYOK, cfg)
		if err != nil {
			t.Fatalf("case %d Enabled: %v", i, err)
		}
		for _, e := range got {
			if e.Toolset == tools.ToolsetIntelBYOK {
				t.Errorf("case %d leaked BYOK tool %q", i, e.Name)
			}
		}
	}

	activeBYOK := config.IntelBYOKConfig{
		Enabled:            true,
		Ack:                true,
		ProviderURL:        "https://enrich.example.com",
		ProviderAllowHosts: []string{"enrich.example.com"},
	}

	// Active BYOK with --tools=all or --toolsets=intel.byok includes intel_byok_enrich.
	for _, cfg := range []config.Config{
		{Tools: "all", IntelBYOK: activeBYOK},
		{Toolsets: []string{tools.ToolsetIntelBYOK}, IntelBYOK: activeBYOK},
	} {
		got, err := tools.Enabled(allWithBYOK, cfg)
		if err != nil {
			t.Fatalf("Enabled(active): %v", err)
		}
		found := false
		for _, e := range got {
			if e.Name == "intel_byok_enrich" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Enabled(%+v) missing intel_byok_enrich", cfg)
		}
	}

	// Active BYOK with --tools=threads must NOT leak intel_byok_enrich.
	gotThreads, err := tools.Enabled(allWithBYOK, config.Config{Tools: "threads", IntelBYOK: activeBYOK})
	if err != nil {
		t.Fatalf("Enabled(threads+byok): %v", err)
	}
	for _, e := range gotThreads {
		if e.Toolset == tools.ToolsetIntelBYOK {
			t.Errorf("threads profile leaked BYOK tool %q", e.Name)
		}
	}
}
