package config_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
)

const (
	envToolsets = "THREADS_INSTAGRAM_MCP_TOOLSETS"
	envLogLevel = "THREADS_INSTAGRAM_MCP_LOG_LEVEL"
	envReadOnly = "THREADS_INSTAGRAM_MCP_READONLY"
)

// T-01-09-5
// NFR-PORT-3
func TestLoad_PrecedenceAndValidation(t *testing.T) {
	cases := []struct {
		name string
		src  config.Sources

		// success expectations (checked when wantKey == "")
		check func(t *testing.T, c config.Config)

		// failure expectations
		wantKey   string
		wantValue string
		wantHint  string
	}{
		{
			name: "flag-wins",
			src: config.Sources{
				Args: []string{"--toolsets=threads.read"},
				Env:  map[string]string{envToolsets: "insights"},
				File: []byte("toolsets: audit\n"),
			},
			check: func(t *testing.T, c config.Config) { wantToolsets(t, c, []string{"threads.read"}) },
		},
		{
			name: "env-wins",
			src: config.Sources{
				Env:  map[string]string{envToolsets: "insights"},
				File: []byte("toolsets: audit\n"),
			},
			check: func(t *testing.T, c config.Config) { wantToolsets(t, c, []string{"insights"}) },
		},
		{
			name: "file-only",
			src: config.Sources{
				File: []byte("toolsets: audit\nlog_level: debug\ndb_path: /tmp/x.db\nreadonly: true\n"),
			},
			check: func(t *testing.T, c config.Config) {
				wantToolsets(t, c, []string{"audit"})
				if c.LogLevel != "debug" {
					t.Errorf("LogLevel = %q, want debug", c.LogLevel)
				}
				if c.DBPath != "/tmp/x.db" {
					t.Errorf("DBPath = %q, want /tmp/x.db", c.DBPath)
				}
				if !c.ReadOnly {
					t.Error("ReadOnly = false, want true from the file")
				}
			},
		},
		{
			name: "env-comma-list-and-flag-level",
			src: config.Sources{
				Args: []string{"--log-level=warn"},
				Env:  map[string]string{envToolsets: "threads.read,insights", envLogLevel: "error"},
			},
			check: func(t *testing.T, c config.Config) {
				wantToolsets(t, c, []string{"threads.read", "insights"})
				if c.LogLevel != "warn" {
					t.Errorf("LogLevel = %q, want warn (flag beats env)", c.LogLevel)
				}
			},
		},
		{
			name: "readonly-env-1",
			src:  config.Sources{Env: map[string]string{envReadOnly: "1"}},
			check: func(t *testing.T, c config.Config) {
				if !c.ReadOnly {
					t.Error("ReadOnly = false, want true for THREADS_INSTAGRAM_MCP_READONLY=1")
				}
			},
		},
		{
			name: "readonly-env-true",
			src:  config.Sources{Env: map[string]string{envReadOnly: "true"}},
			check: func(t *testing.T, c config.Config) {
				if !c.ReadOnly {
					t.Error("ReadOnly = false, want true for THREADS_INSTAGRAM_MCP_READONLY=true")
				}
			},
		},
		{
			name: "readonly-bare-flag",
			src:  config.Sources{Args: []string{"--readonly"}},
			check: func(t *testing.T, c config.Config) {
				if !c.ReadOnly {
					t.Error("ReadOnly = false, want true for --readonly")
				}
			},
		},
		{
			name: "readonly-env-0-beats-file-true",
			src: config.Sources{
				Env:  map[string]string{envReadOnly: "0"},
				File: []byte("readonly: true\n"),
			},
			check: func(t *testing.T, c config.Config) {
				if c.ReadOnly {
					t.Error("ReadOnly = true, want false (env 0 beats the file)")
				}
			},
		},
		{
			name:      "bad-level-file",
			src:       config.Sources{File: []byte("log_level: loud\n")},
			wantKey:   "log_level",
			wantValue: "loud",
			wantHint:  "use one of: debug, info, warn, error",
		},
		{
			name:      "bad-level-env",
			src:       config.Sources{Env: map[string]string{envLogLevel: "loud"}},
			wantKey:   "log_level",
			wantValue: "loud",
			wantHint:  "use one of: debug, info, warn, error",
		},
		{
			name:    "unknown-file-key",
			src:     config.Sources{File: []byte("colour: red\n")},
			wantKey: "colour",
		},
		{
			name:    "remote-needs-public-url",
			src:     config.Sources{Args: []string{"--mode=remote"}},
			wantKey: "public_url",
		},
		{
			name: "remote-with-public-url",
			src:  config.Sources{Args: []string{"--mode=remote", "--public-url=https://mcp.example.com"}},
			check: func(t *testing.T, c config.Config) {
				if c.Mode != "remote" || c.PublicURL != "https://mcp.example.com" {
					t.Errorf("Mode=%q PublicURL=%q, want remote / https://mcp.example.com", c.Mode, c.PublicURL)
				}
			},
		},
		{
			name:      "bad-mode",
			src:       config.Sources{Args: []string{"--mode=bogus"}},
			wantKey:   "mode",
			wantValue: "bogus",
			wantHint:  "use one of: local, daemon, remote",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)

			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				tc.check(t, got)
				return
			}

			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if tc.wantValue != "" && ke.Value != tc.wantValue {
				t.Errorf("KeyError.Value = %q, want %q", ke.Value, tc.wantValue)
			}
			if tc.wantHint != "" && ke.Hint != tc.wantHint {
				t.Errorf("KeyError.Hint = %q, want %q", ke.Hint, tc.wantHint)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty; every key error must tell the user what to do")
			}
		})
	}
}

