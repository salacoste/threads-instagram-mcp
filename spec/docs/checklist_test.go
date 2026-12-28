package docs_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var stepHeadingRe = regexp.MustCompile(`^(\d+)\.\s+`)

// T-15-05-8
// FR-102 AC1
func TestDocs_FirstPostChecklist_Structure(t *testing.T) {
	root := repoRoot(t)

	for _, rel := range []string{"docs/first-post-checklist.md", "docs/first-post-checklist.ru.md"} {
		raw := readRepoFile(t, root, rel)
		sections := parseH2Sections(raw)

		var steps []mdSection
		for _, s := range sections {
			if stepHeadingRe.MatchString(s.heading) {
				steps = append(steps, s)
			}
		}
		if len(steps) == 0 {
			t.Fatalf("%s: no numbered step headings found", rel)
		}

		doctorIdx := -1
		firstPostIdx := -1
		for i, step := range steps {
			m := stepHeadingRe.FindStringSubmatch(step.heading)
			num, err := strconv.Atoi(m[1])
			if err != nil {
				t.Fatalf("%s: parse step number %q: %v", rel, step.heading, err)
			}
			if num != i+1 {
				t.Errorf("%s: step #%d has number %d (gap or out-of-order)", rel, i+1, num)
			}
			if !strings.Contains(step.body, "Expected:") {
				t.Errorf("%s: step %d (%q) missing 'Expected:' line", rel, num, step.heading)
			}
			combined := step.heading + "\n" + step.body
			if doctorIdx == -1 && strings.Contains(combined, "doctor") {
				doctorIdx = i
			}
			if firstPostIdx == -1 && strings.Contains(combined, "threads_post") {
				firstPostIdx = i
			}
		}

		if doctorIdx == -1 {
			t.Errorf("%s: no step mentions doctor", rel)
		}
		if firstPostIdx == -1 {
			t.Errorf("%s: no step mentions threads_post", rel)
		}
		if doctorIdx >= 0 && firstPostIdx >= 0 && doctorIdx >= firstPostIdx {
			t.Errorf("%s: doctor step (%d) must precede first threads_post step (%d)", rel, doctorIdx+1, firstPostIdx+1)
		}

		if !strings.Contains(raw, "| Step | Started | Finished | Notes |") {
			t.Errorf("%s: missing Markdown time log table header '| Step | Started | Finished | Notes |'", rel)
		}
	}
}
