package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var mdLinkRe = regexp.MustCompile(`!?\[[^\]]*\]\(([^)]+)\)`)

// T-15-05-3
// FR-102 AC1
func TestDocs_LinksResolve(t *testing.T) {
	root := repoRoot(t)

	// 1. README.md must link to all 6 EN guides.
	readmeEN := readRepoFile(t, root, "README.md")
	requiredEN := []string{
		"docs/meta-app-setup.md",
		"docs/first-post-checklist.md",
		"docs/clients.md",
		"docs/confirm-channels.md",
		"docs/doctor.md",
		"docs/modes.md",
	}
	for _, target := range requiredEN {
		if !strings.Contains(readmeEN, "("+target+")") {
			t.Errorf("README.md missing link to %s", target)
		}
	}

	// 2. README.ru.md must link to all 6 RU guides.
	readmeRU := readRepoFile(t, root, "README.ru.md")
	requiredRU := []string{
		"docs/meta-app-setup.ru.md",
		"docs/first-post-checklist.ru.md",
		"docs/clients.ru.md",
		"docs/confirm-channels.ru.md",
		"docs/doctor.ru.md",
		"docs/modes.ru.md",
	}
	for _, target := range requiredRU {
		if !strings.Contains(readmeRU, "("+target+")") {
			t.Errorf("README.ru.md missing link to %s", target)
		}
	}

	// 3. docs/clients.md and docs/clients.ru.md must link to all 6 client configs.
	clientFiles := []string{
		"clients/claude-desktop.json",
		"clients/claude-code.json",
		"clients/cursor.json",
		"clients/vscode.json",
		"clients/codex.toml",
		"clients/chatgpt-remote.md",
	}
	for _, doc := range []string{"docs/clients.md", "docs/clients.ru.md"} {
		body := readRepoFile(t, root, doc)
		for _, cf := range clientFiles {
			if !strings.Contains(body, "("+cf+")") {
				t.Errorf("%s missing link to %s", doc, cf)
			}
		}
	}

	// 4. Every relative link and #anchor in onboarding docs must resolve, and no non-code link may target localhost.
	anchorCache := make(map[string]map[string]bool)
	getAnchors := func(rel string) map[string]bool {
		if a, ok := anchorCache[rel]; ok {
			return a
		}
		a := collectAnchors(readRepoFile(t, root, rel))
		anchorCache[rel] = a
		return a
	}

	for _, rel := range onboardingDocFiles(t, root) {
		raw := readRepoFile(t, root, rel)
		stripped := stripFencedCodeAndInlineCode(raw)
		matches := mdLinkRe.FindAllStringSubmatch(stripped, -1)
		for _, m := range matches {
			dest := strings.TrimSpace(m[1])
			if idx := strings.IndexAny(dest, " \t"); idx >= 0 {
				dest = dest[:idx]
			}
			dest = strings.Trim(dest, "<>")
			if dest == "" {
				continue
			}

			lower := strings.ToLower(dest)
			if strings.Contains(lower, "localhost") {
				t.Errorf("%s: link %q points to localhost outside fenced code", rel, dest)
			}

			if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
				continue
			}

			filePart, anchorPart, hasAnchor := strings.Cut(dest, "#")
			targetRel := rel
			if filePart != "" {
				joined := filepath.Clean(filepath.Join(filepath.Dir(filepath.FromSlash(rel)), filepath.FromSlash(filePart)))
				targetAbs := filepath.Join(root, joined)
				if _, err := os.Stat(targetAbs); err != nil {
					t.Errorf("%s: relative link %q does not exist (%v)", rel, dest, err)
					continue
				}
				targetRel = filepath.ToSlash(joined)
			}

			if hasAnchor && anchorPart != "" {
				anchors := getAnchors(targetRel)
				if !anchors[anchorPart] {
					t.Errorf("%s: anchor #%s not found in %s", rel, anchorPart, targetRel)
				}
			}
		}
	}
}