func wantToolsets(t *testing.T, c config.Config, want []string) {
	t.Helper()
	if !reflect.DeepEqual(c.Toolsets, want) {
		t.Errorf("Toolsets = %v, want %v", c.Toolsets, want)
	}
}

func TestLoad_SchedulerMissedGraceMinutes(t *testing.T) {
	const envMissedGrace = "THREADS_INSTAGRAM_MCP_MISSED_GRACE_MINUTES"

	cases := []struct {
		name      string
		src       config.Sources
		wantGrace int
		wantKey   string
	}{
		{
			name:      "default-60",
			src:       config.Sources{},
			wantGrace: 60,
		},
		{
			name:      "yaml-override",
			src:       config.Sources{File: []byte("scheduler:\n  missed_grace_minutes: 30\n")},
			wantGrace: 30,
		},
		{
			name: "env-beats-yaml",
			src: config.Sources{
				File: []byte("scheduler:\n  missed_grace_minutes: 30\n"),
				Env:  map[string]string{envMissedGrace: "45"},
			},
			wantGrace: 45,
		},
		{
			name: "flag-equals-beats-env",
			src: config.Sources{
				File: []byte("scheduler:\n  missed_grace_minutes: 30\n"),
				Env:  map[string]string{envMissedGrace: "45"},
				Args: []string{"--missed-grace-minutes=15"},
			},
			wantGrace: 15,
		},
		{
			name: "flag-space-value",
			src: config.Sources{
				Args: []string{"--missed-grace-minutes", "20"},
			},
			wantGrace: 20,
		},
		{
			name:      "min-boundary-1",
			src:       config.Sources{Args: []string{"--missed-grace-minutes=1"}},
			wantGrace: 1,
		},
		{
			name:      "max-boundary-1440",
			src:       config.Sources{Args: []string{"--missed-grace-minutes=1440"}},
			wantGrace: 1440,
		},
		{
			name:    "reject-zero-yaml",
			src:     config.Sources{File: []byte("scheduler:\n  missed_grace_minutes: 0\n")},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-negative-env",
			src:     config.Sources{Env: map[string]string{envMissedGrace: "-5"}},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-above-max-flag",
			src:     config.Sources{Args: []string{"--missed-grace-minutes=1441"}},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-non-int-yaml",
			src:     config.Sources{File: []byte("scheduler:\n  missed_grace_minutes: fast\n")},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-non-int-env",
			src:     config.Sources{Env: map[string]string{envMissedGrace: "abc"}},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-non-int-flag",
			src:     config.Sources{Args: []string{"--missed-grace-minutes=abc"}},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-missing-flag-value",
			src:     config.Sources{Args: []string{"--missed-grace-minutes"}},
			wantKey: "scheduler.missed_grace_minutes",
		},
		{
			name:    "reject-unknown-scheduler-subkey",
			src:     config.Sources{File: []byte("scheduler:\n  unknown_key: 1\n")},
			wantKey: "scheduler.unknown_key",
		},
		{
			name:    "reject-non-mapping-scheduler",
			src:     config.Sources{File: []byte("scheduler: 10\n")},
			wantKey: "scheduler",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)
			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.Scheduler.MissedGraceMinutes != tc.wantGrace {
					t.Errorf("Scheduler.MissedGraceMinutes = %d, want %d", got.Scheduler.MissedGraceMinutes, tc.wantGrace)
				}
				return
			}
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty")
			}
		})
	}
}

func TestLoad_AnalyticsSnapshotIntervalHours(t *testing.T) {
	const envInterval = "THREADS_INSTAGRAM_MCP_ANALYTICS_SNAPSHOT_INTERVAL_HOURS"

	cases := []struct {
		name         string
		src          config.Sources
		wantInterval int
		wantKey      string
	}{
		{
			name:         "default-0-manual-only",
			src:          config.Sources{},
			wantInterval: 0,
		},
		{
			name:         "yaml-override",
			src:          config.Sources{File: []byte("analytics:\n  snapshot_interval_hours: 24\n")},
			wantInterval: 24,
		},
		{
			name: "env-beats-yaml",
			src: config.Sources{
				File: []byte("analytics:\n  snapshot_interval_hours: 24\n"),
				Env:  map[string]string{envInterval: "12"},
			},
			wantInterval: 12,
		},
		{
			name: "flag-equals-beats-env",
			src: config.Sources{
				File: []byte("analytics:\n  snapshot_interval_hours: 24\n"),
				Env:  map[string]string{envInterval: "12"},
				Args: []string{"--analytics-snapshot-interval-hours=6"},
			},
			wantInterval: 6,
		},
		{
			name: "flag-space-value",
			src: config.Sources{
				Args: []string{"--analytics-snapshot-interval-hours", "48"},
			},
			wantInterval: 48,
		},
		{
			name:         "min-boundary-0",
			src:          config.Sources{Args: []string{"--analytics-snapshot-interval-hours=0"}},
			wantInterval: 0,
		},
		{
			name:         "min-active-boundary-1",
			src:          config.Sources{Args: []string{"--analytics-snapshot-interval-hours=1"}},
			wantInterval: 1,
		},
		{
			name:         "max-boundary-168",
			src:          config.Sources{Args: []string{"--analytics-snapshot-interval-hours=168"}},
			wantInterval: 168,
		},
		{
			name:    "reject-negative-yaml",
			src:     config.Sources{File: []byte("analytics:\n  snapshot_interval_hours: -1\n")},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-negative-env",
			src:     config.Sources{Env: map[string]string{envInterval: "-6"}},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-above-max-flag",
			src:     config.Sources{Args: []string{"--analytics-snapshot-interval-hours=169"}},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-non-int-yaml",
			src:     config.Sources{File: []byte("analytics:\n  snapshot_interval_hours: daily\n")},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-non-int-env",
			src:     config.Sources{Env: map[string]string{envInterval: "abc"}},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-non-int-flag",
			src:     config.Sources{Args: []string{"--analytics-snapshot-interval-hours=abc"}},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-missing-flag-value",
			src:     config.Sources{Args: []string{"--analytics-snapshot-interval-hours"}},
			wantKey: "analytics.snapshot_interval_hours",
		},
		{
			name:    "reject-unknown-analytics-subkey",
			src:     config.Sources{File: []byte("analytics:\n  unknown_key: 1\n")},
			wantKey: "analytics.unknown_key",
		},
		{
			name:    "reject-non-mapping-analytics",
			src:     config.Sources{File: []byte("analytics: 24\n")},
			wantKey: "analytics",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)
			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.Analytics.SnapshotIntervalHours != tc.wantInterval {
					t.Errorf("Analytics.SnapshotIntervalHours = %d, want %d", got.Analytics.SnapshotIntervalHours, tc.wantInterval)
				}
				return
			}
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty")
			}
		})
	}
}

