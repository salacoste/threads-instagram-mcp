// Package dmwindow evaluates Instagram Direct Messaging reply windows (STORY-20-03, NFR-COMP-4).
// It is intentionally pure and imports only the standard library time package.
package dmwindow

import "time"

const (
	// StandardDuration is Meta's standard 24-hour customer-initiated reply window.
	StandardDuration = 24 * time.Hour
	// HumanAgentDuration is Meta's 7-day HUMAN_AGENT reply window.
	HumanAgentDuration = 7 * 24 * time.Hour
)

// Window describes the open/closed state and closing timestamps of Instagram DM reply windows.
type Window struct {
	StandardOpen       bool
	HumanAgentOpen     bool
	StandardClosesAt   time.Time
	HumanAgentClosesAt time.Time
	HasUserMessage     bool
}

// Evaluate computes the standard (24h) and HUMAN_AGENT (7d) reply windows at now given the
// timestamp of the last inbound user message. A zero lastUserMsg means no user message exists
// and returns both windows closed with HasUserMessage false.
//
// Boundaries are strict: StandardOpen is true iff now < lastUserMsg + 24h; HumanAgentOpen is
// true iff now < lastUserMsg + 7*24h.
func Evaluate(lastUserMsg time.Time, now time.Time) Window {
	if lastUserMsg.IsZero() {
		return Window{}
	}
	lastUTC := lastUserMsg.UTC()
	nowUTC := now.UTC()
	stdCloses := lastUTC.Add(StandardDuration)
	haCloses := lastUTC.Add(HumanAgentDuration)
	return Window{
		StandardOpen:       nowUTC.Before(stdCloses),
		HumanAgentOpen:     nowUTC.Before(haCloses),
		StandardClosesAt:   stdCloses,
		HumanAgentClosesAt: haCloses,
		HasUserMessage:     true,
	}
}
