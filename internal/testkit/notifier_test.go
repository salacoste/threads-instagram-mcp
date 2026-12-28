package testkit_test

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-01-01-7
// FR-009 AC1
func TestRecordingNotifier_RecordsInOrderAndCopies(t *testing.T) {
	noPanic(t, func() {
		n1 := domain.Notification{Kind: "approval_needed", OpID: "op_0001", Message: "first"}
		n2 := domain.Notification{Kind: "published", OpID: "op_0002", Message: "second"}
		ctx := context.Background()

		var rn testkit.RecordingNotifier // zero value is ready to use
		if got := rn.Notifications(); len(got) != 0 {
			t.Fatalf("new recorder holds %d notifications, want 0", len(got))
		}
		if err := rn.Notify(ctx, n1); err != nil {
			t.Fatalf("Notify(n1) = %v", err)
		}
		if err := rn.Notify(ctx, n2); err != nil {
			t.Fatalf("Notify(n2) = %v", err)
		}
		want := []domain.Notification{n1, n2}
		if got := rn.Notifications(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Notifications() = %+v, want %+v", got, want)
		}

		// Changing the returned slice must not change the recorder.
		got := rn.Notifications()
		got[0] = domain.Notification{Kind: "tampered"}
		if again := rn.Notifications(); !reflect.DeepEqual(again, want) {
			t.Fatalf("recorder changed through the returned slice: %+v, want %+v", again, want)
		}

		rn.Reset()
		if after := rn.Notifications(); len(after) != 0 {
			t.Fatalf("Notifications() after Reset has %d entries, want 0", len(after))
		}

		// Concurrent Notify from two goroutines: both are kept.
		var wg sync.WaitGroup
		for _, n := range []domain.Notification{n1, n2} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = rn.Notify(ctx, n)
			}()
		}
		wg.Wait()
		conc := rn.Notifications()
		if len(conc) != 2 {
			t.Fatalf("concurrent Notify recorded %d notifications, want 2", len(conc))
		}
		seen := map[string]bool{conc[0].OpID: true, conc[1].OpID: true}
		if !seen["op_0001"] || !seen["op_0002"] {
			t.Fatalf("concurrent Notify lost an entry: %+v", conc)
		}
	})
}
