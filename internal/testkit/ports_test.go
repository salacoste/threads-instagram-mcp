package testkit_test

import (
	"context"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

var (
	_ clock.Clock     = (*testkit.Clock)(nil)
	_ idgen.IDGen     = (*testkit.IDGen)(nil)
	_ domain.Notifier = (*testkit.RecordingNotifier)(nil)
)

// T-01-06-11
// NFR-PROC-1 (seam contract)
func TestTestkitDoubles_SatisfyPorts(t *testing.T) {
	t.Run("clock", func(t *testing.T) {
		var c clock.Clock = testkit.FixedClock(testkit.T0)
		if got := c.Now(); !got.Equal(testkit.T0) {
			t.Fatalf("Now() = %v, want T0 %v", got, testkit.T0)
		}
	})

	t.Run("idgen", func(t *testing.T) {
		var g idgen.IDGen = testkit.SeqIDGen()
		if got := g.New("op"); got != "op_0001" {
			t.Fatalf("New(op) = %q, want op_0001", got)
		}
	})

	t.Run("notifier", func(t *testing.T) {
		rec := &testkit.RecordingNotifier{}
		var n domain.Notifier = rec
		want := domain.Notification{Kind: "approval_needed", OpID: "op_0001", Message: "hello"}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := n.Notify(ctx, want); err != nil {
			t.Fatalf("Notify() = %v, want nil", err)
		}
		got := rec.Notifications()
		if len(got) != 1 || got[0] != want {
			t.Fatalf("Notifications() = %+v, want [%+v]", got, want)
		}
	})
}
