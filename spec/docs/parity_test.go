package docs_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-15-05-4
// FR-102 AC1
func TestDocs_ENRUParity(t *testing.T) {
	root := repoRoot(t)

	pairs := [][2]string{
		{"README.md", "README.ru.md"},
	}

	entries, err := os.ReadDir(filepath.Join(root, "docs"))
	if err != nil {
		t.Fatalf("readdir docs: %v", err)
	}

	enDocs := make(map[string]bool)
	ruDocs := make(map[string]bool)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".ru.md") {
			base := strings.TrimSuffix(name, ".ru.md")
			ruDocs[base] = true
		} else {
			base := strings.TrimSuffix(name, ".md")
			enDocs[base] = true
		}
	}

	for base := range enDocs {
		if !ruDocs[base] {
			t.Errorf("docs/%s.md is missing Russian twin docs/%s.ru.md", base, base)
			continue
		}
		pairs = append(pairs, [2]string{"docs/" + base + ".md", "docs/" + base + ".ru.md"})
	}
	for base := range ruDocs {
		if !enDocs[base] {
			t.Errorf("docs/%s.ru.md is missing English twin docs/%s.md", base, base)
		}
	}

	for _, pair := range pairs {
		enRel, ruRel := pair[0], pair[1]
		enRaw := readRepoFile(t, root, enRel)
		ruRaw := readRepoFile(t, root, ruRel)

		enSections := parseH2Sections(enRaw)
		ruSections := parseH2Sections(ruRaw)
		if len(enSections) != len(ruSections) {
			t.Errorf("%s vs %s: ## heading count mismatch (%d vs %d)", enRel, ruRel, len(enSections), len(ruSections))
		}

		enBlocks := parseFencedBlocks(enRaw)
		ruBlocks := parseFencedBlocks(ruRaw)
		if len(enBlocks) != len(ruBlocks) {
			t.Errorf("%s vs %s: fenced code block count mismatch (%d vs %d)", enRel, ruRel, len(enBlocks), len(ruBlocks))
			continue
		}
		for i := range enBlocks {
			if enBlocks[i].lang != ruBlocks[i].lang {
				t.Errorf("%s vs %s: block #%d lang mismatch (%q vs %q)", enRel, ruRel, i+1, enBlocks[i].lang, ruBlocks[i].lang)
			}
			if enBlocks[i].content != ruBlocks[i].content {
				t.Errorf("%s vs %s: block #%d content mismatch:\nEN:\n%s\nRU:\n%s", enRel, ruRel, i+1, enBlocks[i].content, ruBlocks[i].content)
			}
		}
	}
}
