package lockfile_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/tools/freeze/lockfile"
)

// T-01-02-8
// FR-006 AC1
func TestLockfile_ParseRoundTrip(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "FROZEN.lock.golden"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := lockfile.Parse(bytes.NewReader(golden))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if l.Version != 1 || l.Wave != 0 {
		t.Errorf("version/wave = %d/%d, want 1/0", l.Version, l.Wave)
	}
	if len(l.Files) != 5 {
		t.Fatalf("parsed %d files, want 5", len(l.Files))
	}
	first := l.Files[0]
	if first.Path != "contracts/api/internal_seam.txt" ||
		first.SHA256 != "72b591a18b174cc897bd47962e4709381f1d60f859a57182e604cb8bbc89b165" {
		t.Errorf("first file entry = %+v", first)
	}
	if len(l.Tests) != 1 || l.Tests[0].Pkg != "internal/pkg" {
		t.Fatalf("tests = %+v, want one package internal/pkg", l.Tests)
	}
	wantNames := []string{"FuzzC", "TestA", "TestB", "TestB/x"}
	if got := l.Tests[0].Names; len(got) != len(wantNames) {
		t.Fatalf("names = %v, want %v", got, wantNames)
	} else {
		for i := range wantNames {
			if got[i] != wantNames[i] {
				t.Fatalf("names = %v, want %v", got, wantNames)
			}
		}
	}
	if len(l.APISnap) != 1 || l.APISnap[0].Path != "contracts/api/internal_seam.txt" {
		t.Errorf("apisnap = %+v", l.APISnap)
	}

	out, err := l.Marshal()
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !bytes.Equal(out, golden) {
		t.Fatalf("Marshal(Parse(golden)) differs from golden\n--- got ---\n%s\n--- want ---\n%s", out, golden)
	}
}
