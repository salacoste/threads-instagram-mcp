// Package testkit holds deterministic test doubles (frozen lane).
// It must never be imported by production code (architecture section 5, rule 5).
package testkit

import (
	"context"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
)

// T0 is the fixed start of virtual time in tests: 2026-12-01T00:00:00Z.
var T0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// Clock is a manually advanced clock.Clock. It is safe for concurrent use.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers map[*fakeTimer]struct{} // pending timers
}

var _ clock.Clock = (*Clock)(nil)

// FixedClock returns a Clock that starts at t0 and moves only on Advance or Set.
func FixedClock(t0 time.Time) *Clock {
	return &Clock{now: t0, timers: make(map[*fakeTimer]struct{})}
}

// Now returns the current virtual time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// NewTimer returns a timer that fires once the clock reaches Now()+d. A timer with d <= 0 fires at once.
func (c *Clock) NewTimer(d time.Duration) clock.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, deadline: c.now.Add(d), ch: make(chan time.Time, 1)}
	if d <= 0 {
		t.ch <- c.now
		return t
	}
	c.timers[t] = struct{}{}
	return t
}

// Sleep blocks until the clock has advanced by d from the moment Sleep was called, or until ctx ends.
// It never waits on real time.
func (c *Clock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := c.NewTimer(d)
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	}
}

// Advance moves the clock forward by d and fires due timers. A negative d is ignored.
func (c *Clock) Advance(d time.Duration) {
	if d < 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	c.fireDueLocked()
}

// Set moves the clock to t and fires the timers that are due at t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
	c.fireDueLocked()
}

// fireDueLocked delivers the current time to every pending timer whose deadline has been reached.
// Each channel has a buffer of one and a timer fires at most once, so the send never blocks.
func (c *Clock) fireDueLocked() {
	for t := range c.timers {
		if !t.deadline.After(c.now) {
			delete(c.timers, t)
			t.ch <- c.now
		}
	}
}

// fakeTimer is the clock.Timer returned by Clock.NewTimer.
type fakeTimer struct {
	c        *Clock
	deadline time.Time
	ch       chan time.Time
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

// Stop prevents the timer from firing. It reports whether the timer was still pending.
func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	if _, pending := t.c.timers[t]; !pending {
		return false
	}
	delete(t.c.timers, t)
	return true
}
