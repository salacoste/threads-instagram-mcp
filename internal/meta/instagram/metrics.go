package instagram

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MaxAccountInsightsDays is the maximum inclusive day span allowed for account insights (STORY-17-04).
const MaxAccountInsightsDays = 30

// DefaultAccountInsightsDays is the default inclusive day span for account insights (last 7 days).
const DefaultAccountInsightsDays = 7

// Data-driven metric allowlists per insights scope (STORY-17-04).
var (
	DefaultMediaMetrics = []string{
		"reach",
		"likes",
		"comments",
		"shares",
		"saved",
		"views",
		"total_interactions",
	}

	DefaultAccountMetrics = []string{
		"reach",
		"views",
		"accounts_engaged",
		"total_interactions",
		"follower_count",
	}

	AllowedMediaMetrics = map[string]bool{
		"reach":              true,
		"likes":              true,
		"comments":           true,
		"shares":             true,
		"saved":              true,
		"views":              true,
		"total_interactions": true,
	}

	AllowedAccountMetrics = map[string]bool{
		"reach":              true,
		"views":              true,
		"accounts_engaged":   true,
		"total_interactions": true,
		"follower_count":     true,
	}

	RetiredMetrics = map[string]string{
		"impressions": "views",
	}
)

// InsightsRequest describes a media or account insights query (STORY-17-04).
type InsightsRequest struct {
	MediaID string
	Metrics []string
	Since   time.Time
	Until   time.Time
}

// InsightPoint is a single daily data point for an account insight metric.
type InsightPoint struct {
	Date  string `json:"date"`
	Value int    `json:"value"`
}

// InsightMetric is one metric returned by GetInsights.
// Media metrics populate Value; account daily metrics populate Series.
type InsightMetric struct {
	Metric string         `json:"metric"`
	Period string         `json:"period,omitempty"`
	Value  *int           `json:"value,omitempty"`
	Series []InsightPoint `json:"series,omitempty"`
}

// Insights is the decoded response of GetInsights.
type Insights struct {
	Scope  string          `json:"scope"`
	Values []InsightMetric `json:"values"`
}

// Validate normalizes r, fills default metrics and account date range from now,
// and rejects retired metrics, unknown metrics, inverted ranges, or ranges > 30 days
// with errs.CodeInvalidArgument and details.field before any Meta call.
func (r InsightsRequest) Validate(now time.Time) (InsightsRequest, error) {
	out := InsightsRequest{
		MediaID: strings.TrimSpace(r.MediaID),
	}

	isMedia := out.MediaID != ""
	var (
		defaults []string
		allowed  map[string]bool
		scope    string
	)
	if isMedia {
		defaults = DefaultMediaMetrics
		allowed = AllowedMediaMetrics
		scope = "media"
	} else {
		defaults = DefaultAccountMetrics
		allowed = AllowedAccountMetrics
		scope = "account"
	}

	if len(r.Metrics) == 0 {
		out.Metrics = slices.Clone(defaults)
	} else {
		seen := make(map[string]bool, len(r.Metrics))
		out.Metrics = make([]string, 0, len(r.Metrics))
		for _, raw := range r.Metrics {
			m := strings.ToLower(strings.TrimSpace(raw))
			if m == "" {
				return InsightsRequest{}, errs.InvalidArgument("metrics", "metric name must not be empty")
			}
			if replacement, retired := RetiredMetrics[m]; retired {
				return InsightsRequest{}, errs.New(
					errs.CodeInvalidArgument,
					fmt.Sprintf("metric %q is retired; use %q instead", m, replacement),
					errs.WithDetails{"field": "metrics", "metric": m, "replacement": replacement},
					errs.WithHint(fmt.Sprintf("replace retired metric %q with %q", m, replacement)),
				)
			}
			if !allowed[m] {
				return InsightsRequest{}, errs.New(
					errs.CodeInvalidArgument,
					fmt.Sprintf("unsupported %s insight metric %q", scope, m),
					errs.WithDetails{"field": "metrics", "metric": m, "scope": scope},
				)
			}
			if !seen[m] {
				seen[m] = true
				out.Metrics = append(out.Metrics, m)
			}
		}
	}

	if !isMedia {
		today := utcMidnight(now)
		switch {
		case !r.Since.IsZero() && !r.Until.IsZero():
			out.Since = utcMidnight(r.Since)
			out.Until = utcMidnight(r.Until)
		case !r.Since.IsZero():
			out.Since = utcMidnight(r.Since)
			out.Until = today
		case !r.Until.IsZero():
			out.Until = utcMidnight(r.Until)
			out.Since = out.Until.AddDate(0, 0, -(DefaultAccountInsightsDays - 1))
		default:
			out.Until = today
			out.Since = out.Until.AddDate(0, 0, -(DefaultAccountInsightsDays - 1))
		}

		if out.Since.After(out.Until) {
			return InsightsRequest{}, errs.InvalidArgument("since", "since must not be after until")
		}
		days := int(out.Until.Sub(out.Since)/(24*time.Hour)) + 1
		if days > MaxAccountInsightsDays {
			return InsightsRequest{}, errs.New(
				errs.CodeInvalidArgument,
				fmt.Sprintf("account insights range of %d days exceeds maximum of %d days", days, MaxAccountInsightsDays),
				errs.WithDetails{"field": "since", "days": days, "max_days": MaxAccountInsightsDays},
			)
		}
	}

	return out, nil
}

func utcMidnight(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

type rawInsightValue struct {
	Value   int    `json:"value"`
	EndTime string `json:"end_time,omitempty"`
}

type rawInsightRow struct {
	Name   string            `json:"name"`
	Period string            `json:"period,omitempty"`
	Values []rawInsightValue `json:"values"`
}

type rawInsightsResp struct {
	Data []rawInsightRow `json:"data"`
}

// DecodeInsights decodes a raw Instagram insights JSON response for scope ("media" or "account").
func DecodeInsights(raw []byte, scope string) (Insights, error) {
	var resp rawInsightsResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Insights{}, fmt.Errorf("instagram: decode insights: %w", err)
	}
	values := make([]InsightMetric, 0, len(resp.Data))
	for _, row := range resp.Data {
		m := InsightMetric{
			Metric: row.Name,
			Period: row.Period,
		}
		if scope == "account" {
			series := make([]InsightPoint, 0, len(row.Values))
			for _, pt := range row.Values {
				dateStr := ""
				if strings.TrimSpace(pt.EndTime) != "" {
					ts, err := parseMetaTimestamp(pt.EndTime)
					if err != nil {
						return Insights{}, fmt.Errorf("instagram: decode insight %q end_time: %w", row.Name, err)
					}
					dateStr = ts.UTC().Format("2006-01-02")
				}
				series = append(series, InsightPoint{
					Date:  dateStr,
					Value: pt.Value,
				})
			}
			m.Series = series
		} else {
			v := 0
			if len(row.Values) > 0 {
				v = row.Values[0].Value
			}
			m.Value = &v
		}
		values = append(values, m)
	}
	return Insights{
		Scope:  scope,
		Values: values,
	}, nil
}
