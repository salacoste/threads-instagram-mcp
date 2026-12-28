package instagram

import (
	"context"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	dmMaxSendsPerWindow = 2
	dmRateWindow        = 1 * time.Second
	dmMaxQueueWait      = 30 * time.Second
)

// DMRateLimiter enforces Meta's per-account Instagram DM send rate limit
// (at most 2 sends per 1-second sliding window per account) using the injected
// clock.Clock so tests under testing/synctest advance virtual time cleanly
// (STORY-20-05 AC6, NFR-COMP-4).
type DMRateLimiter struct {
	clk   clock.Clock
	mu    sync.Mutex
	slots map[string][]time.Time
}

// NewDMRateLimiter creates a DMRateLimiter driven by clk (defaulting to clock.Real{}).
func NewDMRateLimiter(clk clock.Clock) *DMRateLimiter {
	if clk == nil {
		clk = clock.Real{}
	}
	return &DMRateLimiter{
		clk:   clk,
		slots: make(map[string][]time.Time),
	}
}

// Wait reserves a send slot for accountKey, sleeping on the injected clock until
// fewer than 2 sends fall in the sliding 1-second window. If the required wait
// would exceed 30s, Wait returns errs.CodeUnavailable (retryable: true).
func (l *DMRateLimiter) Wait(ctx context.Context, accountKey string) error {
	if l == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	l.mu.Lock()
	now := l.clk.Now()
	prev := l.slots[accountKey]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.Add(dmRateWindow).After(now) {
			kept = append(kept, ts)
		}
	}

	var scheduled time.Time
	if len(kept) < dmMaxSendsPerWindow {
		scheduled = now
	} else {
		// With at most 2 sends in any [t, t+1s) window, the next send must occur
		// at or after the (len-2)th scheduled send + 1s.
		earliest := kept[len(kept)-dmMaxSendsPerWindow].Add(dmRateWindow)
		if earliest.After(now) {
			scheduled = earliest
		} else {
			scheduled = now
		}
	}

	wait := scheduled.Sub(now)
	if wait > dmMaxQueueWait {
		l.slots[accountKey] = kept
		l.mu.Unlock()
		return errs.New(
			errs.CodeUnavailable,
			"Instagram DM send rate-limit queue exceeded 30s",
			errs.WithDetails{
				"account": accountKey,
				"reason":  "dm_rate_queue_timeout",
			},
			errs.WithHint("Too many Instagram DM sends are queued for this account; retry in a few seconds."),
		)
	}

	l.slots[accountKey] = append(kept, scheduled)
	l.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	if err := l.clk.Sleep(ctx, wait); err != nil {
		return err
	}
	return nil
}
