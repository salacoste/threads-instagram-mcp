package tools_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestParseIGInsightsArgs(t *testing.T) {
	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)

	t.Run("v103-backward-compat-empty-account", func(t *testing.T) {
		got, err := tools.ParseIGInsightsArgs(json.RawMessage(`{}`), now)
		if err != nil {
			t.Fatalf("ParseIGInsightsArgs({}): %v", err)
		}
		if got.Account != "" {
			t.Errorf("account = %q, want empty", got.Account)
		}
		if !slices.Equal(got.Request.Metrics, instagram.DefaultAccountMetrics) {
			t.Errorf("metrics = %v, want %v", got.Request.Metrics, instagram.DefaultAccountMetrics)
		}
		if got.Request.Period != "day" {
			t.Errorf("period = %q, want day", got.Request.Period)
		}
	})

	t.Run("v103-media-with-account", func(t *testing.T) {
		got, err := tools.ParseIGInsightsArgs(json.RawMessage(`{
			"account": "brand",
			"media_id": "igm_1",
			"metrics": ["reach", "ig_reels_avg_watch_time", "reels_skip_rate", "reposts"]
		}`), now)
		if err != nil {
			t.Fatalf("ParseIGInsightsArgs(media): %v", err)
		}
		if got.Account != "brand" || got.Request.MediaID != "igm_1" {
			t.Errorf("got = %+v", got)
		}
		if len(got.Request.Metrics) != 4 {
			t.Errorf("len(metrics) = %d, want 4", len(got.Request.Metrics))
		}
	})

	t.Run("v103-account-dates-rfc3339-and-ymd", func(t *testing.T) {
		got, err := tools.ParseIGInsightsArgs(json.RawMessage(`{
			"since": "2026-11-24",
			"until": "2026-11-30T10:00:00Z"
		}`), now)
		if err != nil {
			t.Fatalf("ParseIGInsightsArgs(dates): %v", err)
		}
		if got.Request.Since.Format("2006-01-02") != "2026-11-24" || got.Request.Until.Format("2006-01-02") != "2026-11-30" {
			t.Errorf("range = %v..%v", got.Request.Since, got.Request.Until)
		}
	})

	t.Run("demographics-with-timeframe-and-breakdown", func(t *testing.T) {
		for _, tf := range []string{"this_month", "this_week", "last_14_days", "last_30_days", "last_90_days", "prev_month"} {
			raw := json.RawMessage(`{"metrics":["follower_demographics"],"timeframe":"` + tf + `","breakdown":"age"}`)
			got, err := tools.ParseIGInsightsArgs(raw, now)
			if err != nil {
				t.Fatalf("timeframe %q: %v", tf, err)
			}
			if got.Request.MetricType != "total_value" || got.Request.Period != "lifetime" {
				t.Errorf("timeframe %q: metric_type=%q period=%q, want total_value/lifetime", tf, got.Request.MetricType, got.Request.Period)
			}
		}
	})

	t.Run("all-breakdowns-and-periods-accepted", func(t *testing.T) {
		for _, bd := range []string{"age", "gender", "country", "city", "media_product_type", "follow_type", "contact_button_type"} {
			raw := json.RawMessage(`{"metrics":["views"],"breakdown":"` + bd + `","metric_type":"total_value"}`)
			got, err := tools.ParseIGInsightsArgs(raw, now)
			if err != nil {
				t.Fatalf("breakdown %q: %v", bd, err)
			}
			if got.Request.Breakdown != bd {
				t.Errorf("breakdown = %q, want %q", got.Request.Breakdown, bd)
			}
		}
		for _, p := range []string{"day", "week", "days_28", "month"} {
			raw := json.RawMessage(`{"metrics":["reach"],"period":"` + p + `"}`)
			got, err := tools.ParseIGInsightsArgs(raw, now)
			if err != nil {
				t.Fatalf("period %q: %v", p, err)
			}
			if got.Request.Period != p {
				t.Errorf("period = %q, want %q", got.Request.Period, p)
			}
		}
	})

	t.Run("rejects-retired-metrics-and-invalid-fields", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
			wantSub string
		}{
			{"retired-plays", `{"media_id":"igm_1","metrics":["plays"]}`, "views"},
			{"retired-video-views", `{"media_id":"igm_1","metrics":["video_views"]}`, "views"},
			{"retired-profile-views", `{"metrics":["profile_views"]}`, "views"},
			{"invalid-metric-type", `{"metric_type":"invalid"}`, "metric_type"},
			{"invalid-breakdown", `{"breakdown":"device"}`, "breakdown"},
			{"invalid-timeframe", `{"timeframe":"yesterday"}`, "timeframe"},
			{"invalid-period", `{"period":"quarter"}`, "period"},
			{"demographics-with-since", `{"metrics":["follower_demographics"],"since":"2026-11-01"}`, "timeframe"},
			{"bad-since-format", `{"since":"11/01/2026"}`, "YYYY-MM-DD"},
			{"unknown-field", `{"bogus_param":true}`, "unknown field"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := tools.ParseIGInsightsArgs(json.RawMessage(tc.payload), now)
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want invalid_argument", err)
				}
				if !strings.Contains(strings.ToLower(e.Error()), strings.ToLower(tc.wantSub)) {
					t.Errorf("err = %q, want substring %q", e.Error(), tc.wantSub)
				}
			})
		}
	})
}
