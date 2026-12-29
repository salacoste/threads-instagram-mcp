package transcode

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	progressThrottleInterval = 500 * time.Millisecond
	progressMinPctDelta      = 2.0
)

type progressTracker struct {
	ctx       context.Context
	totalDur  time.Duration
	onProg    ProgressFunc
	now       func() time.Time
	lastEmit  time.Time
	lastPct   float64
	outTimeUS int64
	speed     string
	emitted   bool
}

func newProgressTracker(ctx context.Context, totalDur time.Duration, onProg ProgressFunc, now func() time.Time) *progressTracker {
	if now == nil {
		now = time.Now
	}
	return &progressTracker{
		ctx:      ctx,
		totalDur: totalDur,
		onProg:   onProg,
		now:      now,
		lastPct:  -1,
	}
}

func (p *progressTracker) EmitPhase(pct, total float64, msg string) {
	if p.onProg == nil {
		return
	}
	p.lastEmit = p.now()
	if total > 0 {
		p.lastPct = pct
	}
	p.emitted = true
	p.onProg(p.ctx, pct, total, msg)
}

func (p *progressTracker) HandleLine(line string) {
	if p.onProg == nil {
		return
	}
	k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
	if !ok {
		return
	}
	switch k {
	case "out_time_us", "out_time_ms":
		// Note: ffmpeg writes microseconds for out_time_us (and historically also out_time_ms).
		if us, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && us >= 0 {
			p.outTimeUS = us
		}
	case "speed":
		p.speed = strings.TrimSpace(v)
	case "progress":
		state := strings.TrimSpace(v)
		switch state {
		case "continue":
			p.maybeEmitContinue()
		case "end":
			if p.totalDur > 0 {
				p.EmitPhase(100, 100, "transcoding complete")
			} else {
				sec := float64(p.outTimeUS) / 1e6
				p.EmitPhase(sec, 0, "transcoding complete")
			}
		}
	}
}

func (p *progressTracker) maybeEmitContinue() {
	now := p.now()
	if p.totalDur > 0 {
		pct := (float64(p.outTimeUS) / float64(p.totalDur.Microseconds())) * 100.0
		pct = math.Max(0, math.Min(99.9, pct))
		if p.emitted && pct < p.lastPct {
			pct = p.lastPct
		}
		if p.emitted && now.Sub(p.lastEmit) < progressThrottleInterval && (pct-p.lastPct) < progressMinPctDelta {
			return
		}
		msg := fmt.Sprintf("transcoding %.1f%%", pct)
		if p.speed != "" && p.speed != "N/A" {
			msg = fmt.Sprintf("transcoding %.1f%% (%s)", pct, p.speed)
		}
		p.lastEmit = now
		p.lastPct = pct
		p.emitted = true
		p.onProg(p.ctx, math.Round(pct*10)/10, 100, msg)
		return
	}

	// Indeterminate duration fallback.
	if p.emitted && now.Sub(p.lastEmit) < progressThrottleInterval {
		return
	}
	sec := float64(p.outTimeUS) / 1e6
	p.lastEmit = now
	p.emitted = true
	p.onProg(p.ctx, math.Round(sec*10)/10, 0, fmt.Sprintf("transcoding %.1fs", sec))
}