func TestLoad_ToolsProfileAndConflict(t *testing.T) {
	const envTools = "THREADS_INSTAGRAM_MCP_TOOLS"

	cases := []struct {
		name         string
		src          config.Sources
		wantTools    string
		wantReadOnly bool
		wantKey      string
	}{
		{
			name:      "default-unset-no-conflict",
			src:       config.Sources{},
			wantTools: "",
		},
		{
			name:      "profile-threads-flag",
			src:       config.Sources{Args: []string{"--tools=threads"}},
			wantTools: "threads",
		},
		{
			name:      "profile-instagram-space-flag",
			src:       config.Sources{Args: []string{"--tools", "instagram"}},
			wantTools: "instagram",
		},
		{
			name:         "profile-read-forces-readonly",
			src:          config.Sources{Args: []string{"--tools=read"}},
			wantTools:    "read",
			wantReadOnly: true,
		},
		{
			name: "profile-read-overrides-explicit-readonly-false",
			src: config.Sources{
				File: []byte("tools: read\nreadonly: false\n"),
				Args: []string{"--readonly=false"},
			},
			wantTools:    "read",
			wantReadOnly: true,
		},
		{
			name:      "profile-creator-env",
			src:       config.Sources{Env: map[string]string{envTools: "creator"}},
			wantTools: "creator",
		},
		{
			name:      "profile-all-yaml",
			src:       config.Sources{File: []byte("tools: all\n")},
			wantTools: "all",
		},
		{
			name: "precedence-flag-over-env-over-yaml",
			src: config.Sources{
				File: []byte("tools: threads\n"),
				Env:  map[string]string{envTools: "instagram"},
				Args: []string{"--tools=creator"},
			},
			wantTools: "creator",
		},
		{
			name: "precedence-env-over-yaml",
			src: config.Sources{
				File: []byte("tools: threads\n"),
				Env:  map[string]string{envTools: "instagram"},
			},
			wantTools: "instagram",
		},
		{
			name:    "unknown-profile-flag",
			src:     config.Sources{Args: []string{"--tools=bogus"}},
			wantKey: "tools",
		},
		{
			name:    "unknown-profile-yaml",
			src:     config.Sources{File: []byte("tools: admin\n")},
			wantKey: "tools",
		},
		{
			name:    "conflict-flag-tools-and-flag-toolsets",
			src:     config.Sources{Args: []string{"--tools=creator", "--toolsets=threads.read"}},
			wantKey: "tools",
		},
		{
			name: "conflict-yaml-tools-and-flag-toolsets",
			src: config.Sources{
				File: []byte("tools: creator\n"),
				Args: []string{"--toolsets=audit"},
			},
			wantKey: "tools",
		},
		{
			name: "conflict-env-tools-and-yaml-toolsets",
			src: config.Sources{
				File: []byte("toolsets: [threads.read]\n"),
				Env:  map[string]string{envTools: "threads"},
			},
			wantKey: "tools",
		},
		{
			name: "conflict-env-tools-and-env-toolsets",
			src: config.Sources{
				Env: map[string]string{
					envTools:    "all",
					envToolsets: "threads.read",
				},
			},
			wantKey: "tools",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)
			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.Tools != tc.wantTools {
					t.Errorf("Tools = %q, want %q", got.Tools, tc.wantTools)
				}
				if got.ReadOnly != tc.wantReadOnly {
					t.Errorf("ReadOnly = %v, want %v", got.ReadOnly, tc.wantReadOnly)
				}
				return
			}
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty")
			}
		})
	}
}

