package instagram

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MaxAccountInsightsDays is the maximum inclusive day span allowed for account insights (STORY-17-04).
const MaxAccountInsightsDays = 30

// DefaultAccountInsightsDays is the default inclusive day span for account insights (last 7 days).
const DefaultAccountInsightsDays = 7

// Data-driven metric allowlists and compatibility tables per insights scope (STORY-17-04, STORY-24-04).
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
		"reach":                          true,
		"likes":                          true,
		"comments":                       true,
		"shares":                         true,
		"saved":                          true,
		"views":                          true,
		"total_interactions":             true,
		"ig_reels_avg_watch_time":        true,
		"ig_reels_video_view_total_time": true,
		"reels_skip_rate":                true,
		"reposts":                        true,
		"profile_activity":               true,
		"navigation":                     true,
		"follows":                        true,
		"profile_visits":                 true,
		"replies":                        true,
	}

	AllowedAccountMetrics = map[string]bool{
		"reach":                         true,
		"views":                         true,
		"accounts_engaged":              true,
		"total_interactions":            true,
		"follower_count":                true,
		"likes":                         true,
		"comments":                      true,
		"shares":                        true,
		"saves":                         true,
		"replies":                       true,
		"reposts":                       true,
		"profile_links_taps":            true,
		"follower_demographics":         true,
		"engaged_audience_demographics": true,
		"reached_audience_demographics": true,
		"online_followers":              true,
	}

	// RetiredMetrics maps deprecated Graph API metrics to their v22+ replacement.
	RetiredMetrics = map[string]string{
		"impressions":   "views",
		"plays":         "views",
		"video_views":   "views",
		"profile_views": "views",
	}

	// DemographicMetrics are lifetime account metrics that require metric_type=total_value
	// and period=lifetime, and reject since/until date ranges.
	DemographicMetrics = map[string]bool{
		"follower_demographics":         true,
		"engaged_audience_demographics": true,
		"reached_audience_demographics": true,
	}

	// LifetimeOnlyMetrics require period=lifetime on account insights.
	LifetimeOnlyMetrics = map[string]bool{
		"follower_demographics":         true,
		"engaged_audience_demographics": true,
		"reached_audience_demographics": true,
		"online_followers":              true,
	}

	// TotalValueOnlyAccountMetrics require metric_type=total_value on Graph API v22+.
	TotalValueOnlyAccountMetrics = map[string]bool{
		"views":                         true,
		"accounts_engaged":              true,
		"total_interactions":            true,
		"likes":                         true,
		"comments":                      true,
		"shares":                        true,
		"saves":                         true,
		"replies":                       true,
		"reposts":                       true,
		"profile_links_taps":            true,
		"follower_demographics":         true,
		"engaged_audience_demographics": true,
		"reached_audience_demographics": true,
	}

	// ReelsOnlyMediaMetrics are valid only for Reels media items and are partitioned
	// into an isolated query group so non-Reel calls degrade gracefully with warnings.
	ReelsOnlyMediaMetrics = map[string]bool{
		"ig_reels_avg_watch_time":        true,
		"ig_reels_video_view_total_time": true,
		"reels_skip_rate":                true,
	}

	// AllowedInsightsMetricTypes lists valid values for InsightsRequest.MetricType.
	AllowedInsightsMetricTypes = map[string]bool{
		"auto":        true,
		"time_series": true,
		"total_value": true,
	}

	// AllowedInsightsBreakdowns lists valid values for InsightsRequest.Breakdown.
	AllowedInsightsBreakdowns = map[string]bool{
		"age":                          true,
		"gender":                       true,
		"country":                      true,
		"city":                         true,
		"media_product_type":           true,
		"follow_type":                  true,
		"follower_type":                true,
		"contact_button_type":          true,
		"action_type":                  true,
		"story_navigation_action_type": true,
	}

	// AllowedInsightsTimeframes lists valid values for InsightsRequest.Timeframe.
	AllowedInsightsTimeframes = map[string]bool{
		"this_week":    true,
		"this_month":   true,
		"prev_month":   true,
		"last_14_days": true,
		"last_30_days": true,
		"last_90_days": true,
	}

	// AllowedInsightsPeriods lists valid values for InsightsRequest.Period.
	AllowedInsightsPeriods = map[string]bool{
		"day":      true,
		"week":     true,
		"days_28":  true,
		"month":    true,
		"lifetime": true,
	}
)

// InsightsRequest describes a media or account insights query (STORY-17-04, STORY-24-04).
type InsightsRequest struct {
	MediaID    string
	Metrics    []string
	Since      time.Time
	Until      time.Time
	MetricType string
	Breakdown  string
	Timeframe  string
	Period     string
}

// InsightPoint is a single daily data point for an account insight metric.
type InsightPoint struct {
	Date  string `json:"date"`
	Value int    `json:"value"`
}

