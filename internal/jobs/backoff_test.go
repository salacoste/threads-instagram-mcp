package jobs_test

import (
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

// T-14-01-14
// FR-094 AC2
func TestBackoff_Schedule(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 0, want: 30 * time.Second},
		{attempt: 1, want: 30 * time.Second},
		{attempt: 2, want: 60 * time.Second},
		{attempt: 3, want: 120 * time.Second},
		{attempt: 4, want: 240 * time.Second},
		{attempt: 5, want: 480 * time.Second},
		{attempt: 6, want: 15 * time.Minute},
		{attempt: 10, want: 15 * time.Minute},
		{attempt: 100, want: 15 * time.Minute},
	}

	for _, tc := range cases {
		if got := jobs.Backoff(tc.attempt); got != tc.want {
			t.Errorf("Backoff(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}
