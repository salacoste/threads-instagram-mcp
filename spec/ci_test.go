package spec_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/spec/internal/cicheck"
)

// checker is one cicheck function: it returns the violations found under a repository root.
type checker func(root string) []cicheck.Violation

// runChecker runs c on root and converts a panic into a test failure, so that a stub that panics is
// reported as a failed test and does not abort the remaining tests of the package.
func runChecker(t *testing.T, c checker, root string) (vs []cicheck.Violation) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("unexpected panic: %v", r)
		}
	}()
	return c(root)
}

func requireClean(t *testing.T, c checker) {
	t.Helper()
	for _, v := range runChecker(t, c, "..") {
		t.Errorf("%s", v)
	}
}

// T-01-05-1
// FR-006 AC6
func TestCI_BlockingJobsAndCommands(t *testing.T) {
	requireClean(t, cicheck.BlockingJobs)
}

// T-01-05-2
// FR-006 AC6
func TestCI_UnitAndSpecPipeIntoCheckRan(t *testing.T) {
	requireClean(t, cicheck.UnitSpecPipeIntoCheckRan)
}

// T-01-05-3
// FR-006 AC6
func TestCI_ExpectRedOnLockChange(t *testing.T) {
	requireClean(t, cicheck.ExpectRed)
}

// T-01-05-4
// FR-009 AC3
func TestCI_NightlyFlakyFuzzMutation(t *testing.T) {
	requireClean(t, cicheck.Nightly)
}

// T-01-05-5
// NFR-PROC-2
func TestCodeowners_FrozenPathsOwnerOnly(t *testing.T) {
	requireClean(t, cicheck.Codeowners)
}

// T-01-05-6
// NFR-PROC-7
func TestAgentDenyRules_CoverFrozenGlobs(t *testing.T) {
	requireClean(t, cicheck.DenyRules)
}

// T-01-05-7
// FR-006 AC6
func TestGolangci_LintersAndAnalyzer(t *testing.T) {
	requireClean(t, cicheck.Golangci)
}

// T-01-05-8
// NFR-PROC-5
func TestTCRTemplate_Sections(t *testing.T) {
	requireClean(t, cicheck.TCRTemplate)
}

// T-01-05-9
// FR-006 AC6
func TestCIChecks_DetectViolations(t *testing.T) {
	all := []struct {
		name string
		c    checker
	}{
		{"BlockingJobs", cicheck.BlockingJobs},
		{"UnitSpecPipeIntoCheckRan", cicheck.UnitSpecPipeIntoCheckRan},
		{"ExpectRed", cicheck.ExpectRed},
		{"Nightly", cicheck.Nightly},
		{"Codeowners", cicheck.Codeowners},
		{"DenyRules", cicheck.DenyRules},
		{"Golangci", cicheck.Golangci},
		{"TCRTemplate", cicheck.TCRTemplate},
	}
	cases := []struct {
		dir     string // spec/testdata/cibad/<dir> is a complete mini repository with one planted violation
		checker string // the checker that must report it
		subject string // the job, glob or file the violation is about
	}{
		{"continue-on-error", "UnitSpecPipeIntoCheckRan", "unit"},
		{"no-check-ran", "UnitSpecPipeIntoCheckRan", "spec"},
		{"codeowners-override", "Codeowners", "spec/**"},
		{"deny-missing", "DenyRules", "metafake/**"},
	}
	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			root := "testdata/cibad/" + tc.dir
			for _, a := range all {
				vs := runChecker(t, a.c, root)
				if a.name != tc.checker {
					// the fixture is otherwise correct: only the planted violation may fire
					for _, v := range vs {
						t.Errorf("%s reported a violation the fixture does not plant: %s", a.name, v)
					}
					continue
				}
				if len(vs) == 0 {
					t.Errorf("%s reported no violation on %s, want one about %q", a.name, root, tc.subject)
					continue
				}
				found := false
				for _, v := range vs {
					if strings.Contains(fmt.Sprint(v), tc.subject) {
						found = true
					}
				}
				if !found {
					t.Errorf("%s violations %v do not mention %q", a.name, vs, tc.subject)
				}
			}
		})
	}
}
