package instagram_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-17-04-2
// FR-114 AC1
func TestFlow_GetInsights_MediaAndAccountDecode(t *testing.T) {
	ctx := context.Background()
	prof, ok := instagram.ProfileFor(domain.AuthUnified)
	if !ok {
		t.Fatal("missing AuthUnified profile")
	}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	t.Run("media-and-account-decode", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-business-with-comments")

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
			Clock:    testkit.FixedClock(now),
		})

		mediaIns, err := client.GetInsights(ctx, metafake.IGBusinessAccountID, instagram.InsightsRequest{
			MediaID: metafake.IGBusinessMediaID,
		})
		if err != nil {
			t.Fatalf("GetInsights(media): %v", err)
		}
		if mediaIns.Scope != "media" {
			t.Errorf("scope = %q, want media", mediaIns.Scope)
		}
		if len(mediaIns.Values) != len(instagram.DefaultMediaMetrics) {
			t.Fatalf("len(values) = %d, want %d", len(mediaIns.Values), len(instagram.DefaultMediaMetrics))
		}
		for _, m := range mediaIns.Values {
			if m.Value == nil {
				t.Errorf("metric %q has nil Value", m.Metric)
			}
			if len(m.Series) != 0 {
				t.Errorf("media metric %q unexpectedly has Series", m.Metric)
			}
		}

		since := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
		until := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
		acctIns, err := client.GetInsights(ctx, metafake.IGBusinessAccountID, instagram.InsightsRequest{
			Since: since,
			Until: until,
		})
		if err != nil {
			t.Fatalf("GetInsights(account): %v", err)
		}
		if acctIns.Scope != "account" {
			t.Errorf("scope = %q, want account", acctIns.Scope)
		}
		if len(acctIns.Values) != len(instagram.DefaultAccountMetrics) {
			t.Fatalf("len(values) = %d, want %d", len(acctIns.Values), len(instagram.DefaultAccountMetrics))
		}
		for _, m := range acctIns.Values {
			if m.Period != "day" {
				t.Errorf("metric %q period = %q, want day", m.Metric, m.Period)
			}
			if len(m.Series) != 7 {
				t.Errorf("metric %q series len = %d, want 7", m.Metric, len(m.Series))
			} else if m.Series[0].Date != "2026-11-24" || m.Series[6].Date != "2026-11-30" {
				t.Errorf("metric %q dates = %s..%s, want 2026-11-24..2026-11-30", m.Metric, m.Series[0].Date, m.Series[6].Date)
			}
		}
	})

	t.Run("missing-insights-scope", func(t *testing.T) {
		mf := metafake.New(t)
		mf.Seed("ig-business-no-insights-scope")

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     &http.Client{Transport: mf.RoundTripper()},
			Profile:  prof,
			Token:    metafake.IGUnifiedToken,
			IGUserID: metafake.IGBusinessAccountID,
			Clock:    testkit.FixedClock(now),
		})

		_, err := client.GetInsights(ctx, metafake.IGBusinessAccountID, instagram.InsightsRequest{
			MediaID: metafake.IGBusinessMediaID,
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeMissingScope {
			t.Fatalf("err = %v, want missing_scope", err)
		}
		if !strings.Contains(e.Hint, "instagram_manage_insights") {
			t.Errorf("hint = %q, want to name instagram_manage_insights", e.Hint)
		}
	})
}

