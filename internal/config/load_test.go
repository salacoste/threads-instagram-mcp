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
