package instagram_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

// T-17-04-1
// FR-114 AC1
func TestInsightsRequest_ValidateMetricsAndRange(t *testing.T) {
	now := time.Date(2026, 11, 30, 14, 30, 0, 0, time.UTC)

	t.Run("media-defaults", func(t *testing.T) {
		got, err := (instagram.InsightsRequest{MediaID: "igm_1"}).Validate(now)
		if err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !slices.Equal(got.Metrics, instagram.DefaultMediaMetrics) {
			t.Errorf("metrics = %v, want %v", got.Metrics, instagram.DefaultMediaMetrics)
		}
	})

	t.Run("account-defaults", func(t *testing.T) {
		got, err := (instagram.InsightsRequest{}).Validate(now)
		if err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if !slices.Equal(got.Metrics, instagram.DefaultAccountMetrics) {
			t.Errorf("metrics = %v, want %v", got.Metrics, instagram.DefaultAccountMetrics)
		}
		wantSince := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
		wantUntil := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
		if !got.Since.Equal(wantSince) || !got.Until.Equal(wantUntil) {
			t.Errorf("range = %v..%v, want %v..%v", got.Since, got.Until, wantSince, wantUntil)
		}
	})

	t.Run("impressions-retired", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{MediaID: "igm_1", Metrics: []string{"impressions"}}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if e.Details["field"] != "metrics" {
			t.Errorf("details.field = %v, want metrics", e.Details["field"])
		}
	})

	t.Run("unknown-metric", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{Metrics: []string{"not_a_real_metric"}}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if e.Details["field"] != "metrics" {
			t.Errorf("details.field = %v, want metrics", e.Details["field"])
		}
	})

	t.Run("range-30-ok", func(t *testing.T) {
		since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		until := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
		got, err := (instagram.InsightsRequest{Since: since, Until: until}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(30 days): %v", err)
		}
		if !got.Since.Equal(since) || !got.Until.Equal(until) {
			t.Errorf("range = %v..%v, want %v..%v", got.Since, got.Until, since, until)
		}
	})

	t.Run("range-31-too-long", func(t *testing.T) {
		since := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
		until := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
		_, err := (instagram.InsightsRequest{Since: since, Until: until}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if e.Details["field"] != "since" {
			t.Errorf("details.field = %v, want since", e.Details["field"])
		}
	})

	t.Run("since-after-until", func(t *testing.T) {
		since := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
		until := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
		_, err := (instagram.InsightsRequest{Since: since, Until: until}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if e.Details["field"] != "since" {
			t.Errorf("details.field = %v, want since", e.Details["field"])
		}
	})
}

// FR-219 / STORY-24-04
func TestInsightsRequest_V22MetricsRetiredAndCompatibility(t *testing.T) {
	now := time.Date(2026, 11, 30, 14, 30, 0, 0, time.UTC)

	t.Run("all-retired-metrics-named-replacement", func(t *testing.T) {
		for _, retired := range []string{"impressions", "plays", "video_views", "profile_views"} {
			_, err := (instagram.InsightsRequest{
				MediaID: "igm_1",
				Metrics: []string{retired},
			}).Validate(now)
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeInvalidArgument {
				t.Fatalf("retired %q: err = %v, want invalid_argument", retired, err)
			}
			if e.Details["replacement"] != "views" {
				t.Errorf("retired %q: details.replacement = %v, want views", retired, e.Details["replacement"])
			}
			if !strings.Contains(e.Hint, "views") {
				t.Errorf("retired %q: hint = %q, want to mention views", retired, e.Hint)
			}
		}
	})

	t.Run("v22-media-metrics-allowed", func(t *testing.T) {
		metrics := []string{
			"reach", "likes", "comments", "shares", "saved", "views", "total_interactions",
			"ig_reels_avg_watch_time", "ig_reels_video_view_total_time", "reels_skip_rate",
			"reposts", "profile_activity", "navigation", "follows", "profile_visits", "replies",
		}
		got, err := (instagram.InsightsRequest{
			MediaID: "igm_reel_1",
			Metrics: metrics,
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(v22 media): %v", err)
		}
		if !slices.Equal(got.Metrics, metrics) {
			t.Errorf("metrics = %v, want %v", got.Metrics, metrics)
		}
	})

	t.Run("v22-account-metrics-allowed", func(t *testing.T) {
		metrics := []string{
			"reach", "views", "accounts_engaged", "total_interactions", "follower_count",
			"likes", "comments", "shares", "saves", "replies", "reposts", "profile_links_taps",
			"follower_demographics", "engaged_audience_demographics", "reached_audience_demographics",
			"online_followers",
		}
		got, err := (instagram.InsightsRequest{
			Metrics: metrics,
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(v22 account): %v", err)
		}
		if !slices.Equal(got.Metrics, metrics) {
			t.Errorf("metrics = %v, want %v", got.Metrics, metrics)
		}
	})

	t.Run("demographics-auto-total-value-and-lifetime", func(t *testing.T) {
		got, err := (instagram.InsightsRequest{
			Metrics:   []string{"follower_demographics"},
			Timeframe: "last_30_days",
			Breakdown: "age",
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(demographics): %v", err)
		}
		if got.MetricType != "total_value" {
			t.Errorf("metric_type = %q, want total_value", got.MetricType)
		}
		if got.Period != "lifetime" {
			t.Errorf("period = %q, want lifetime", got.Period)
		}
		if !got.Since.IsZero() || !got.Until.IsZero() {
			t.Errorf("since/until = %v/%v, want zero for demographics", got.Since, got.Until)
		}
	})

	t.Run("online-followers-auto-lifetime-and-total-value", func(t *testing.T) {
		got, err := (instagram.InsightsRequest{
			Metrics: []string{"online_followers"},
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(online_followers): %v", err)
		}
		if got.Period != "lifetime" {
			t.Errorf("period = %q, want lifetime", got.Period)
		}
		if got.MetricType != "total_value" {
			t.Errorf("metric_type = %q, want total_value", got.MetricType)
		}
		if !got.Since.IsZero() || !got.Until.IsZero() {
			t.Errorf("since/until = %v/%v, want zero for online_followers", got.Since, got.Until)
		}
	})

	t.Run("total-value-only-account-metrics-auto-select", func(t *testing.T) {
		got, err := (instagram.InsightsRequest{
			Metrics: []string{"views", "profile_links_taps"},
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate(total-value-only): %v", err)
		}
		if got.MetricType != "total_value" {
			t.Errorf("metric_type = %q, want total_value", got.MetricType)
		}
		if got.Period != "day" {
			t.Errorf("period = %q, want day", got.Period)
		}
	})

	t.Run("demographics-rejects-since-until", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{
			Metrics: []string{"follower_demographics"},
			Since:   time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Until:   time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
		}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
		if !strings.Contains(strings.ToLower(e.Error()), "timeframe") {
			t.Errorf("err = %q, want actionable mention of timeframe", e.Error())
		}
	})

	t.Run("demographics-rejects-time-series", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{
			Metrics:    []string{"engaged_audience_demographics"},
			MetricType: "time_series",
		}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("breakdown-rejects-time-series", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{
			Metrics:    []string{"views"},
			MetricType: "time_series",
			Breakdown:  "media_product_type",
		}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("media-rejects-timeframe", func(t *testing.T) {
		_, err := (instagram.InsightsRequest{
			MediaID:   "igm_1",
			Metrics:   []string{"reach"},
			Timeframe: "last_30_days",
		}).Validate(now)
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeInvalidArgument {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})

	t.Run("invalid-optional-params", func(t *testing.T) {
		cases := []struct {
			name string
			req  instagram.InsightsRequest
		}{
			{"bad-metric-type", instagram.InsightsRequest{MetricType: "bogus"}},
			{"bad-breakdown", instagram.InsightsRequest{Breakdown: "bogus"}},
			{"bad-timeframe", instagram.InsightsRequest{Timeframe: "last_7_days"}},
			{"bad-period", instagram.InsightsRequest{Period: "year"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := tc.req.Validate(now)
				e, ok := errs.As(err)
				if !ok || e.Code != errs.CodeInvalidArgument {
					t.Fatalf("err = %v, want invalid_argument", err)
				}
			})
		}
	})
}

func TestDecodeInsights_V22ShapesAndBackwardCompat(t *testing.T) {
	t.Run("reels-media-fixture", func(t *testing.T) {
		ins, err := instagram.DecodeInsights(loadFixtureBody(t, "insights_reels_media.json"), "media")
		if err != nil {
			t.Fatalf("DecodeInsights: %v", err)
		}
		if len(ins.Values) != 3 {
			t.Fatalf("len(values) = %d, want 3", len(ins.Values))
		}
		if ins.Values[0].Metric != "ig_reels_avg_watch_time" || *ins.Values[0].Value != 14250 {
			t.Errorf("values[0] = %+v, want ig_reels_avg_watch_time=14250", ins.Values[0])
		}
		if ins.Values[2].Metric != "reels_skip_rate" || *ins.Values[2].Value != 28 {
			t.Errorf("values[2] = %+v, want reels_skip_rate=28", ins.Values[2])
		}
		// Ensure v1.0.3 JSON shape omits warnings and breakdown_values when empty.
		raw, err := json.Marshal(ins)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if strings.Contains(string(raw), `"warnings"`) || strings.Contains(string(raw), `"breakdown_values"`) {
			t.Errorf("unexpected extra keys in backward-compat JSON: %s", raw)
		}
	})

	t.Run("account-total-value-breakdown-fixture", func(t *testing.T) {
		ins, err := instagram.DecodeInsights(loadFixtureBody(t, "insights_account_total_value.json"), "account")
		if err != nil {
			t.Fatalf("DecodeInsights: %v", err)
		}
		if len(ins.Values) != 2 {
			t.Fatalf("len(values) = %d, want 2", len(ins.Values))
		}
		views := ins.Values[0]
		if views.Value == nil || *views.Value != 4520 {
			t.Fatalf("views.Value = %v, want 4520", views.Value)
		}
		if len(views.BreakdownValues) != 2 {
			t.Fatalf("len(breakdown_values) = %d, want 2", len(views.BreakdownValues))
		}
		if views.BreakdownValues[0].Keys["media_product_type"] != "REELS" || views.BreakdownValues[0].Value != 3200 {
			t.Errorf("breakdown[0] = %+v, want REELS=3200", views.BreakdownValues[0])
		}
	})

	t.Run("account-demographics-fixture", func(t *testing.T) {
		ins, err := instagram.DecodeInsights(loadFixtureBody(t, "insights_account_demographics.json"), "account")
		if err != nil {
			t.Fatalf("DecodeInsights: %v", err)
		}
		if len(ins.Values) != 1 || len(ins.Values[0].BreakdownValues) != 3 {
			t.Fatalf("decoded demographics = %+v, want 1 metric with 3 buckets", ins.Values)
		}
		b0 := ins.Values[0].BreakdownValues[0]
		if b0.Keys["age"] != "25-34" || b0.Keys["gender"] != "F" || b0.Value != 420 {
			t.Errorf("bucket[0] = %+v, want 25-34/F=420", b0)
		}
	})

	t.Run("online-followers-fixture", func(t *testing.T) {
		ins, err := instagram.DecodeInsights(loadFixtureBody(t, "insights_account_online_followers.json"), "account")
		if err != nil {
			t.Fatalf("DecodeInsights: %v", err)
		}
		if len(ins.Values) != 1 || len(ins.Values[0].BreakdownValues) != 3 {
			t.Fatalf("decoded online_followers = %+v, want 1 metric with 3 hourly buckets", ins.Values)
		}
		if ins.Values[0].BreakdownValues[0].Key != "0" || ins.Values[0].BreakdownValues[0].Value != 42 {
			t.Errorf("bucket[0] = %+v, want 0=42", ins.Values[0].BreakdownValues[0])
		}
	})
}