func TestLoad_DryRunAndDisabledActions(t *testing.T) {
	const (
		envDryRun          = "THREADS_INSTAGRAM_MCP_DRY_RUN"
		envDisabledActions = "THREADS_INSTAGRAM_MCP_DISABLED_ACTIONS"
	)

	cases := []struct {
		name         string
		src          config.Sources
		wantDryRun   bool
		wantDisabled []string
		wantKey      string
	}{
		{
			name:       "defaults",
			src:        config.Sources{},
			wantDryRun: false,
		},
		{
			name:       "dry-run-bare-flag",
			src:        config.Sources{Args: []string{"--dry-run"}},
			wantDryRun: true,
		},
		{
			name: "dry-run-flag-false-beats-env-and-yaml",
			src: config.Sources{
				File: []byte("dry_run: true\n"),
				Env:  map[string]string{envDryRun: "1"},
				Args: []string{"--dry-run=false"},
			},
			wantDryRun: false,
		},
		{
			name:       "dry-run-env-true",
			src:        config.Sources{Env: map[string]string{envDryRun: "true"}},
			wantDryRun: true,
		},
		{
			name:       "dry-run-yaml-true",
			src:        config.Sources{File: []byte("dry_run: true\n")},
			wantDryRun: true,
		},
		{
			name:    "dry-run-invalid-env",
			src:     config.Sources{Env: map[string]string{envDryRun: "maybe"}},
			wantKey: "dry_run",
		},
		{
			name:    "dry-run-invalid-flag",
			src:     config.Sources{Args: []string{"--dry-run=yes"}},
			wantKey: "dry_run",
		},
		{
			name: "disabled-actions-yaml-sequence-normalized-deduped",
			src: config.Sources{
				File: []byte("policy:\n  disabled_actions:\n    - Threads_Delete_Post\n    - ig_delete_media\n    - \" threads_delete_post \"\n"),
			},
			wantDisabled: []string{"threads_delete_post", "ig_delete_media"},
		},
		{
			name: "disabled-actions-yaml-comma-string",
			src: config.Sources{
				File: []byte("policy:\n  disabled_actions: \"IG_DM_Send, threads_post\"\n"),
			},
			wantDisabled: []string{"ig_dm_send", "threads_post"},
		},
		{
			name: "disabled-actions-env-beats-yaml",
			src: config.Sources{
				File: []byte("policy:\n  disabled_actions:\n    - threads_post\n"),
				Env:  map[string]string{envDisabledActions: "ig_delete_media, IG_DELETE_COMMENT, ig_delete_media"},
			},
			wantDisabled: []string{"ig_delete_media", "ig_delete_comment"},
		},
		{
			name: "disabled-actions-flag-beats-env",
			src: config.Sources{
				Env:  map[string]string{envDisabledActions: "ig_delete_media"},
				Args: []string{"--disabled-actions=Threads_Post, ig_publish"},
			},
			wantDisabled: []string{"threads_post", "ig_publish"},
		},
		{
			name: "disabled-actions-flag-space-value",
			src: config.Sources{
				Args: []string{"--disabled-actions", "threads_delete_post"},
			},
			wantDisabled: []string{"threads_delete_post"},
		},
		{
			name:    "disabled-actions-malformed-empty-token-flag",
			src:     config.Sources{Args: []string{"--disabled-actions=threads_post,,ig_publish"}},
			wantKey: "policy.disabled_actions",
		},
		{
			name:    "disabled-actions-malformed-empty-element-yaml",
			src:     config.Sources{File: []byte("policy:\n  disabled_actions:\n    - threads_post\n    - \"   \"\n")},
			wantKey: "policy.disabled_actions",
		},
		{
			name:    "disabled-actions-missing-flag-value",
			src:     config.Sources{Args: []string{"--disabled-actions"}},
			wantKey: "policy.disabled_actions",
		},
		{
			name:    "policy-unknown-subkey",
			src:     config.Sources{File: []byte("policy:\n  unknown_key: true\n")},
			wantKey: "policy.unknown_key",
		},
		{
			name:    "policy-non-mapping",
			src:     config.Sources{File: []byte("policy: strict\n")},
			wantKey: "policy",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)
			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.DryRun != tc.wantDryRun {
					t.Errorf("DryRun = %v, want %v", got.DryRun, tc.wantDryRun)
				}
				if !reflect.DeepEqual(got.Policy.DisabledActions, tc.wantDisabled) {
					t.Errorf("Policy.DisabledActions = %v, want %v", got.Policy.DisabledActions, tc.wantDisabled)
				}
				return
			}
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty")
			}
		})
	}
}

func TestLoad_SchedulerPrecreateLeadMinutes(t *testing.T) {
	const envLead = "THREADS_INSTAGRAM_MCP_PRECREATE_LEAD_MINUTES"

	cases := []struct {
		name     string
		src      config.Sources
		wantLead int
		wantKey  string
	}{
		{
			name:     "default-10",
			src:      config.Sources{},
			wantLead: 10,
		},
		{
			name:     "yaml-override",
			src:      config.Sources{File: []byte("scheduler:\n  precreate_lead_minutes: 15\n")},
			wantLead: 15,
		},
		{
			name: "env-beats-yaml",
			src: config.Sources{
				File: []byte("scheduler:\n  precreate_lead_minutes: 15\n"),
				Env:  map[string]string{envLead: "20"},
			},
			wantLead: 20,
		},
		{
			name: "flag-equals-beats-env",
			src: config.Sources{
				File: []byte("scheduler:\n  precreate_lead_minutes: 15\n"),
				Env:  map[string]string{envLead: "20"},
				Args: []string{"--precreate-lead-minutes=5"},
			},
			wantLead: 5,
		},
		{
			name:     "flag-space-value",
			src:      config.Sources{Args: []string{"--precreate-lead-minutes", "30"}},
			wantLead: 30,
		},
		{
			name:     "min-boundary-1",
			src:      config.Sources{Args: []string{"--precreate-lead-minutes=1"}},
			wantLead: 1,
		},
		{
			name:     "max-boundary-60",
			src:      config.Sources{Args: []string{"--precreate-lead-minutes=60"}},
			wantLead: 60,
		},
		{
			name:    "reject-zero-yaml",
			src:     config.Sources{File: []byte("scheduler:\n  precreate_lead_minutes: 0\n")},
			wantKey: "scheduler.precreate_lead_minutes",
		},
		{
			name:    "reject-negative-env",
			src:     config.Sources{Env: map[string]string{envLead: "-1"}},
			wantKey: "scheduler.precreate_lead_minutes",
		},
		{
			name:    "reject-above-max-flag",
			src:     config.Sources{Args: []string{"--precreate-lead-minutes=61"}},
			wantKey: "scheduler.precreate_lead_minutes",
		},
		{
			name:    "reject-non-int-env",
			src:     config.Sources{Env: map[string]string{envLead: "ten"}},
			wantKey: "scheduler.precreate_lead_minutes",
		},
		{
			name:    "reject-missing-flag-value",
			src:     config.Sources{Args: []string{"--precreate-lead-minutes"}},
			wantKey: "scheduler.precreate_lead_minutes",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.Load(tc.src)
			if tc.wantKey == "" {
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.Scheduler.PrecreateLeadMinutes != tc.wantLead {
					t.Errorf("Scheduler.PrecreateLeadMinutes = %d, want %d", got.Scheduler.PrecreateLeadMinutes, tc.wantLead)
				}
				return
			}
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
			}
			if ke.Key != tc.wantKey {
				t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
			}
			if ke.Hint == "" {
				t.Error("KeyError.Hint is empty")
			}
		})
	}
}

