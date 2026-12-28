package docs_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// T-15-05-6
// FR-102 AC1
// NFR-OBS-3
func TestDocs_DoctorCodes_Documented(t *testing.T) {
	root := repoRoot(t)
	goldenRaw := readRepoFile(t, root, "spec/testdata/doctor_codes.golden.json")
	var codes []string
	if err := json.Unmarshal([]byte(goldenRaw), &codes); err != nil {
		t.Fatalf("unmarshal doctor_codes.golden.json: %v", err)
	}
	if len(codes) == 0 {
		t.Fatalf("doctor_codes.golden.json is empty")
	}

	expected := make(map[string]bool, len(codes))
	for _, c := range codes {
		expected[c] = true
	}

	for _, rel := range []string{"docs/doctor.md", "docs/doctor.ru.md"} {
		raw := readRepoFile(t, root, rel)
		sections := parseH2Sections(raw)
		byHeading := make(map[string]mdSection, len(sections))
		for _, s := range sections {
			byHeading[s.heading] = s
			if !expected[s.heading] {
				t.Errorf("%s: undocumented/unknown doctor code heading ## %s", rel, s.heading)
			}
		}

		for _, code := range codes {
			sec, ok := byHeading[code]
			if !ok {
				t.Errorf("%s: missing ## %s section", rel, code)
				continue
			}
			if sec.slug != code {
				t.Errorf("%s: heading %q anchor slug = %q, want %q", rel, code, sec.slug, code)
			}
			if !strings.Contains(sec.body, "Fix:") {
				t.Errorf("%s: section %q missing 'Fix:' line", rel, code)
			}
		}
	}
}
