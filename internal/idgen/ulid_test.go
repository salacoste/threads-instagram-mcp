package idgen_test

import (
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// Hand-computed expectations (not produced by the code under test):
//   - T0 = 2026-12-01T00:00:00Z = 1796083200000 ms since the epoch, whose
//     48-bit Crockford base32 form (10 chars) is "01M8QEDC00".
//   - The first 10 bytes of rand.NewChaCha8(seed) for the seed below are
//     5a2f2b60b1017db4720b, whose 80-bit Crockford base32 form (16 chars) is
//     "B8QJPR5H05YV8WGB".
const (
	goldenTimePart  = "01M8QEDC00"
	goldenFirstULID = "op_01M8QEDC00B8QJPR5H05YV8WGB"
	idCount         = 10000
)

var ulidPattern = regexp.MustCompile(`^op_[0-9A-HJKMNP-TV-Z]{26}$`)

func seededReader() *rand.ChaCha8 {
	var seed [32]byte
	copy(seed[:], "threads-instagram-mcp-test-seed!")
	return rand.NewChaCha8(seed)
}

// T-01-06-10
// NFR-PROC-1 (seam contract)
func TestULID_FormatUniqueSortedGolden(t *testing.T) {
	gen := idgen.NewULID(testkit.FixedClock(testkit.T0), seededReader())

	ids := make([]string, idCount)
	seen := make(map[string]struct{}, idCount)
	for i := range ids {
		id := gen.New("op")
		ids[i] = id
		if !ulidPattern.MatchString(id) {
			t.Fatalf("id #%d = %q, does not match %s", i, id, ulidPattern)
		}
		if got := strings.TrimPrefix(id, "op_")[:10]; got != goldenTimePart {
			t.Fatalf("id #%d time part = %q, want %q (clock is fixed at T0)", i, got, goldenTimePart)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("id #%d = %q is a duplicate", i, id)
		}
		seen[id] = struct{}{}
	}

	if !sort.StringsAreSorted(ids) {
		t.Fatal("ids do not sort in creation order within one millisecond")
	}
	if ids[0] != goldenFirstULID {
		t.Fatalf("first id = %q, want golden %q", ids[0], goldenFirstULID)
	}
}
