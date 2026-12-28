package workflows_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type ciWorkflow struct {
	Jobs map[string]ciJob `yaml:"jobs"`
}

type ciJob struct {
	Env   map[string]string `yaml:"env"`
	Steps []ciStep          `yaml:"steps"`
}

type ciStep struct {
	Env map[string]string `yaml:"env"`
	Run string            `yaml:"run"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("cannot find repository root containing go.mod")
		}
		dir = parent
	}
}

// T-18-01-5
// FR-120 AC1
func TestWorkflows_UnitPgJobPresent(t *testing.T) {
	ciPath := filepath.Join(repoRoot(t), ".github", "workflows", "ci.yml")
	b, err := os.ReadFile(ciPath)
	if err != nil {
		t.Fatalf("read %s: %v", ciPath, err)
	}
	var wf ciWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatalf("parse %s: %v", ciPath, err)
	}

	job, ok := wf.Jobs["unit-pg"]
	if !ok {
		t.Fatalf("%s has no unit-pg job", ciPath)
	}

	hasPgEnv := job.Env["THREADS_INSTAGRAM_MCP_TEST_DB"] == "pg"
	hasCheckRanPg := false
	checkRanRe := regexp.MustCompile(`check-ran\s+.*--suite(?:=|\s+)pg`)
	for _, s := range job.Steps {
		if s.Env["THREADS_INSTAGRAM_MCP_TEST_DB"] == "pg" ||
			strings.Contains(s.Run, "THREADS_INSTAGRAM_MCP_TEST_DB=pg") {
			hasPgEnv = true
		}
		if checkRanRe.MatchString(s.Run) {
			hasCheckRanPg = true
		}
	}

	if !hasPgEnv {
		t.Fatalf("unit-pg job does not set THREADS_INSTAGRAM_MCP_TEST_DB=pg")
	}
	if !hasCheckRanPg {
		t.Fatalf("unit-pg job does not invoke check-ran --suite pg")
	}
}