func TestLoad_Wave9OptInFlags(t *testing.T) {
	const (
		envAutoDM       = "THREADS_INSTAGRAM_MCP_IG_AUTODM_ENABLED"
		envEnableIGDM   = "THREADS_INSTAGRAM_MCP_ENABLE_IG_DM"
		envStatelessDCR = "THREADS_INSTAGRAM_MCP_REMOTE_STATELESS_DCR"
		envEnableMCPUI  = "THREADS_INSTAGRAM_MCP_ENABLE_MCP_UI"
	)

	t.Run("defaults-all-false-no-warnings", func(t *testing.T) {
		got, err := config.Load(config.Sources{})
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if got.IGDM.AutoDMEnabled {
			t.Errorf("IGDM.AutoDMEnabled = true, want false")
		}
		if got.IGDM.AutoDMActive() {
			t.Errorf("IGDM.AutoDMActive() = true, want false")
		}
		if got.Remote.StatelessDCR {
			t.Errorf("Remote.StatelessDCR = true, want false")
		}
		if got.EnableMCPUI {
			t.Errorf("EnableMCPUI = true, want false")
		}
		if ws := got.Warnings(); len(ws) != 0 {
			t.Errorf("Warnings() = %v, want empty", ws)
		}
	})

	t.Run("yaml-enables-all-three", func(t *testing.T) {
		got, err := config.Load(config.Sources{
			File: []byte("ig_dm:\n  enabled: true\n  autodm_enabled: true\nremote:\n  stateless_dcr: true\nenable_mcp_ui: true\n"),
		})
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if !got.IGDM.Enabled || !got.IGDM.AutoDMEnabled || !got.IGDM.AutoDMActive() {
			t.Errorf("IGDM = %+v, want Enabled=true AutoDMEnabled=true AutoDMActive=true", got.IGDM)
		}
		if !got.Remote.StatelessDCR {
			t.Errorf("Remote.StatelessDCR = false, want true")
		}
		if !got.EnableMCPUI {
			t.Errorf("EnableMCPUI = false, want true")
		}
		if ws := got.Warnings(); len(ws) != 0 {
			t.Errorf("Warnings() = %v, want empty when ig_dm.enabled=true", ws)
		}
	})

	t.Run("precedence-flag-over-env-over-yaml", func(t *testing.T) {
		got, err := config.Load(config.Sources{
			File: []byte("ig_dm:\n  enabled: true\n  autodm_enabled: false\nremote:\n  stateless_dcr: true\nenable_mcp_ui: false\n"),
			Env: map[string]string{
				envAutoDM:       "1",
				envStatelessDCR: "0",
				envEnableMCPUI:  "true",
			},
			Args: []string{
				"--enable-ig-autodm=false",
				"--remote-stateless-dcr",
				"--enable-mcp-ui=false",
			},
		})
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if got.IGDM.AutoDMEnabled || got.IGDM.AutoDMActive() {
			t.Errorf("IGDM.AutoDMEnabled = true, want false (flag beats env)")
		}
		if !got.Remote.StatelessDCR {
			t.Errorf("Remote.StatelessDCR = false, want true (flag beats env)")
		}
		if got.EnableMCPUI {
			t.Errorf("EnableMCPUI = true, want false (flag beats env)")
		}
	})

	t.Run("precedence-env-over-yaml", func(t *testing.T) {
		got, err := config.Load(config.Sources{
			File: []byte("ig_dm:\n  enabled: false\n  autodm_enabled: false\nremote:\n  stateless_dcr: false\nenable_mcp_ui: false\n"),
			Env: map[string]string{
				envEnableIGDM:   "true",
				envAutoDM:       "1",
				envStatelessDCR: "true",
				envEnableMCPUI:  "1",
			},
		})
		if err != nil {
			t.Fatalf("Load() = %v, want nil", err)
		}
		if !got.IGDM.AutoDMActive() {
			t.Errorf("IGDM.AutoDMActive() = false, want true (env beats yaml)")
		}
		if !got.Remote.StatelessDCR {
			t.Errorf("Remote.StatelessDCR = false, want true (env beats yaml)")
		}
		if !got.EnableMCPUI {
			t.Errorf("EnableMCPUI = false, want true (env beats yaml)")
		}
	})

	t.Run("autodm-without-ig-dm-warns-and-stays-inactive", func(t *testing.T) {
		cases := []struct {
			name string
			src  config.Sources
		}{
			{
				name: "flag",
				src:  config.Sources{Args: []string{"--enable-ig-autodm"}},
			},
			{
				name: "env",
				src:  config.Sources{Env: map[string]string{envAutoDM: "true"}},
			},
			{
				name: "yaml",
				src:  config.Sources{File: []byte("ig_dm:\n  autodm_enabled: true\n")},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := config.Load(tc.src)
				if err != nil {
					t.Fatalf("Load() = %v, want nil", err)
				}
				if got.IGDM.Enabled {
					t.Errorf("IGDM.Enabled = true, want false")
				}
				if got.IGDM.AutoDMActive() {
					t.Errorf("IGDM.AutoDMActive() = true, want false when --enable-ig-dm is off (NFR-30-1)")
				}
				ws := got.Warnings()
				if len(ws) == 0 {
					t.Fatalf("Warnings() = empty, want warning when autodm enabled without --enable-ig-dm")
				}
			})
		}
	})

	t.Run("invalid-values-rejected-with-key-error", func(t *testing.T) {
		cases := []struct {
			name    string
			src     config.Sources
			wantKey string
		}{
			{
				name:    "bad-autodm-flag",
				src:     config.Sources{Args: []string{"--enable-ig-autodm=maybe"}},
				wantKey: "enable_ig_autodm",
			},
			{
				name:    "bad-autodm-env",
				src:     config.Sources{Env: map[string]string{envAutoDM: "yes"}},
				wantKey: "ig_dm.autodm_enabled",
			},
			{
				name:    "bad-autodm-yaml",
				src:     config.Sources{File: []byte("ig_dm:\n  autodm_enabled: maybe\n")},
				wantKey: "ig_dm.autodm_enabled",
			},
			{
				name:    "bad-stateless-dcr-flag",
				src:     config.Sources{Args: []string{"--remote-stateless-dcr=nope"}},
				wantKey: "remote_stateless_dcr",
			},
			{
				name:    "bad-stateless-dcr-env",
				src:     config.Sources{Env: map[string]string{envStatelessDCR: "invalid"}},
				wantKey: "remote.stateless_dcr",
			},
			{
				name:    "bad-stateless-dcr-yaml",
				src:     config.Sources{File: []byte("remote:\n  stateless_dcr: nope\n")},
				wantKey: "remote.stateless_dcr",
			},
			{
				name:    "unknown-remote-subkey",
				src:     config.Sources{File: []byte("remote:\n  unknown_key: true\n")},
				wantKey: "remote.unknown_key",
			},
			{
				name:    "non-mapping-remote",
				src:     config.Sources{File: []byte("remote: true\n")},
				wantKey: "remote",
			},
			{
				name:    "bad-enable-mcp-ui-flag",
				src:     config.Sources{Args: []string{"--enable-mcp-ui=yes"}},
				wantKey: "enable_mcp_ui",
			},
			{
				name:    "bad-enable-mcp-ui-env",
				src:     config.Sources{Env: map[string]string{envEnableMCPUI: "yep"}},
				wantKey: "enable_mcp_ui",
			},
			{
				name:    "bad-enable-mcp-ui-yaml",
				src:     config.Sources{File: []byte("enable_mcp_ui: maybe\n")},
				wantKey: "enable_mcp_ui",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := config.Load(tc.src)
				var ke *config.KeyError
				if !errors.As(err, &ke) {
					t.Fatalf("Load() error = %v (%T), want *config.KeyError", err, err)
				}
				if ke.Key != tc.wantKey {
					t.Errorf("KeyError.Key = %q, want %q", ke.Key, tc.wantKey)
				}
				if ke.Hint == "" {
					t.Error("KeyError.Hint is empty")
				}
			})
		}
	})
}

