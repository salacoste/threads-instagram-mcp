package docs_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

var docFlagRe = regexp.MustCompile(`--[a-z][a-z0-9-]*`)

// T-15-05-2
// FR-102 AC1
func TestDocs_FlagsExistInHelp(t *testing.T) {
	root := repoRoot(t)
	bin := testkit.BuildBinary(t)

	helpCmds := [][]string{
		{"--help"},
		{"serve", "--help"},
		{"install", "--help"},
		{"call", "--help"},
		{"config", "show", "--help"},
		{"keys", "rotate", "--help"},
		{"accounts", "--help"},
		{"audit", "verify", "--help"},
		{"breaker", "reset", "--help"},
		{"daemon", "token", "--help"},
		{"doctor", "--help"},
	}

	knownFlags := make(map[string]bool)
	for _, args := range helpCmds {
		cmd := exec.Command(bin, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v failed: %v\n%s", bin, args, err, out)
		}
		for _, f := range docFlagRe.FindAllString(string(out), -1) {
			knownFlags[f] = true
		}
	}

	if !knownFlags["--mode"] || !knownFlags["--kek-file"] || !knownFlags["--public-url"] {
		t.Fatalf("help output missing expected core flags; collected %d flags", len(knownFlags))
	}

	// Verify failure path: a removed/unknown flag must be rejected.
	if err := validateFlagsAgainstHelp([]string{"--removed-obsolete-flag"}, knownFlags); err == nil {
		t.Fatalf("expected removed flag to fail validation, got nil")
	}

	// 1. Check every .json and .toml file under docs/clients/.
	clientsDir := filepath.Join(root, "docs", "clients")
	entries, err := os.ReadDir(clientsDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", clientsDir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext != ".json" && ext != ".toml" {
			continue
		}
		rel := "docs/clients/" + e.Name()
		raw := readRepoFile(t, root, rel)
		flags := docFlagRe.FindAllString(raw, -1)
		if len(flags) == 0 {
			t.Fatalf("%s: expected at least one --flag", rel)
		}
		if err := validateFlagsAgainstHelp(flags, knownFlags); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}

	// 2. Check every fenced sh/bash block across README*.md and onboarding docs/*.md.
	for _, rel := range onboardingDocFiles(t, root) {
		raw := readRepoFile(t, root, rel)
		for idx, block := range parseFencedBlocks(raw) {
			if block.lang != "sh" && block.lang != "bash" {
				continue
			}
			flags := docFlagRe.FindAllString(block.content, -1)
			if err := validateFlagsAgainstHelp(flags, knownFlags); err != nil {
				t.Errorf("%s (sh block #%d): %v", rel, idx+1, err)
			}
		}
	}
}

func validateFlagsAgainstHelp(flags []string, known map[string]bool) error {
	var unknown []string
	for _, f := range flags {
		if !known[f] {
			unknown = append(unknown, f)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("flags not found in --help output: %s", strings.Join(unknown, ", "))
	}
	return nil
}
