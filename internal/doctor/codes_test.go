package doctor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/doctor"
)

var snakeCaseRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// T-15-04-6
// FR-101 AC1
func TestDoctorCodes_Golden(t *testing.T) {
	cat := doctor.Catalog()
	if len(cat) == 0 {
		t.Fatal("Catalog() must not be empty")
	}

	seen := make(map[string]struct{}, len(cat))
	for _, info := range cat {
		if !snakeCaseRe.MatchString(info.Code) {
			t.Errorf("code %q is not snake_case", info.Code)
		}
		if _, dup := seen[info.Code]; dup {
			t.Errorf("duplicate code %q in Catalog()", info.Code)
		}
		seen[info.Code] = struct{}{}
		if info.Check == "" {
			t.Errorf("code %q has empty Check", info.Code)
		}
		switch info.Severity {
		case doctor.StatusOK, doctor.StatusWarn, doctor.StatusFail, doctor.StatusSkip:
		default:
			t.Errorf("code %q has invalid severity %q", info.Code, info.Severity)
		}
		if info.FixTemplate == "" {
			t.Errorf("code %q has empty FixTemplate", info.Code)
		}
	}

	got := doctor.AllCodes()
	if !slices.IsSorted(got) {
		t.Fatalf("AllCodes() is not sorted: %v", got)
	}

	goldenPath := filepath.Join("..", "..", "spec", "testdata", "doctor_codes.golden.json")
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	var want []string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("unmarshal golden %s: %v", goldenPath, err)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("AllCodes() mismatch with %s:\ngot:  %v\nwant: %v", goldenPath, got, want)
	}
}