func TestLoad_Wave10MediaAndWebUI(t *testing.T) {
	const (
		envFFmpeg      = "THREADS_INSTAGRAM_MCP_FFMPEG_PATH"
		envFFprobe     = "THREADS_INSTAGRAM_MCP_FFPROBE_PATH"
		envMediaKitDir = "THREADS_INSTAGRAM_MCP_MEDIA_KIT_DIR"
		envWebUI       = "THREADS_INSTAGRAM_MCP_ENABLE_WEB_UI"
	)

	t.Run("yaml-env-flag-precedence", func(t *testing.T) {
		yamlBody := []byte(
			"mode: daemon\n" +
				"media:\n  ffmpeg_path: /yaml/ffmpeg\n  ffprobe_path: /yaml/ffprobe\n" +
				"analytics:\n  media_kit_dir: /yaml/exports\n" +
				"web_ui:\n  enabled: true\n",
		)
		cfg, err := config.Load(config.Sources{File: yamlBody})
		if err != nil {
			t.Fatalf("Load(yaml) = %v", err)
		}
		if cfg.Media.FFmpegPath != "/yaml/ffmpeg" || cfg.Media.FFprobePath != "/yaml/ffprobe" || cfg.Analytics.MediaKitDir != "/yaml/exports" || !cfg.WebUI.Enabled {
			t.Fatalf("yaml decoded unexpected config: %+v", cfg)
		}

		cfg, err = config.Load(config.Sources{
			File: yamlBody,
			Env: map[string]string{
				envFFmpeg:      "/env/ffmpeg",
				envFFprobe:     "/env/ffprobe",
				envMediaKitDir: "/env/exports",
				envWebUI:       "false",
			},
		})
		if err != nil {
			t.Fatalf("Load(env) = %v", err)
		}
		if cfg.Media.FFmpegPath != "/env/ffmpeg" || cfg.Media.FFprobePath != "/env/ffprobe" || cfg.Analytics.MediaKitDir != "/env/exports" || cfg.WebUI.Enabled {
			t.Fatalf("env override unexpected config: %+v", cfg)
		}

		cfg, err = config.Load(config.Sources{
			File: yamlBody,
			Env: map[string]string{
				envFFmpeg:      "/env/ffmpeg",
				envFFprobe:     "/env/ffprobe",
				envMediaKitDir: "/env/exports",
				envWebUI:       "false",
			},
			Args: []string{
				"--ffmpeg-path=/flag/ffmpeg",
				"--ffprobe-path=/flag/ffprobe",
				"--media-kit-dir=/flag/exports",
				"--enable-web-ui",
			},
		})
		if err != nil {
			t.Fatalf("Load(flags) = %v", err)
		}
		if cfg.Media.FFmpegPath != "/flag/ffmpeg" || cfg.Media.FFprobePath != "/flag/ffprobe" || cfg.Analytics.MediaKitDir != "/flag/exports" || !cfg.WebUI.Enabled {
			t.Fatalf("flag override unexpected config: %+v", cfg)
		}
	})

	t.Run("reject-web-ui-in-local-mode", func(t *testing.T) {
		for _, src := range []config.Sources{
			{Args: []string{"--enable-web-ui"}},
			{Args: []string{"--mode=local", "--enable-web-ui"}},
			{Env: map[string]string{envWebUI: "1"}},
			{File: []byte("web_ui:\n  enabled: true\n")},
		} {
			_, err := config.Load(src)
			var ke *config.KeyError
			if !errors.As(err, &ke) || ke.Key != "web_ui.enabled" {
				t.Errorf("Load(%+v) err = %v, want *config.KeyError(web_ui.enabled)", src, err)
			}
		}
	})

	t.Run("allow-web-ui-in-daemon-and-remote", func(t *testing.T) {
		if cfg, err := config.Load(config.Sources{Args: []string{"--mode=daemon", "--enable-web-ui"}}); err != nil || !cfg.WebUI.Enabled {
			t.Fatalf("daemon + enable-web-ui: cfg=%+v err=%v", cfg, err)
		}
		if cfg, err := config.Load(config.Sources{Args: []string{"--mode=remote", "--public-url=https://studio.example", "--enable-web-ui"}}); err != nil || !cfg.WebUI.Enabled {
			t.Fatalf("remote + enable-web-ui: cfg=%+v err=%v", cfg, err)
		}
	})
}

