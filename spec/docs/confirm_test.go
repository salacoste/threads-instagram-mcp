package docs_test

import (
	"strings"
	"testing"
)

// T-15-05-5
// FR-102 AC1
func TestDocs_ConfirmChannels_Documented(t *testing.T) {
	root := repoRoot(t)
	channels := []string{
		"mrtr",
		"elicitation",
		"approval_link",
		"tool_code",
		"scheduled",
		"deny",
	}

	for _, rel := range []string{"docs/confirm-channels.md", "docs/confirm-channels.ru.md"} {
		raw := readRepoFile(t, root, rel)
		sections := parseH2Sections(raw)
		byHeading := make(map[string]mdSection, len(sections))
		for _, s := range sections {
			byHeading[s.heading] = s
		}

		for _, ch := range channels {
			sec, ok := byHeading[ch]
			if !ok {
				t.Errorf("%s: missing ## %s section", rel, ch)
				continue
			}
			if !strings.Contains(sec.body, "Strength:") {
				t.Errorf("%s: section %q missing 'Strength:' line", rel, ch)
			}
			if !strings.Contains(sec.body, "Allowed classes:") {
				t.Errorf("%s: section %q missing 'Allowed classes:' line", rel, ch)
			}
		}
	}
}