// FR-219 / STORY-24-04
func TestPartitionInsightsRequest(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	t.Run("media-splits-reels-and-skips-reposts-on-ig-login", func(t *testing.T) {
		req, err := (instagram.InsightsRequest{
			MediaID: "igm_1",
			Metrics: []string{"reach", "views", "ig_reels_avg_watch_time", "reposts"},
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate: %v", err)
		}
		groups, warns := instagram.PartitionInsightsRequest(req, domain.AuthIGLogin)
		if len(warns) != 1 || warns[0].Code != instagram.InsightWarningProfileUnsupported {
			t.Fatalf("warnings = %+v, want 1 profile_metric_unsupported warning", warns)
		}
		if len(groups) != 2 {
			t.Fatalf("len(groups) = %d, want 2 (media + reels_only)", len(groups))
		}
		if groups[0].Name != "media" || !slices.Equal(groups[0].Metrics, []string{"reach", "views"}) {
			t.Errorf("groups[0] = %+v, want media [reach views]", groups[0])
		}
		if groups[1].Name != "reels_only" || !slices.Equal(groups[1].Metrics, []string{"ig_reels_avg_watch_time"}) {
			t.Errorf("groups[1] = %+v, want reels_only [ig_reels_avg_watch_time]", groups[1])
		}
	})

	t.Run("account-partitions-four-groups", func(t *testing.T) {
		req, err := (instagram.InsightsRequest{
			Metrics:   []string{"reach", "views", "follower_demographics", "online_followers"},
			Timeframe: "last_30_days",
		}).Validate(now)
		if err != nil {
			t.Fatalf("Validate: %v", err)
		}
		groups, warns := instagram.PartitionInsightsRequest(req, domain.AuthUnified)
		if len(warns) != 0 {
			t.Fatalf("unexpected warnings: %+v", warns)
		}
		if len(groups) != 4 {
			t.Fatalf("len(groups) = %d, want 4", len(groups))
		}
		wantNames := []string{"time_series", "total_value", "demographics", "online_followers"}
		for i, want := range wantNames {
			if groups[i].Name != want {
				t.Errorf("groups[%d].Name = %q, want %q", i, groups[i].Name, want)
			}
		}
		if groups[2].Period != "lifetime" || groups[2].MetricType != "total_value" || !groups[2].Since.IsZero() {
			t.Errorf("demographics group = %+v, want lifetime + total_value + zero since", groups[2])
		}
		if groups[3].Period != "lifetime" || groups[3].MetricType != "total_value" {
			t.Errorf("online_followers group = %+v, want lifetime + total_value", groups[3])
		}
	})
}

func TestFlow_FetchInsights_FaultIsolationAndParallelism(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	unifiedProf, _ := instagram.ProfileFor(domain.AuthUnified)
	igLoginProf, _ := instagram.ProfileFor(domain.AuthIGLogin)

	t.Run("partial-success-when-reels-group-unsupported", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metric := r.URL.Query().Get("metric")
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(metric, "ig_reels_avg_watch_time") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(loadFixtureBody(t, "error_insights_metric.json"))
				return
			}
			_, _ = w.Write(loadFixtureBody(t, "media_insights.json"))
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  unifiedProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		ins, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			MediaID: "igm_photo_1",
			Metrics: []string{"reach", "likes", "ig_reels_avg_watch_time"},
		})
		if err != nil {
			t.Fatalf("FetchInsights: %v", err)
		}
		if ins.Scope != "media" {
			t.Errorf("scope = %q, want media", ins.Scope)
		}
		if len(ins.Values) != 2 {
			t.Fatalf("len(values) = %d, want 2 (reach, likes)", len(ins.Values))
		}
		if len(ins.Warnings) != 1 || ins.Warnings[0].Code != instagram.InsightWarningMetricUnsupported {
			t.Fatalf("warnings = %+v, want 1 metric_unsupported warning", ins.Warnings)
		}
		if !slices.Equal(ins.Warnings[0].Metrics, []string{"ig_reels_avg_watch_time"}) {
			t.Errorf("warning metrics = %v, want [ig_reels_avg_watch_time]", ins.Warnings[0].Metrics)
		}
	})

	t.Run("ig-login-skips-reposts-cleanly", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if strings.Contains(r.URL.Query().Get("metric"), "reposts") {
				t.Errorf("reposts must not be sent on ig_login: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(loadFixtureBody(t, "media_insights.json"))
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  igLoginProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		ins, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			MediaID: "igm_1",
			Metrics: []string{"reach", "likes", "reposts"},
		})
		if err != nil {
			t.Fatalf("FetchInsights(ig_login): %v", err)
		}
		if len(ins.Values) != 2 {
			t.Fatalf("len(values) = %d, want 2", len(ins.Values))
		}
		if len(ins.Warnings) != 1 || ins.Warnings[0].Code != instagram.InsightWarningProfileUnsupported {
			t.Fatalf("warnings = %+v, want profile_metric_unsupported", ins.Warnings)
		}

		// Only reposts requested on ig_login -> zero Meta HTTP calls.
		callsBefore := calls.Load()
		onlyReposts, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			MediaID: "igm_1",
			Metrics: []string{"reposts"},
		})
		if err != nil {
			t.Fatalf("FetchInsights(only reposts): %v", err)
		}
		if calls.Load() != callsBefore {
			t.Errorf("expected 0 HTTP calls for reposts-only on ig_login, got %d", calls.Load()-callsBefore)
		}
		if len(onlyReposts.Values) != 0 || len(onlyReposts.Warnings) != 1 {
			t.Errorf("onlyReposts = %+v, want 0 values + 1 warning", onlyReposts)
		}
	})

	t.Run("demographics-privacy-floor-warning", func(t *testing.T) {
		var seenQuery url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenQuery = r.URL.Query()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(loadFixtureBody(t, "insights_account_demographics_empty.json"))
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  unifiedProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		ins, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			Metrics:   []string{"follower_demographics"},
			Timeframe: "this_month",
			Breakdown: "country",
		})
		if err != nil {
			t.Fatalf("FetchInsights(demographics empty): %v", err)
		}
		if seenQuery.Get("metric_type") != "total_value" || seenQuery.Get("period") != "lifetime" {
			t.Errorf("query = %v, want metric_type=total_value & period=lifetime", seenQuery)
		}
		if seenQuery.Get("since") != "" || seenQuery.Get("until") != "" {
			t.Errorf("query unexpectedly contained since/until: %v", seenQuery)
		}
		if seenQuery.Get("timeframe") != "this_month" || seenQuery.Get("breakdown") != "country" {
			t.Errorf("query missing timeframe/breakdown: %v", seenQuery)
		}
		if len(ins.Warnings) != 1 || ins.Warnings[0].Code != instagram.InsightWarningPrivacyFloor {
			t.Fatalf("warnings = %+v, want demographics_privacy_floor", ins.Warnings)
		}
		if !strings.Contains(ins.Warnings[0].Message, "100 followers") {
			t.Errorf("privacy floor message = %q, want mention of 100 followers", ins.Warnings[0].Message)
		}
	})

	t.Run("parallel-four-group-fanout-bounded-and-deterministic", func(t *testing.T) {
		var inFlight atomic.Int32
		var maxInFlight atomic.Int32
		var mu sync.Mutex
		seenMetrics := make([]string, 0, 4)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			defer inFlight.Add(-1)

			metric := r.URL.Query().Get("metric")
			mu.Lock()
			seenMetrics = append(seenMetrics, metric)
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.Contains(metric, "reach"):
				_, _ = w.Write(loadFixtureBody(t, "user_insights_day.json"))
			case strings.Contains(metric, "views"):
				_, _ = w.Write(loadFixtureBody(t, "insights_account_total_value.json"))
			case strings.Contains(metric, "follower_demographics"):
				_, _ = w.Write(loadFixtureBody(t, "insights_account_demographics.json"))
			case strings.Contains(metric, "online_followers"):
				_, _ = w.Write(loadFixtureBody(t, "insights_account_online_followers.json"))
			default:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(loadFixtureBody(t, "error_insights_metric.json"))
			}
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  unifiedProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		ins, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			Metrics: []string{"reach", "views", "follower_demographics", "online_followers"},
		})
		if err != nil {
			t.Fatalf("FetchInsights(4 groups): %v", err)
		}
		if maxInFlight.Load() > instagram.MaxInsightsConcurrency {
			t.Errorf("maxInFlight = %d, exceeded MaxInsightsConcurrency (%d)", maxInFlight.Load(), instagram.MaxInsightsConcurrency)
		}
		if len(seenMetrics) != 4 {
			t.Fatalf("HTTP calls = %d, want 4", len(seenMetrics))
		}
		// Deterministic merged order: time_series (reach), total_value (views, accounts_engaged), demographics, online_followers.
		if len(ins.Values) != 5 {
			t.Fatalf("len(values) = %d, want 5", len(ins.Values))
		}
		if ins.Values[0].Metric != "reach" || ins.Values[1].Metric != "views" || ins.Values[3].Metric != "follower_demographics" || ins.Values[4].Metric != "online_followers" {
			t.Errorf("unexpected merged metric order: %+v", ins.Values)
		}
		if len(ins.Warnings) != 0 {
			t.Errorf("unexpected warnings: %+v", ins.Warnings)
		}
	})

	t.Run("context-cancellation-stops-cleanly", func(t *testing.T) {
		cancelCtx, cancel := context.WithCancel(context.Background())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cancel()
			<-r.Context().Done()
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  unifiedProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		_, err := client.FetchInsights(cancelCtx, "igb_1", instagram.InsightsRequest{
			Metrics: []string{"reach", "views", "follower_demographics"},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("missing-scope-remains-fatal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"message": "(#10) Application does not have permission for this action",
					"type":    "OAuthException",
					"code":    10,
				},
			})
		}))
		defer srv.Close()

		client := instagram.NewClient(instagram.ClientConfig{
			Doer:     srv.Client(),
			Profile:  unifiedProf,
			Token:    "test-token",
			IGUserID: "igb_1",
			BaseURL:  srv.URL,
			Clock:    testkit.FixedClock(now),
		})

		_, err := client.FetchInsights(ctx, "igb_1", instagram.InsightsRequest{
			MediaID: "igm_1",
			Metrics: []string{"reach", "ig_reels_avg_watch_time"},
		})
		e, ok := errs.As(err)
		if !ok || e.Code != errs.CodeMissingScope {
			t.Fatalf("err = %v, want missing_scope", err)
		}
	})
}
