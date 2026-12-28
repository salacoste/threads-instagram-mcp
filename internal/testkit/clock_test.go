package testkit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-01-01-1
// FR-009 AC1
func TestFixedClock_NowAndAdvance(t *testing.T) {
	noPanic(t, func() {
		c := testkit.FixedClock(testkit.T0)
		want0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		if got := c.Now(); !got.Equal(want0) {
			t.Fatalf("Now() before Advance = %v, want %v", got, want0)
		}
		if got := c.Now(); !got.Equal(want0) {
			t.Fatalf("Now() changed without Advance: %v, want %v", got, want0)
		}
		c.Advance(90 * time.Second)
		want1 := time.Date(2026, 12, 1, 0, 1, 30, 0, time.UTC)
		if got := c.Now(); !got.Equal(want1) {
			t.Fatalf("Now() after Advance(90s) = %v, want %v", got, want1)
		}
		set := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
		c.Set(set)
		if got := c.Now(); !got.Equal(set) {
			t.Fatalf("Now() after Set = %v, want %v", got, set)
		}
	})
}

// T-01-01-2
// FR-009 AC1
func TestFixedClock_TimerFiresOnAdvance(t *testing.T) {
	t.Run("before-deadline", func(t *testing.T) {
		noPanic(t, func() {
			c := testkit.FixedClock(testkit.T0)
			tm := c.NewTimer(10 * time.Second)
			c.Advance(9 * time.Second)
			select {
			case v := <-tm.C():
				t.Fatalf("timer fired at 9s with value %v", v)
			default:
			}
		})
	})
	t.Run("at-deadline", func(t *testing.T) {
		noPanic(t, func() {
			c := testkit.FixedClock(testkit.T0)
			tm := c.NewTimer(10 * time.Second)
			c.Advance(9 * time.Second)
			c.Advance(1 * time.Second)
			want := time.Date(2026, 12, 1, 0, 0, 10, 0, time.UTC)
			select {
			case v := <-tm.C():
				if !v.Equal(want) {
					t.Fatalf("timer delivered %v, want %v", v, want)
				}
			default:
				t.Fatal("timer did not fire at its deadline")
			}
			c.Advance(time.Hour)
			select {
			case v := <-tm.C():
				t.Fatalf("timer fired a second time with value %v", v)
			default:
			}
		})
	})
	t.Run("stopped", func(t *testing.T) {
		noPanic(t, func() {
			c := testkit.FixedClock(testkit.T0)
			tm := c.NewTimer(10 * time.Second)
			if !tm.Stop() {
				t.Fatal("Stop() on a pending timer returned false, want true")
			}
			c.Advance(time.Minute)
			select {
			case v := <-tm.C():
				t.Fatalf("stopped timer fired with value %v", v)
			default:
			}
		})
	})
}

// T-01-01-3
// FR-009 AC1
func TestFixedClock_SleepAdvanceAndCancel(t *testing.T) {
	// guard is a real-time upper bound so a broken Sleep fails instead of hanging.
	const guard = time.Second

	t.Run("advanced", func(t *testing.T) {
		noPanic(t, func() {
			c := testkit.FixedClock(testkit.T0)
			done := make(chan error, 1)
			go func() { done <- c.Sleep(context.Background(), 5*time.Second) }()
			// Advance until Sleep returns. Sleep registers its deadline from Now() when it
			// starts, so advancing more than d in total always releases it, whatever the
			// goroutine scheduling order is.
			deadline := time.After(guard)
			for {
				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("Sleep returned %v after the clock advanced, want nil", err)
					}
					return
				case <-deadline:
					t.Fatal("Sleep did not return after the clock advanced 5s")
				default:
					c.Advance(5 * time.Second)
				}
			}
		})
	})
	t.Run("cancelled", func(t *testing.T) {
		noPanic(t, func() {
			c := testkit.FixedClock(testkit.T0)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- c.Sleep(ctx, 5*time.Second) }()
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Sleep returned %v, want context.Canceled", err)
				}
			case <-time.After(guard):
				t.Fatal("Sleep did not return after the context was cancelled")
			}
			if got := c.Now(); !got.Equal(testkit.T0) {
				t.Fatalf("clock moved to %v during a cancelled Sleep, want %v", got, testkit.T0)
			}
		})
	})
}
