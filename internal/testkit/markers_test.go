package testkit_test

import (
	"regexp"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-03-02-7
// FR-011 AC1
func TestMarkerSecrets_StableDistinctPattern(t *testing.T) {
	noPanic(t, func() {
		first := testkit.MarkerSecrets()
		second := testkit.MarkerSecrets()
		if first != second {
			t.Fatalf("MarkerSecrets() is not stable across calls: %+v != %+v", first, second)
		}

		all := first.All()
		const wantCount = 7
		if len(all) != wantCount {
			t.Fatalf("Markers.All() returned %d values, want %d", len(all), wantCount)
		}

		pattern := regexp.MustCompile(`^MARKER_[A-Z_]+_[0-9a-f]{8}$`)
		seen := make(map[string]int, len(all))
		for i, v := range all {
			if !pattern.MatchString(v) {
				t.Errorf("marker[%d] = %q does not match %s", i, v, pattern)
			}
			if prev, dup := seen[v]; dup {
				t.Errorf("marker[%d] = %q duplicates marker[%d]", i, v, prev)
			}
			seen[v] = i
		}

		testkit.ScanForMarkers(t, "clean-output", []byte("ordinary output without markers"))
	})
}