func TestLoad_Wave12FlagsAndValidation(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{})
		if err != nil {
			t.Fatalf("Load() = %v", err)
		}
		if cfg.IntelBYOK.Enabled || cfg.IntelBYOK.Ack || cfg.IntelBYOK.ProviderURL != "" || len(cfg.IntelBYOK.ProviderAllowHosts) != 0 || cfg.IntelBYOK.ProviderAllowLoopback {
			t.Fatalf("unexpected IntelBYOK defaults: %+v", cfg.IntelBYOK)
		}
		if cfg.IntelBYOK.Active() {
			t.Fatal("IntelBYOK.Active() = true by default, want false")
		}
		if cfg.Media.FFmpegHWAccel != "none" {
			t.Fatalf("FFmpegHWAccel = %q, want none", cfg.Media.FFmpegHWAccel)
		}
		if cfg.Analytics.PDFRenderer != "fpdf" || cfg.Analytics.TypstPath != "" {
			t.Fatalf("Analytics defaults = %+v, want pdf_renderer=fpdf typst_path=\"\"", cfg.Analytics)
		}
	})

	t.Run("yaml-env-flag-precedence", func(t *testing.T) {
		yamlData := []byte(`
intel_byok:
  enabled: true
  ack: true
  provider_url: https://yaml.example.com
  provider_allow_hosts:
    - yaml.example.com
  provider_allow_loopback: false
media:
  ffmpeg_hwaccel: auto
analytics:
  pdf_renderer: typst
  typst_path: /yaml/bin/typst
`)
		cfg, err := config.Load(config.Sources{File: yamlData})
		if err != nil {
			t.Fatalf("Load(yaml) = %v", err)
		}
		if !cfg.IntelBYOK.Active() || cfg.IntelBYOK.ProviderURL != "https://yaml.example.com" || !reflect.DeepEqual(cfg.IntelBYOK.ProviderAllowHosts, []string{"yaml.example.com"}) {
			t.Fatalf("yaml IntelBYOK = %+v", cfg.IntelBYOK)
		}
		if cfg.Media.FFmpegHWAccel != "auto" || cfg.Analytics.PDFRenderer != "typst" || cfg.Analytics.TypstPath != "/yaml/bin/typst" {
			t.Fatalf("yaml media/analytics = %+v / %+v", cfg.Media, cfg.Analytics)
		}

		cfgEnv, err := config.Load(config.Sources{
			File: yamlData,
			Env: map[string]string{
				"THREADS_INSTAGRAM_MCP_ENRICHMENT_PROVIDER_URL":            "https://env.example.com",
				"THREADS_INSTAGRAM_MCP_ENRICHMENT_PROVIDER_ALLOW_HOSTS":    "env.example.com,cdn.example.com",
				"THREADS_INSTAGRAM_MCP_ENRICHMENT_PROVIDER_ALLOW_LOOPBACK": "1",
				"THREADS_INSTAGRAM_MCP_FFMPEG_HWACCEL":                     "none",
				"THREADS_INSTAGRAM_MCP_PDF_RENDERER":                       "fpdf",
				"THREADS_INSTAGRAM_MCP_TYPST_PATH":                         "/env/bin/typst",
			},
		})
		if err != nil {
			t.Fatalf("Load(env) = %v", err)
		}
		if cfgEnv.IntelBYOK.ProviderURL != "https://env.example.com" || !cfgEnv.IntelBYOK.ProviderAllowLoopback || len(cfgEnv.IntelBYOK.ProviderAllowHosts) != 2 {
			t.Fatalf("env IntelBYOK = %+v", cfgEnv.IntelBYOK)
		}
		if cfgEnv.Media.FFmpegHWAccel != "none" || cfgEnv.Analytics.PDFRenderer != "fpdf" || cfgEnv.Analytics.TypstPath != "/env/bin/typst" {
			t.Fatalf("env media/analytics = %+v / %+v", cfgEnv.Media, cfgEnv.Analytics)
		}

		cfgFlag, err := config.Load(config.Sources{
			Args: []string{
				"--enable-intel-byok",
				"--intel-byok-ack",
				"--enrichment-provider-url=http://127.0.0.1:8787",
				"--enrichment-provider-allow-hosts=127.0.0.1,localhost",
				"--enrichment-provider-allow-loopback",
				"--ffmpeg-hwaccel=auto",
				"--pdf-renderer=typst",
				"--typst-path=/usr/local/bin/typst",
			},
		})
		if err != nil {
			t.Fatalf("Load(flags) = %v", err)
		}
		if !cfgFlag.IntelBYOK.Active() || !cfgFlag.IntelBYOK.ProviderAllowLoopback || cfgFlag.IntelBYOK.ProviderURL != "http://127.0.0.1:8787" {
			t.Fatalf("flag IntelBYOK = %+v", cfgFlag.IntelBYOK)
		}
		if cfgFlag.Media.FFmpegHWAccel != "auto" || cfgFlag.Analytics.PDFRenderer != "typst" || cfgFlag.Analytics.TypstPath != "/usr/local/bin/typst" {
			t.Fatalf("flag media/analytics = %+v / %+v", cfgFlag.Media, cfgFlag.Analytics)
		}
	})

	t.Run("reject-remote-loopback-and-typst", func(t *testing.T) {
		_, err := config.Load(config.Sources{
			Args: []string{
				"--mode=remote",
				"--public-url=https://mcp.example.com",
				"--enrichment-provider-allow-loopback",
			},
		})
		var ke *config.KeyError
		if !errors.As(err, &ke) || ke.Key != "intel_byok.provider_allow_loopback" {
			t.Fatalf("remote loopback err = %v, want *config.KeyError(intel_byok.provider_allow_loopback)", err)
		}

		_, err = config.Load(config.Sources{
			Args: []string{
				"--mode=remote",
				"--public-url=https://mcp.example.com",
				"--pdf-renderer=typst",
			},
		})
		ke = nil
		if !errors.As(err, &ke) || ke.Key != "analytics.pdf_renderer" {
			t.Fatalf("remote typst err = %v, want *config.KeyError(analytics.pdf_renderer)", err)
		}
	})

	t.Run("reject-invalid-enums", func(t *testing.T) {
		_, err := config.Load(config.Sources{Args: []string{"--ffmpeg-hwaccel=cuda"}})
		var ke *config.KeyError
		if !errors.As(err, &ke) || ke.Key != "media.ffmpeg_hwaccel" {
			t.Fatalf("invalid hwaccel err = %v, want *config.KeyError(media.ffmpeg_hwaccel)", err)
		}

		_, err = config.Load(config.Sources{Args: []string{"--pdf-renderer=wkhtmltopdf"}})
		ke = nil
		if !errors.As(err, &ke) || ke.Key != "analytics.pdf_renderer" {
			t.Fatalf("invalid pdf_renderer err = %v, want *config.KeyError(analytics.pdf_renderer)", err)
		}
	})
}

