package frozenanalyzer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/analyzer"
)

// T-01-13-1
// FR-006 AC6
func TestNew_DecodesSettings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		conf    any
		wantErr bool
	}{
		{
			name: "valid",
			conf: map[string]any{
				"frozen-globs": "internal/**/*_test.go,tools/freeze/**/*_test.go,spec/**/*_test.go",
				"allowlist":    "tools/freeze/analyzer/allowlist.txt",
			},
			wantErr: false,
		},
		{
			name:    "nil_settings",
			conf:    nil,
			wantErr: true,
		},
		{
			name:    "empty_map",
			conf:    map[string]any{},
			wantErr: true,
		},
		{
			name: "missing_frozen_globs",
			conf: map[string]any{
				"allowlist": "tools/freeze/analyzer/allowlist.txt",
			},
			wantErr: true,
		},
		{
			name: "empty_frozen_globs",
			conf: map[string]any{
				"frozen-globs": " , ",
				"allowlist":    "tools/freeze/analyzer/allowlist.txt",
			},
			wantErr: true,
		},
		{
			name: "missing_allowlist",
			conf: map[string]any{
				"frozen-globs": "internal/**/*_test.go",
			},
			wantErr: true,
		},
		{
			name: "empty_allowlist",
			conf: map[string]any{
				"frozen-globs": "internal/**/*_test.go",
				"allowlist":    "   ",
			},
			wantErr: true,
		},
		{
			name: "wrong_type_frozen_globs_int",
			conf: map[string]any{
				"frozen-globs": 123,
				"allowlist":    "tools/freeze/analyzer/allowlist.txt",
			},
			wantErr: true,
		},
		{
			name: "wrong_type_frozen_globs_slice",
			conf: map[string]any{
				"frozen-globs": []string{"internal/**/*_test.go"},
				"allowlist":    "tools/freeze/analyzer/allowlist.txt",
			},
			wantErr: true,
		},
		{
			name: "wrong_type_allowlist",
			conf: map[string]any{
				"frozen-globs": "internal/**/*_test.go",
				"allowlist":    42,
			},
			wantErr: true,
		},
		{
			name:    "wrong_type_root",
			conf:    "not-a-map",
			wantErr: true,
		},
		{
			name: "unknown_field",
			conf: map[string]any{
				"frozen-globs": "internal/**/*_test.go",
				"allowlist":    "tools/freeze/analyzer/allowlist.txt",
				"extra":        true,
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p, err := New(tc.conf)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("New(%v) returned nil error, want error", tc.conf)
				}
				if p != nil {
					t.Fatalf("New(%v) returned non-nil plugin on error", tc.conf)
				}
				return
			}
			if err != nil {
				t.Fatalf("New(%v) unexpected error: %v", tc.conf, err)
			}
			if p == nil {
				t.Fatal("New returned nil plugin without error")
			}
			if got := p.GetLoadMode(); got != register.LoadModeTypesInfo {
				t.Fatalf("GetLoadMode() = %q, want %q", got, register.LoadModeTypesInfo)
			}
		})
	}
}

// T-01-13-2
// FR-006 AC6
func TestNew_ReturnsFrozenAnalyzer(t *testing.T) {
	t.Parallel()

	regFn, err := register.GetPlugin("frozenanalyzer")
	if err != nil {
		t.Fatalf("register.GetPlugin(%q) error: %v", "frozenanalyzer", err)
	}

	tmpDir := t.TempDir()
	allowPath := filepath.Join(tmpDir, "allowlist.txt")
	if err := os.WriteFile(allowPath, []byte("# empty\n"), 0o600); err != nil {
		t.Fatalf("write allowlist: %v", err)
	}

	pkgDir := filepath.Join(tmpDir, "src", "internal", "frozenskip")
	if err := os.MkdirAll(pkgDir, 0o750); err != nil {
		t.Fatalf("mkdir test pkg: %v", err)
	}
	testSrc := `package frozenskip

import "testing"

func TestPlantedSkip(t *testing.T) {
	t.Skip("planted") // want "frozen-analyzer: skip in frozen test"
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "skip_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatalf("write test file: %v", err)
	}

	p, err := regFn(map[string]any{
		"frozen-globs": "internal/**/*_test.go",
		"allowlist":    allowPath,
	})
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if p == nil {
		t.Fatal("New returned nil plugin")
	}
	if got := p.GetLoadMode(); got != register.LoadModeTypesInfo {
		t.Fatalf("GetLoadMode() = %q, want %q", got, register.LoadModeTypesInfo)
	}

	analyzers, err := p.BuildAnalyzers()
	if err != nil {
		t.Fatalf("BuildAnalyzers() error: %v", err)
	}
	if len(analyzers) != 1 || analyzers[0] == nil {
		t.Fatalf("BuildAnalyzers() = %v, want 1 non-nil analyzer", analyzers)
	}
	if analyzers[0].Name != analyzer.Analyzer.Name {
		t.Errorf("analyzer.Name = %q, want %q", analyzers[0].Name, analyzer.Analyzer.Name)
	}
	if analyzers[0].Doc != analyzer.Analyzer.Doc {
		t.Errorf("analyzer.Doc = %q, want %q", analyzers[0].Doc, analyzer.Analyzer.Doc)
	}

	analysistest.Run(t, tmpDir, analyzers[0], "internal/frozenskip")
}
