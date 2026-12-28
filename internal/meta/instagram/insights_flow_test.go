package instagram_test

import (
	"context"
	"net/http"
	"strings"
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
