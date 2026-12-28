package instagram_test

import (
	"slices"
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
