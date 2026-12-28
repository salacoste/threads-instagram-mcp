package graph_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
)

// T-03-07-3
// FR-016 AC2
func TestClassify_AccountIneligible(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "testdata", "fixtures", "threads")
	fixtures := []string{
		"error_private_profile.json",
		"error_under_18.json",
		"error_account_ineligible.json",
	}

	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			status, body := loadErrorFixture(t, filepath.Join(dir, name))
			got := graph.Classify(status, body)
			if got == nil {
				t.Fatalf("Classify(%s) returned nil", name)
			}
			if got.Code != errs.CodeAccountIneligible {
				t.Errorf("Code = %q, want %q", got.Code, errs.CodeAccountIneligible)
			}
			if got.Category != errs.CategoryPermission {
				t.Errorf("Category = %q, want %q", got.Category, errs.CategoryPermission)
			}
			if got.Retryable {
				t.Errorf("Retryable = true, want false")
			}
			hintLower := strings.ToLower(got.Hint)
			if !strings.Contains(hintLower, "public") || !strings.Contains(got.Hint, "18") {
				t.Errorf("Hint = %q, want mention of 'public' and '18'", got.Hint)
			}
			if got.Upstream == nil {
				t.Fatal("Upstream is nil")
			}
			if !strings.HasPrefix(got.Upstream.Message, "[untrusted] ") {
				t.Errorf("Upstream.Message = %q, want prefix [untrusted] ", got.Upstream.Message)
			}
		})
	}
}
