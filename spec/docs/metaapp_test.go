package docs_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
)

// T-15-05-7
// FR-102 AC1
func TestDocs_MetaAppGuide_StepsAndScopes(t *testing.T) {
	root := repoRoot(t)

	frozenRaw := readRepoFile(t, root, "spec/docs/testdata/required_scopes.txt")
	var frozenScopes []string
	for _, line := range strings.Split(strings.ReplaceAll(frozenRaw, "\r\n", "\n"), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			frozenScopes = append(frozenScopes, s)
		}
	}
	if len(frozenScopes) == 0 {
		t.Fatalf("required_scopes.txt is empty")
	}

	allToolsets := []string{"threads.write", "threads.read", "threads.moderation", "insights", "threads.delete"}
	actualScopes := accounts.RequiredScopes(allToolsets)
	if !slices.Equal(frozenScopes, actualScopes) {
		t.Fatalf("required_scopes.txt = %v, want %v from accounts.RequiredScopes", frozenScopes, actualScopes)
	}

	requiredAnchors := []string{
		"create-app",
		"threads-tester",
		"scopes",
		"https-redirect",
		"tunnel-for-local",
		"token-import",
	}

	for _, rel := range []string{"docs/meta-app-setup.md", "docs/meta-app-setup.ru.md"} {
		raw := readRepoFile(t, root, rel)
		anchors := collectAnchors(raw)
		for _, a := range requiredAnchors {
			if !anchors[a] {
				t.Errorf("%s: missing required anchor #%s", rel, a)
			}
		}

		sections := parseH2Sections(raw)
		if len(sections) < 3 {
			t.Fatalf("%s: expected at least 3 ## sections, got %d", rel, len(sections))
		}
		scopesSec := sections[2]
		for _, sc := range frozenScopes {
			if !strings.Contains(scopesSec.body, sc) {
				t.Errorf("%s: scopes section %q missing scope %q", rel, scopesSec.heading, sc)
			}
		}

		if !strings.Contains(raw, "90") {
			t.Errorf("%s: must document 90-day grant expiry", rel)
		}
		if !strings.Contains(raw, "2027-03-22") {
			t.Errorf("%s: must document 2027-03-22 public 18+ rule", rel)
		}
		if !strings.Contains(raw, "accounts import") {
			t.Errorf("%s: must document manual token import via accounts import", rel)
		}
	}
}
