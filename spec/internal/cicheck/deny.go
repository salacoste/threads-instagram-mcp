package cicheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	settingsFile    = ".claude/settings.json"
	frozenGlobsFile = "spec/frozen.globs"
)

func denyRules(root string) []Violation {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(settingsFile)))
	if err != nil {
		return []Violation{{File: settingsFile, Subject: settingsFile, Message: "cannot read: " + err.Error()}}
	}
	var settings struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(b, &settings); err != nil {
		return []Violation{{File: settingsFile, Subject: settingsFile, Message: "cannot parse JSON: " + err.Error()}}
	}
	globs, err := readGlobs(root)
	if err != nil {
		return []Violation{{File: frozenGlobsFile, Subject: frozenGlobsFile, Message: err.Error()}}
	}

	denied := map[string]bool{} // "Edit:spec/**" -> true
	commitDenied := false
	for _, rule := range settings.Permissions.Deny {
		rule = strings.TrimSpace(rule)
		for _, tool := range []string{"Edit", "Write"} {
			if arg, ok := strings.CutPrefix(rule, tool+"("); ok && strings.HasSuffix(arg, ")") {
				denied[tool+":"+normPath(strings.TrimSuffix(arg, ")"))] = true
			}
		}
		if (strings.HasPrefix(rule, "Bash(git commit") || strings.HasPrefix(rule, "Bash(git add")) &&
			strings.Contains(rule, frozenLock) {
			commitDenied = true
		}
	}

	var vs []Violation
	for _, g := range append(globs, frozenLock) {
		for _, tool := range []string{"Edit", "Write"} {
			if !denied[tool+":"+normPath(g)] {
				vs = append(vs, Violation{File: settingsFile, Subject: g,
					Message: fmt.Sprintf("permissions.deny has no %s(%s) rule", tool, g)})
			}
		}
	}
	if !commitDenied {
		vs = append(vs, Violation{File: settingsFile, Subject: frozenLock,
			Message: "permissions.deny has no Bash(git commit...) or Bash(git add...) rule naming " + frozenLock})
	}
	return vs
}

// normPath drops a leading "./" or "/" so that /spec/** and spec/** compare equal.
func normPath(p string) string {
	p = strings.TrimSpace(p)
	if s, ok := strings.CutPrefix(p, "./"); ok {
		return s
	}
	return strings.TrimPrefix(p, "/")
}

// readGlobs returns the non-empty, non-comment lines of spec/frozen.globs.
func readGlobs(root string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(frozenGlobsFile)))
	if err != nil {
		return nil, fmt.Errorf("cannot read: %w", err)
	}
	var globs []string
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			globs = append(globs, l)
		}
	}
	if len(globs) == 0 {
		return nil, fmt.Errorf("no globs")
	}
	return globs, nil
}
