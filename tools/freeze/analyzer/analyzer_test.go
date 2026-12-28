package analyzer_test

import (
	"path/filepath"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/analyzer"
)

// configure sets the analyzer flags for one test. Frozen test files are the _test.go files under
// internal/; nonfrozen/... is deliberately outside. The allowlist names internal/tunnelok/*.go for tag
// "tunnel".
func configure(t *testing.T) string {
	t.Helper()
	allow, err := filepath.Abs(filepath.Join("testdata", "allowlist.txt"))
	if err != nil {
		t.Fatal(err)
	}
	set := func(name, val string) {
		f := analyzer.Analyzer.Flags.Lookup(name)
		if f == nil {
			t.Fatalf("analyzer has no -%s flag", name)
		}
		old := f.Value.String()
		if err := analyzer.Analyzer.Flags.Set(name, val); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = analyzer.Analyzer.Flags.Set(name, old) })
	}
	set("frozen-globs", "internal/**/*_test.go")
	set("allowlist", allow)
	return analysistest.TestData()
}

// T-01-04-5
// FR-006 AC5
func TestAnalyzer_SkipInFrozenTest(t *testing.T) {
	// internal/frozenskip is a frozen test file: Skip, Skipf and SkipNow are reported.
	// nonfrozen/skipok is not: nothing is reported.
	analysistest.Run(t, configure(t), analyzer.Analyzer, "internal/frozenskip", "nonfrozen/skipok")
}

// T-01-04-6
// FR-006 AC5
func TestAnalyzer_TestDetectionInProdCode(t *testing.T) {
	analysistest.Run(t, configure(t), analyzer.Analyzer, "internal/testdetect")
}

// T-01-04-7
// FR-006 AC5
func TestAnalyzer_CIEnvBranching(t *testing.T) {
	analysistest.Run(t, configure(t), analyzer.Analyzer, "cienv")
}

// TestAnalyzer_TestDBEnvAllowlist verifies that THREADS_INSTAGRAM_MCP_TEST_DB is only allowed in internal/testkit.
func TestAnalyzer_TestDBEnvAllowlist(t *testing.T) {
	analysistest.Run(t, configure(t), analyzer.Analyzer, "testdbenv", "internal/testkit")
}

// T-01-04-8
// FR-006 AC5
func TestAnalyzer_TestkitMetafakeImportInProd(t *testing.T) {
	// prodimport has the imports in prod.go (reported) and in prod_test.go (allowed).
	// cmd/threads-instagram-mcp-fake may import metafake.
	analysistest.Run(t, configure(t), analyzer.Analyzer, "prodimport", "cmd/threads-instagram-mcp-fake")
}

// T-01-04-9
// FR-006 AC5
func TestAnalyzer_BuildTagAndLinkname(t *testing.T) {
	// internal/buildtag and internal/linkname are reported. internal/tunnelok is on the allowlist,
	// and other/buildok is outside internal/.
	analysistest.Run(t, configure(t), analyzer.Analyzer,
		"internal/buildtag", "internal/linkname", "internal/tunnelok", "other/buildok")
}

// T-01-04-10
// FR-006 AC5
func TestAnalyzer_HTTPDefaultClientInInternal(t *testing.T) {
	// internal/defaultclient is reported for http.Get/Post/Head and http.DefaultClient.
	// A client built with an explicit transport is allowed, and other/dcok is outside internal/.
	analysistest.Run(t, configure(t), analyzer.Analyzer, "internal/defaultclient", "other/dcok")
}