// InsightBreakdownValue is a single bucket returned for breakdown or demographic metrics.
type InsightBreakdownValue struct {
	Dimension string            `json:"dimension,omitempty"`
	Keys      map[string]string `json:"keys,omitempty"`
	Key       string            `json:"key,omitempty"`
	Value     int               `json:"value"`
}

// InsightWarning describes a non-fatal degradation during parallel insights fan-out.
type InsightWarning struct {
	Code    string   `json:"code"`
	Group   string   `json:"group,omitempty"`
	Metrics []string `json:"metrics,omitempty"`
	Message string   `json:"message"`
}

// InsightMetric is one metric returned by GetInsights / FetchInsights.
// Media and total_value metrics populate Value; time-series account metrics populate Series;
// breakdown and demographic metrics populate BreakdownValues.
type InsightMetric struct {
	Metric          string                  `json:"metric"`
	Period          string                  `json:"period,omitempty"`
	Value           *int                    `json:"value,omitempty"`
	Series          []InsightPoint          `json:"series,omitempty"`
	BreakdownValues []InsightBreakdownValue `json:"breakdown_values,omitempty"`
}

// Insights is the decoded response of GetInsights / FetchInsights.
type Insights struct {
	Scope    string           `json:"scope"`
	Values   []InsightMetric  `json:"values"`
	Warnings []InsightWarning `json:"warnings,omitempty"`
}

// Validate normalizes r, fills default metrics and account date range from now,
// enforces Graph API v22+ compatibility rules, and rejects retired metrics,
// unknown metrics, inverted ranges, or ranges > 30 days with errs.CodeInvalidArgument
// and details.field before any Meta call.
func (r InsightsRequest) Validate(now time.Time) (InsightsRequest, error) {
	out := InsightsRequest{
		MediaID:    strings.TrimSpace(r.MediaID),
		MetricType: strings.ToLower(strings.TrimSpace(r.MetricType)),
		Breakdown:  strings.ToLower(strings.TrimSpace(r.Breakdown)),
		Timeframe:  strings.ToLower(strings.TrimSpace(r.Timeframe)),
		Period:     strings.ToLower(strings.TrimSpace(r.Period)),
	}

	if out.MetricType != "" && !AllowedInsightsMetricTypes[out.MetricType] {
		return InsightsRequest{}, errs.InvalidArgument(
			"metric_type",
			fmt.Sprintf("unsupported metric_type %q; allowed: auto, time_series, total_value", out.MetricType),
		)
	}
	if out.Breakdown != "" && !AllowedInsightsBreakdowns[out.Breakdown] {
		return InsightsRequest{}, errs.InvalidArgument(
			"breakdown",
			fmt.Sprintf("unsupported breakdown %q", out.Breakdown),
		)
	}
	if out.Timeframe != "" && !AllowedInsightsTimeframes[out.Timeframe] {
		return InsightsRequest{}, errs.InvalidArgument(
			"timeframe",
			fmt.Sprintf("unsupported timeframe %q; allowed: this_week, this_month, prev_month, last_14_days, last_30_days, last_90_days", out.Timeframe),
		)
	}
	if out.Period != "" && !AllowedInsightsPeriods[out.Period] {
		return InsightsRequest{}, errs.InvalidArgument(
			"period",
			fmt.Sprintf("unsupported period %q; allowed: day, week, days_28, month, lifetime", out.Period),
		)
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

	if isMedia {
		if out.Timeframe != "" {
			return InsightsRequest{}, errs.InvalidArgument("timeframe", "timeframe is only supported for account demographic insights")
		}
		return out, nil
	}

	hasDemographics := false
	allDemographics := len(out.Metrics) > 0
	allLifetimeOnly := len(out.Metrics) > 0
	allTotalValueOnly := len(out.Metrics) > 0
	for _, m := range out.Metrics {
		if DemographicMetrics[m] {
			hasDemographics = true
		} else {
			allDemographics = false
		}
		if !LifetimeOnlyMetrics[m] {
			allLifetimeOnly = false
		}
		if !TotalValueOnlyAccountMetrics[m] {
			allTotalValueOnly = false
		}
	}

	// Meta rejects since/until on demographic metrics; require timeframe instead.
	if hasDemographics && (!r.Since.IsZero() || !r.Until.IsZero()) {
		return InsightsRequest{}, errs.New(
			errs.CodeInvalidArgument,
			"since and until cannot be used with demographic metrics; use timeframe instead",
			errs.WithDetails{"field": "since"},
			errs.WithHint("omit since/until and optionally set timeframe (e.g. this_month, last_30_days) when querying demographic metrics"),
		)
	}

	if out.MetricType == "time_series" && hasDemographics {
		return InsightsRequest{}, errs.InvalidArgument(
			"metric_type",
			"demographic metrics require metric_type=total_value and cannot use time_series",
		)
	}
	if out.MetricType == "time_series" && out.Breakdown != "" {
		return InsightsRequest{}, errs.InvalidArgument(
			"metric_type",
			"breakdown requires metric_type=total_value and cannot use time_series",
		)
	}
	if out.Period != "" && out.Period != "lifetime" && allLifetimeOnly {
		return InsightsRequest{}, errs.InvalidArgument(
			"period",
			"demographic and online_followers metrics require period=lifetime",
		)
	}

	// Auto-select metric_type=total_value where Meta requires it.
	if out.MetricType == "" || out.MetricType == "auto" {
		if out.Breakdown != "" || allDemographics || allTotalValueOnly || allLifetimeOnly {
			out.MetricType = "total_value"
		}
	}

	// Auto-select period=lifetime for demographic / online_followers queries.
	if out.Period == "" {
		if allLifetimeOnly {
			out.Period = "lifetime"
		} else {
			out.Period = "day"
		}
	}

	// Populate and validate date range for non-lifetime-only account queries.
	if !allLifetimeOnly {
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
	Value   json.RawMessage `json:"value"`
	EndTime string          `json:"end_time,omitempty"`
}

type rawBreakdownResult struct {
	DimensionValues []string        `json:"dimension_values"`
	Value           json.RawMessage `json:"value"`
}

type rawBreakdown struct {
	DimensionKeys []string             `json:"dimension_keys"`
	Results       []rawBreakdownResult `json:"results"`
}

type rawTotalValue struct {
	Value      json.RawMessage `json:"value,omitempty"`
	Breakdowns []rawBreakdown  `json:"breakdowns,omitempty"`
}

type rawInsightRow struct {
	Name       string            `json:"name"`
	Period     string            `json:"period,omitempty"`
	Values     []rawInsightValue `json:"values,omitempty"`
	TotalValue *rawTotalValue    `json:"total_value,omitempty"`
}

type rawInsightsResp struct {
	Data []rawInsightRow `json:"data"`
}

func decodeNumericValue(raw json.RawMessage) (int, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var iv int
	if err := json.Unmarshal(raw, &iv); err == nil {
		return iv, true
	}
	var fv float64
	if err := json.Unmarshal(raw, &fv); err == nil {
		return int(math.Round(fv)), true
	}
	return 0, false
}

func decodeMapValue(raw json.RawMessage) ([]InsightBreakdownValue, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]InsightBreakdownValue, 0, len(keys))
	for _, k := range keys {
		v, _ := decodeNumericValue(m[k])
		out = append(out, InsightBreakdownValue{
			Key:   k,
			Value: v,
		})
	}
	return out, true
}

