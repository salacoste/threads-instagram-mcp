package testkit_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-01-01-4
// FR-009 AC1
func TestSeqIDGen_PerPrefixSequenceAndConcurrency(t *testing.T) {
	noPanic(t, func() {
		g := testkit.SeqIDGen()
		if got := g.New("op"); got != "op_0001" {
			t.Fatalf("first op ID = %q, want op_0001", got)
		}
		if got := g.New("op"); got != "op_0002" {
			t.Fatalf("second op ID = %q, want op_0002", got)
		}
		if got := g.New("stg"); got != "stg_0001" {
			t.Fatalf("first stg ID = %q, want stg_0001 (counters are per prefix)", got)
		}

		// A second generator starts from 1 again: no counter shared across instances.
		if got := testkit.SeqIDGen().New("op"); got != "op_0001" {
			t.Fatalf("fresh generator first op ID = %q, want op_0001", got)
		}

		// 100 concurrent calls on a fresh generator give op_0001..op_0100 exactly once each.
		g2 := testkit.SeqIDGen()
		const n = 100
		ids := make(chan string, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ids <- g2.New("op")
			}()
		}
		wg.Wait()
		close(ids)
		seen := make(map[string]int, n)
		for id := range ids {
			seen[id]++
		}
		if len(seen) != n {
			t.Fatalf("got %d distinct IDs from %d concurrent calls, want %d", len(seen), n, n)
		}
		for i := 1; i <= n; i++ {
			want := fmt.Sprintf("op_%04d", i)
			if seen[want] != 1 {
				t.Fatalf("ID %s seen %d times, want exactly once", want, seen[want])
			}
		}
	})
}
