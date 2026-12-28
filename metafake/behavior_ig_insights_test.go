package metafake_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/metafake"
)

// T-17-01-5
// FR-114 AC1
func TestBehavior_IGInsights_MediaAndUserMetrics(t *testing.T) {
	f := metafake.New(t)
	f.Seed("ig-business-with-comments")
	a := igRTFacebook(t, f)
	tok := metafake.IGUnifiedToken

	mediaFx := loadIGFixture(t, "media_insights.json")
	userFx := loadIGFixture(t, "user_insights_day.json")
	errMetricFx := loadIGFixture(t, "error_insights_metric.json")

	t.Run("media-reach-likes", func(t *testing.T) {
		r := a.do("GET", "/"+metafake.IGBusinessMediaID+"/insights", url.Values{"metric": {"reach,likes"}}, tok)
		if r.status != mediaFx.Status {
			t.Fatalf("GET media insights: HTTP %d: %s", r.status, r.body)
		}
		b := r.json(t)
		assertKeySetEqual(t, "media_insights", b, mediaFx.Body)
		data := b["data"].([]any)
		if len(data) != 2 {
			t.Fatalf("media insights len = %d, want 2", len(data))
		}
		fxItem := mediaFx.Body["data"].([]any)[0].(map[string]any)
		for i, wantName := range []string{"reach", "likes"} {
			row := data[i].(map[string]any)
			assertKeySetEqual(t, wantName, row, fxItem)
			if row["name"] != wantName || row["period"] != "lifetime" {
				t.Errorf("row %d = (name=%v, period=%v), want (%s, lifetime)", i, row["name"], row["period"], wantName)
			}
		}
	})

	t.Run("user-reach-day", func(t *testing.T) {
		r := a.do("GET", "/"+metafake.IGBusinessAccountID+"/insights", url.Values{
			"metric": {"reach"},
			"period": {"day"},
			"since":  {"2026-11-24"},
			"until":  {"2026-11-30"},
		}, tok)
		if r.status != userFx.Status {
			t.Fatalf("GET user insights: HTTP %d: %s", r.status, r.body)
		}
		b := r.json(t)
		assertKeySetEqual(t, "user_insights_day", b, userFx.Body)
		data := b["data"].([]any)
		if len(data) != 1 {
			t.Fatalf("user insights len = %d, want 1", len(data))
		}
		row := data[0].(map[string]any)
		fxItem := userFx.Body["data"].([]any)[0].(map[string]any)
		assertKeySetEqual(t, "user_insights_day.data[0]", row, fxItem)
		vals := row["values"].([]any)
		if len(vals) != 7 {
			t.Fatalf("daily series len = %d, want 7", len(vals))
		}
		fxVal := fxItem["values"].([]any)[0].(map[string]any)
		for i, raw := range vals {
			assertKeySetEqual(t, "daily_point", raw.(map[string]any), fxVal)
			if i == 0 {
				if et, _ := raw.(map[string]any)["end_time"].(string); et[:10] != "2026-11-24" {
					t.Errorf("first end_time = %q, want 2026-11-24...", et)
				}
			}
			if i == 6 {
				if et, _ := raw.(map[string]any)["end_time"].(string); et[:10] != "2026-11-30" {
					t.Errorf("last end_time = %q, want 2026-11-30...", et)
				}
			}
		}
	})

	t.Run("unknown-metric", func(t *testing.T) {
		r1 := a.do("GET", "/"+metafake.IGBusinessMediaID+"/insights", url.Values{"metric": {"impressions"}}, tok)
		assertIGErrorMatch(t, "media-impressions", r1, errMetricFx)

		r2 := a.do("GET", "/"+metafake.IGBusinessAccountID+"/insights", url.Values{"metric": {"unknown_metric"}, "period": {"day"}}, tok)
		assertIGErrorMatch(t, "user-unknown-metric", r2, errMetricFx)

		// Also verify Inspector records EndpointIGInsights.
		calls := f.Inspect().Calls()
		if len(calls) == 0 || calls[len(calls)-1].Endpoint != metafake.EndpointIGInsights {
			t.Errorf("last call = %+v, want Endpoint=%s", calls[len(calls)-1], metafake.EndpointIGInsights)
		}
		_ = http.StatusOK
	})
}
