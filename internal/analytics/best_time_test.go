package analytics_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestComputeBestTimes_TimezonesAndInvalidTZ(t *testing.T) {
	// 2026-01-05 is a Monday. 14:00 UTC is:
	// - America/New_York (EST, UTC-5): Monday 09:00
	// - Asia/Tokyo (JST, UTC+9): Monday 23:00
	baseUTC := time.Date(2026, 1, 5, 14, 0, 0, 0, time.UTC)
	posts := []analytics.MediaMetric{
		{ID: "p1", Timestamp: baseUTC, Views: 1000, TotalInteractions: 100},
		{ID: "p2", Timestamp: baseUTC.Add(7 * 24 * time.Hour), Views: 1000, TotalInteractions: 120},
	}

	cases := []struct {
		tz          string
		wantWeekday string
		wantHour    int
	}{
		{tz: "", wantWeekday: "Monday", wantHour: 14},
		{tz: "America/New_York", wantWeekday: "Monday", wantHour: 9},
		{tz: "Asia/Tokyo", wantWeekday: "Monday", wantHour: 23},
	}

	for _, tc := range cases {
		t.Run("tz="+tc.tz, func(t *testing.T) {
			rep, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
				Posts:    posts,
				Timezone: tc.tz,
			})
			if err != nil {
				t.Fatalf("ComputeBestTimes(%q) = %v", tc.tz, err)
			}
			if len(rep.Slots) != 1 {
				t.Fatalf("slots len = %d, want 1", len(rep.Slots))
			}
			got := rep.Slots[0]
			if got.Weekday != tc.wantWeekday || got.Hour != tc.wantHour {
				t.Fatalf("slot = %s %02d:00, want %s %02d:00", got.Weekday, got.Hour, tc.wantWeekday, tc.wantHour)
			}
			if got.SampleSize != 2 || got.Confidence != analytics.ConfidenceLow {
				t.Fatalf("sample_size=%d confidence=%q, want 2 / low", got.SampleSize, got.Confidence)
			}
		})
	}

	// Invalid IANA timezone must return errs.CodeInvalidArgument on field "timezone".
	_, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:    posts,
		Timezone: "Mars/Olympus_Mons",
	})
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("invalid tz err = %v, want invalid_argument", err)
	}
	if f, _ := e.Details["field"].(string); f != "timezone" {
		t.Fatalf("invalid tz details.field = %q, want timezone", f)
	}
}

func TestComputeBestTimes_OnlineFollowersBlendAndConfidence(t *testing.T) {
	// Slot A: Tuesday 10:00 UTC -> 30 posts (high confidence), avg engagement 8%, low online followers (100).
	// Slot B: Wednesday 18:00 UTC -> 12 posts (medium confidence), avg engagement 7.5%, peak online followers (1000).
	// Slot C: Thursday 03:00 UTC -> 3 posts (low confidence), avg engagement 5%, low online followers (50).
	tue := time.Date(2026, 1, 6, 10, 0, 0, 0, time.UTC)
	wed := time.Date(2026, 1, 7, 18, 0, 0, 0, time.UTC)
	thu := time.Date(2026, 1, 8, 3, 0, 0, 0, time.UTC)

	var posts []analytics.MediaMetric
	for i := 0; i < 30; i++ {
		posts = append(posts, analytics.MediaMetric{
			ID:                fmt.Sprintf("tue_%d", i),
			Timestamp:         tue.AddDate(0, 0, -7*i),
			Views:             1000,
			TotalInteractions: 80, // 8.0%
		})
	}
	for i := 0; i < 12; i++ {
		posts = append(posts, analytics.MediaMetric{
			ID:                fmt.Sprintf("wed_%d", i),
			Timestamp:         wed.AddDate(0, 0, -7*i),
			Views:             1000,
			TotalInteractions: 75, // 7.5%
		})
	}
	for i := 0; i < 3; i++ {
		posts = append(posts, analytics.MediaMetric{
			ID:                fmt.Sprintf("thu_%d", i),
			Timestamp:         thu.AddDate(0, 0, -7*i),
			Views:             1000,
			TotalInteractions: 50, // 5.0%
		})
	}

	// Without online_followers: Tuesday 10:00 wins (0.08 > 0.075).
	repNoOnline, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:    posts,
		Timezone: "UTC",
	})
	if err != nil {
		t.Fatalf("ComputeBestTimes(no online) = %v", err)
	}
	if repNoOnline.UsedOnlineFollowers {
		t.Fatalf("UsedOnlineFollowers = true, want false")
	}
	if repNoOnline.Slots[0].Weekday != "Tuesday" || repNoOnline.Slots[0].Confidence != analytics.ConfidenceHigh {
		t.Fatalf("top slot without online = %+v, want Tuesday high", repNoOnline.Slots[0])
	}
	if repNoOnline.Slots[1].Confidence != analytics.ConfidenceMedium || repNoOnline.Slots[2].Confidence != analytics.ConfidenceLow {
		t.Fatalf("confidences = %q, %q, want medium, low", repNoOnline.Slots[1].Confidence, repNoOnline.Slots[2].Confidence)
	}

	// With online_followers peaking strongly at hour 18: Wednesday 18:00 overtakes Tuesday 10:00!
	// Wed: 0.7*(7.5/8.0) + 0.3*(1000/1000) = 0.65625 + 0.3 = 0.95625
	// Tue: 0.7*(8.0/8.0) + 0.3*(100/1000)  = 0.70000 + 0.03 = 0.73000
	repBlend, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:    posts,
		Timezone: "UTC",
		OnlineFollowers: map[int]int{
			10: 100,
			18: 1000,
			3:  50,
		},
	})
	if err != nil {
		t.Fatalf("ComputeBestTimes(blended) = %v", err)
	}
	if !repBlend.UsedOnlineFollowers {
		t.Fatalf("UsedOnlineFollowers = false, want true")
	}
	if repBlend.Slots[0].Weekday != "Wednesday" || repBlend.Slots[0].Hour != 18 {
		t.Fatalf("top blended slot = %+v, want Wednesday 18:00", repBlend.Slots[0])
	}
}
