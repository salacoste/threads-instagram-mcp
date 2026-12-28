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
