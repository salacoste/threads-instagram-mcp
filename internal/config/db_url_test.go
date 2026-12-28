package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/config"
)

// T-18-02-4
// FR-120 AC1
func TestParseDBURL_Schemes(t *testing.T) {
	t.Run("default-sqlite", func(t *testing.T) {
		got, err := config.ParseDBURL("")
		if err != nil {
			t.Fatalf("ParseDBURL(\"\") = %v, want nil", err)
		}
		if got.Scheme != "sqlite" || got.Path != "" || got.Raw != "" {
			t.Fatalf("ParseDBURL(\"\") = %+v, want Scheme=sqlite Path=\"\" Raw=\"\"", got)
		}
	})

	t.Run("sqlite-path", func(t *testing.T) {
		for _, tc := range []struct {
			in       string
			wantPath string
		}{
			{in: "/var/lib/tim/data.db", wantPath: "/var/lib/tim/data.db"},
			{in: "sqlite:///var/lib/tim/data.db", wantPath: "/var/lib/tim/data.db"},
			{in: "sqlite:relative/data.db", wantPath: "relative/data.db"},
			{in: ":memory:", wantPath: ":memory:"},
			{in: "file:memdb1?mode=memory&cache=shared", wantPath: "file:memdb1?mode=memory&cache=shared"},
		} {
			got, err := config.ParseDBURL(tc.in)
			if err != nil {
				t.Fatalf("ParseDBURL(%q) = %v, want nil", tc.in, err)
			}
			if got.Scheme != "sqlite" || got.Path != tc.wantPath || got.Raw != tc.in {
				t.Errorf("ParseDBURL(%q) = %+v, want Scheme=sqlite Path=%q Raw=%q", tc.in, got, tc.wantPath, tc.in)
			}
		}
	})

	t.Run("postgres-url", func(t *testing.T) {
		for _, in := range []string{
			"postgres://user:pass@127.0.0.1:5432/tim?sslmode=disable",
			"postgresql://pg.internal/tim",
		} {
			got, err := config.ParseDBURL(in)
			if err != nil {
				t.Fatalf("ParseDBURL(%q) = %v, want nil", in, err)
			}
			if got.Scheme != "postgres" || got.Raw != in || got.Path != "/tim" {
				t.Errorf("ParseDBURL(%q) = %+v, want Scheme=postgres Path=/tim Raw=%q", in, got, in)
			}
		}
	})

	t.Run("mysql-rejected", func(t *testing.T) {
		_, err := config.ParseDBURL("mysql://user:pass@127.0.0.1:3306/tim")
		var ke *config.KeyError
		if !errors.As(err, &ke) {
			t.Fatalf("ParseDBURL(mysql) error = %v (%T), want *config.KeyError", err, err)
		}
		if ke.Key != "db" {
			t.Errorf("KeyError.Key = %q, want \"db\"", ke.Key)
		}
		if !strings.Contains(ke.Hint, "--db") {
			t.Errorf("KeyError.Hint = %q, want mention of --db", ke.Hint)
		}
	})

	t.Run("empty-host-rejected", func(t *testing.T) {
		for _, in := range []string{
			"postgres:///tim",
			"postgres://",
			"postgresql:///tim?sslmode=disable",
		} {
			_, err := config.ParseDBURL(in)
			var ke *config.KeyError
			if !errors.As(err, &ke) {
				t.Fatalf("ParseDBURL(%q) error = %v (%T), want *config.KeyError", in, err, err)
			}
			if ke.Key != "db" {
				t.Errorf("ParseDBURL(%q) KeyError.Key = %q, want \"db\"", in, ke.Key)
			}
			if !strings.Contains(ke.Hint, "--db") {
				t.Errorf("ParseDBURL(%q) KeyError.Hint = %q, want mention of --db", in, ke.Hint)
			}
		}
	})

	t.Run("load-db-flag-and-env", func(t *testing.T) {
		cfg, err := config.Load(config.Sources{
			Args: []string{"--db=postgres://db.example/app"},
			Env:  map[string]string{"THREADS_INSTAGRAM_MCP_DB": "sqlite:///ignored.db"},
		})
		if err != nil {
			t.Fatalf("Load(--db) = %v", err)
		}
		if cfg.DBPath != "postgres://db.example/app" {
			t.Errorf("DBPath = %q, want postgres://db.example/app", cfg.DBPath)
		}

		_, err = config.Load(config.Sources{
			Args: []string{"--db=mysql://x"},
		})
		var ke *config.KeyError
		if !errors.As(err, &ke) || ke.Key != "db" {
			t.Fatalf("Load(--db=mysql://x) = %v, want *config.KeyError(db)", err)
		}
	})
}
