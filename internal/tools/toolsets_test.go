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
		"analytics_best_time", "analytics_growth_report", "analytics_media_kit", "analytics_snapshot", "threads_get_insights",
	}
	setDrafts = []string{"draft_delete", "draft_list", "draft_promote", "draft_save"}
	setAudit  = []string{"audit_query"}
	setIGRead   = []string{
		"ig_business_discovery", "ig_get_hashtag_media", "ig_get_media", "ig_get_quota",
		"ig_list_collab_invites", "ig_list_comments", "ig_list_media", "ig_list_mentions",
		"ig_me", "ig_search_hashtag",
	}
	setIGWrite      = []string{"ig_publish", "ig_reply_comment", "ig_respond_collab_invite"}
	setIGModeration = []string{"ig_hide_comment", "ig_toggle_comments"}
	setIGDelete     = []string{"ig_delete_comment", "ig_delete_media"}
	setIGInsights   = []string{"ig_get_insights"}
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