func TestLoad_Wave13DemoFlagAndValidation(t *testing.T) {
	t.Run("default-false", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{})
		if err != nil {
			t.Fatalf("Load() = %v", err)
		}
		if cfg.Demo {
			t.Fatalf("Demo = true by default, want false")
		}
	})

	t.Run("yaml-env-flag-precedence", func(t *testing.T) {
		cfgYAML, err := config.Load(config.Sources{
			File: []byte("mode: daemon\nweb_ui:\n  enabled: true\ndemo: true\n"),
		})
		if err != nil {
			t.Fatalf("Load(yaml) = %v", err)
		}
		if !cfgYAML.Demo || cfgYAML.Mode != "daemon" || !cfgYAML.WebUI.Enabled {
			t.Fatalf("yaml cfg = %+v, want daemon + web_ui + demo", cfgYAML)
		}

		cfgEnv, err := config.Load(config.Sources{
			Env: map[string]string{
				"THREADS_INSTAGRAM_MCP_MODE":          "daemon",
				"THREADS_INSTAGRAM_MCP_ENABLE_WEB_UI": "1",
				"THREADS_INSTAGRAM_MCP_DEMO":          "1",
			},
		})
		if err != nil {
			t.Fatalf("Load(env) = %v", err)
		}
		if !cfgEnv.Demo {
			t.Fatalf("env Demo = false, want true")
		}

		cfgFlag, err := config.Load(config.Sources{
			Args: []string{"--mode=daemon", "--enable-web-ui", "--demo"},
		})
		if err != nil {
			t.Fatalf("Load(flag) = %v", err)
		}
		if !cfgFlag.Demo {
			t.Fatalf("flag Demo = false, want true")
		}

		cfgOverride, err := config.Load(config.Sources{
			File: []byte("demo: true\n"),
			Env:  map[string]string{"THREADS_INSTAGRAM_MCP_DEMO": "1"},
			Args: []string{"--demo=false"},
		})
		if err != nil {
			t.Fatalf("Load(override) = %v", err)
		}
		if cfgOverride.Demo {
			t.Fatalf("override Demo = true, want false")
		}
	})

	t.Run("reject-remote-demo", func(t *testing.T) {
		_, err := config.Load(config.Sources{
			Args: []string{
				"--mode=remote",
				"--public-url=https://mcp.example.com",
				"--enable-web-ui",
				"--demo",
			},
		})
		var ke *config.KeyError
		if !errors.As(err, &ke) || ke.Key != "demo" {
			t.Fatalf("remote demo err = %v, want *config.KeyError(demo)", err)
		}
	})
}
