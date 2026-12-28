package spec_test

import (
	"os"
	"strings"
	"testing"
)

// T-01-02-9
// FR-006 AC1, FR-009 AC1
func TestFrozenGlobs_ExactList(t *testing.T) {
	want := []string{
		"spec/**",
		"metafake/**",
		"testdata/fixtures/**",
		"contracts/api/**",
		"internal/testkit/**",
		"internal/**/*_test.go",
		"tools/freeze/**",
		".golangci.yml",
		".github/workflows/**",
		"CODEOWNERS",
	}
	raw, err := os.ReadFile("frozen.globs")
	if err != nil {
		t.Fatalf("reading spec/frozen.globs: %v", err)
	}
	var got []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		got = append(got, line)
	}
	if len(got) != len(want) {
		t.Fatalf("spec/frozen.globs has %d globs %q, want %d %q", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("glob %d = %q, want %q", i+1, got[i], want[i])
		}
	}
}
