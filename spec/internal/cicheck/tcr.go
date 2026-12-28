package cicheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const tcrFile = "docs/test-change-requests/TEMPLATE.md"

var tcrHeadings = []string{"Test ID", "Problem", "Evidence", "Proposed diff", "Status"}

var mdHeading = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*\s*$`)

func tcrTemplate(root string) []Violation {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tcrFile)))
	if err != nil {
		return []Violation{{File: tcrFile, Subject: tcrFile, Message: "cannot read: " + err.Error()}}
	}
	have := map[string]bool{}
	inFence := false
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if m := mdHeading.FindStringSubmatch(l); m != nil && !inFence {
			have[strings.ToLower(m[1])] = true
		}
	}
	var vs []Violation
	for _, h := range tcrHeadings {
		if !have[strings.ToLower(h)] {
			vs = append(vs, Violation{File: tcrFile, Subject: h, Message: "heading is missing"})
		}
	}
	return vs
}
