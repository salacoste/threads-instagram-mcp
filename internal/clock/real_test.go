package clock_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
)

// T-01-06-9
// NFR-PROC-1 (seam contract)
func TestRealClock_TimerAndSleepInBubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c clock.Clock = clock.Real{}

		start := c.Now()
		timer := c.NewTimer(10 * time.Second)

		// Before the virtual 10 s elapse the timer has not fired.
		time.Sleep(9 * time.Second)
		synctest.Wait()
		select {
		case <-timer.C():
			t.Fatal("timer fired before its 10s deadline")
		default:
		}

		// After 10 s of virtual time the timer has fired.
		time.Sleep(1 * time.Second)
		synctest.Wait()
		select {
		case fired := <-timer.C():
			if got := fired.Sub(start); got != 10*time.Second {
				t.Fatalf("timer fired at start+%v, want start+10s", got)
			}
		default:
			t.Fatal("timer did not fire after 10s of virtual time")
		}

		// Stop on an already fired timer reports false.
		if timer.Stop() {
			t.Fatal("Stop() on a fired timer = true, want false")
		}

		// Now() advances with virtual time.
		if got := c.Now().Sub(start); got != 10*time.Second {
			t.Fatalf("Now() advanced by %v, want 10s", got)
		}

		// Sleep returns nil after the full duration.
		before := c.Now()
		if err := c.Sleep(context.Background(), 5*time.Second); err != nil {
			t.Fatalf("Sleep(5s) = %v, want nil", err)
		}
		if got := c.Now().Sub(before); got != 5*time.Second {
			t.Fatalf("Sleep(5s) took %v of virtual time, want 5s", got)
		}

		// A stopped timer never fires and Stop reports true for an active one.
		active := c.NewTimer(time.Hour)
		if !active.Stop() {
			t.Fatal("Stop() on an active timer = false, want true")
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		select {
		case <-active.C():
			t.Fatal("stopped timer fired")
		default:
		}

		// Sleep(ctx, 1h) returns ctx.Err() once the context is cancelled.
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() { errc <- c.Sleep(ctx, time.Hour) }()
		synctest.Wait()
		select {
		case err := <-errc:
			t.Fatalf("Sleep returned early with %v", err)
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-errc:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Sleep after cancel = %v, want context.Canceled", err)
			}
		default:
			t.Fatal("Sleep did not return after context cancel")
		}
	})
}