// DecodeInsights decodes a raw Instagram insights JSON response for scope ("media" or "account").
// Supports classic values[] (scalar & map such as online_followers) and Graph v22+ total_value
// (scalar and breakdown/demographic buckets).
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

		// Graph v22+ total_value shape (scalar and/or breakdowns).
		if row.TotalValue != nil {
			if v, ok := decodeNumericValue(row.TotalValue.Value); ok {
				val := v
				m.Value = &val
			}
			var bvs []InsightBreakdownValue
			for _, bd := range row.TotalValue.Breakdowns {
				dim := strings.Join(bd.DimensionKeys, ",")
				for _, res := range bd.Results {
					v, _ := decodeNumericValue(res.Value)
					bv := InsightBreakdownValue{
						Dimension: dim,
						Value:     v,
					}
					if len(bd.DimensionKeys) > 0 && len(res.DimensionValues) > 0 {
						bv.Keys = make(map[string]string, len(bd.DimensionKeys))
						for i, dk := range bd.DimensionKeys {
							if i < len(res.DimensionValues) {
								bv.Keys[dk] = res.DimensionValues[i]
							}
						}
						bv.Key = strings.Join(res.DimensionValues, ":")
					} else if len(res.DimensionValues) > 0 {
						bv.Key = strings.Join(res.DimensionValues, ":")
					}
					bvs = append(bvs, bv)
				}
			}
			if len(bvs) > 0 {
				m.BreakdownValues = bvs
			}
			values = append(values, m)
			continue
		}

		// Classic values[] shape.
		if scope == "account" {
			// Check for map-valued metrics like online_followers.
			if len(row.Values) > 0 {
				if bvs, isMap := decodeMapValue(row.Values[0].Value); isMap {
					m.BreakdownValues = bvs
					values = append(values, m)
					continue
				}
			}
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
				v, _ := decodeNumericValue(pt.Value)
				series = append(series, InsightPoint{
					Date:  dateStr,
					Value: v,
				})
			}
			m.Series = series
		} else {
			v := 0
			if len(row.Values) > 0 {
				if bvs, isMap := decodeMapValue(row.Values[0].Value); isMap {
					m.BreakdownValues = bvs
					values = append(values, m)
					continue
				}
				v, _ = decodeNumericValue(row.Values[0].Value)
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
