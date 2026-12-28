package dmwindow_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
)

// T-20-03-5
// FR-123 AC2
// NFR-COMP-4
func TestDMWindow_EvaluateBoundaries(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	wantStdClose := t0.Add(24 * time.Hour)
	wantHAClose := t0.Add(7 * 24 * time.Hour)

	cases := []struct {
		name         string
		lastUserMsg  time.Time
		now          time.Time
		wantStdOpen  bool
		wantHAOpen   bool
		wantHasMsg   bool
		wantStdClose time.Time
		wantHAClose  time.Time
	}{
		{
			name:         "T0+23h59m",
			lastUserMsg:  t0,
			now:          t0.Add(23*time.Hour + 59*time.Minute),
			wantStdOpen:  true,
			wantHAOpen:   true,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "T0+24h_exact_boundary_closed",
			lastUserMsg:  t0,
			now:          t0.Add(24 * time.Hour),
			wantStdOpen:  false,
			wantHAOpen:   true,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "T0+24h01m",
			lastUserMsg:  t0,
			now:          t0.Add(24*time.Hour + time.Minute),
			wantStdOpen:  false,
			wantHAOpen:   true,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "T0+6d23h",
			lastUserMsg:  t0,
			now:          t0.Add(6*24*time.Hour + 23*time.Hour),
			wantStdOpen:  false,
			wantHAOpen:   true,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "T0+7d_exact_boundary_closed",
			lastUserMsg:  t0,
			now:          t0.Add(7 * 24 * time.Hour),
			wantStdOpen:  false,
			wantHAOpen:   false,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "T0+7d01m",
			lastUserMsg:  t0,
			now:          t0.Add(7*24*time.Hour + time.Minute),
			wantStdOpen:  false,
			wantHAOpen:   false,
			wantHasMsg:   true,
			wantStdClose: wantStdClose,
			wantHAClose:  wantHAClose,
		},
		{
			name:         "no_user_message",
			lastUserMsg:  time.Time{},
			now:          t0,
			wantStdOpen:  false,
			wantHAOpen:   false,
			wantHasMsg:   false,
			wantStdClose: time.Time{},
			wantHAClose:  time.Time{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := dmwindow.Evaluate(tc.lastUserMsg, tc.now)
			if got.StandardOpen != tc.wantStdOpen {
				t.Errorf("StandardOpen = %v, want %v", got.StandardOpen, tc.wantStdOpen)
			}
			if got.HumanAgentOpen != tc.wantHAOpen {
				t.Errorf("HumanAgentOpen = %v, want %v", got.HumanAgentOpen, tc.wantHAOpen)
			}
			if got.HasUserMessage != tc.wantHasMsg {
				t.Errorf("HasUserMessage = %v, want %v", got.HasUserMessage, tc.wantHasMsg)
			}
			if !got.StandardClosesAt.Equal(tc.wantStdClose) {
				t.Errorf("StandardClosesAt = %v, want %v", got.StandardClosesAt, tc.wantStdClose)
			}
			if !got.HumanAgentClosesAt.Equal(tc.wantHAClose) {
				t.Errorf("HumanAgentClosesAt = %v, want %v", got.HumanAgentClosesAt, tc.wantHAClose)
			}
		})
	}
}
