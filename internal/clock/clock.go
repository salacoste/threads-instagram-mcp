// Package clock is the time seam (architecture section 6).
package clock

import (
	"context"
	"time"
)

// Clock abstracts time so tests can control it.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
	Sleep(ctx context.Context, d time.Duration) error
}

// Timer is the clock-owned counterpart of time.Timer.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

// Real is the real-time Clock.
type Real struct{}

var _ Clock = Real{}

type realTimer struct {
	t *time.Timer
}

func (r realTimer) C() <-chan time.Time { return r.t.C }
func (r realTimer) Stop() bool          { return r.t.Stop() }

// Now returns the current wall-clock time.
func (Real) Now() time.Time { return time.Now() }

// NewTimer returns a Timer that fires after duration d.
func (Real) NewTimer(d time.Duration) Timer { return realTimer{t: time.NewTimer(d)} }

// Sleep waits for duration d or until ctx is cancelled.
func (Real) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
