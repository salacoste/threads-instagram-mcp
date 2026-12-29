package instagram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// MaxInsightsConcurrency bounds concurrent Graph API fan-out calls per FetchInsights request (FR-219).
const MaxInsightsConcurrency = 4

// Structured warning codes emitted by FetchInsights on non-fatal degradation.
const (
	InsightWarningMetricUnsupported  = "metric_unsupported"
	InsightWarningProfileUnsupported = "profile_metric_unsupported"
	InsightWarningPrivacyFloor       = "demographics_privacy_floor"
	InsightWarningGroupFailed        = "group_failed"
)

// InsightsQueryGroup is one compatible Graph API /insights request produced by PartitionInsightsRequest.
type InsightsQueryGroup struct {
	Name       string
	Metrics    []string
	MetricType string
	Period     string
	Breakdown  string
	Timeframe  string
	Since      time.Time
	Until      time.Time
}

// PartitionInsightsRequest splits a validated InsightsRequest into compatible Graph API
// query groups (`media`, `reels_only`, `time_series`, `total_value`, `demographics`,
// `online_followers`) and applies profile-specific skips (e.g., skipping `reposts` on
// domain.AuthIGLogin with a structured warning instead of failing the call).
func PartitionInsightsRequest(req InsightsRequest, profile domain.AuthProfile) ([]InsightsQueryGroup, []InsightWarning) {
	var warnings []InsightWarning
	metrics := make([]string, 0, len(req.Metrics))
	for _, m := range req.Metrics {
		if m == "reposts" && profile == domain.AuthIGLogin {
			warnings = append(warnings, InsightWarning{
				Code:    InsightWarningProfileUnsupported,
				Group:   "profile_filter",
				Metrics: []string{"reposts"},
				Message: `metric "reposts" is not supported on ig_login auth profile and was skipped`,
			})
			continue
		}
		metrics = append(metrics, m)
	}
	if len(metrics) == 0 {
		return nil, warnings
	}

	// Media insights: isolate Reels-only metrics so non-Reel media calls degrade gracefully.
	if req.MediaID != "" {
		var standard, reels []string
		for _, m := range metrics {
			if ReelsOnlyMediaMetrics[m] {
				reels = append(reels, m)
			} else {
				standard = append(standard, m)
			}
		}
		var groups []InsightsQueryGroup
		if len(standard) > 0 {
			groups = append(groups, InsightsQueryGroup{
				Name:      "media",
				Metrics:   standard,
				Breakdown: req.Breakdown,
			})
		}
		if len(reels) > 0 {
			groups = append(groups, InsightsQueryGroup{
				Name:      "reels_only",
				Metrics:   reels,
				Breakdown: req.Breakdown,
			})
		}
		return groups, warnings
	}

	// Account insights: partition into time_series, total_value, demographics, and online_followers.
	var timeSeries, totalValue, demographics, onlineFollowers []string
	for _, m := range metrics {
		switch {
		case DemographicMetrics[m]:
			demographics = append(demographics, m)
		case m == "online_followers":
			onlineFollowers = append(onlineFollowers, m)
		case req.MetricType == "total_value" || req.Breakdown != "" || (req.MetricType != "time_series" && TotalValueOnlyAccountMetrics[m]):
			totalValue = append(totalValue, m)
		default:
			timeSeries = append(timeSeries, m)
		}
	}

	period := req.Period
	if period == "" || period == "lifetime" {
		period = "day"
	}

	var groups []InsightsQueryGroup
	if len(timeSeries) > 0 {
		g := InsightsQueryGroup{
			Name:       "time_series",
			Metrics:    timeSeries,
			Period:     period,
			Since:      req.Since,
			Until:      req.Until,
		}
		if req.MetricType == "time_series" {
			g.MetricType = "time_series"
		}
		groups = append(groups, g)
	}
	if len(totalValue) > 0 {
		groups = append(groups, InsightsQueryGroup{
			Name:       "total_value",
			Metrics:    totalValue,
			MetricType: "total_value",
			Period:     period,
			Breakdown:  req.Breakdown,
			Since:      req.Since,
			Until:      req.Until,
		})
	}
	if len(demographics) > 0 {
		groups = append(groups, InsightsQueryGroup{
			Name:       "demographics",
			Metrics:    demographics,
			MetricType: "total_value",
			Period:     "lifetime",
			Breakdown:  req.Breakdown,
			Timeframe:  req.Timeframe,
		})
	}
	if len(onlineFollowers) > 0 {
		groups = append(groups, InsightsQueryGroup{
			Name:       "online_followers",
			Metrics:    onlineFollowers,
			MetricType: "total_value",
			Period:     "lifetime",
		})
	}
	return groups, warnings
}

// FetchInsights validates req, partitions metrics into compatible Graph API query groups,
// executes them concurrently with bounded parallelism (max MaxInsightsConcurrency=4)
// respecting ctx cancellation, and merges partial successes with structured warnings.
func (c *HTTPClient) FetchInsights(ctx context.Context, igUserID string, req InsightsRequest) (Insights, error) {
	validated, err := req.Validate(c.clk.Now())
	if err != nil {
		return Insights{}, err
	}

	scope := "account"
	endpoint := ""
	if validated.MediaID != "" {
		scope = "media"
		endpoint = validated.MediaID + "/insights"
	} else {
		seg := strings.TrimSpace(igUserID)
		if seg == "" {
			seg = c.userSegment()
		}
		endpoint = seg + "/insights"
	}

	groups, warnings := PartitionInsightsRequest(validated, c.profile.Name)
	if len(groups) == 0 {
		return Insights{
			Scope:    scope,
			Values:   []InsightMetric{},
			Warnings: warnings,
		}, nil
	}

	type groupResult struct {
		insights Insights
		err      error
	}

	results := make([]groupResult, len(groups))
	sem := make(chan struct{}, MaxInsightsConcurrency)
	var wg sync.WaitGroup

	for i, grp := range groups {
		idx := i
		g := grp
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[idx] = groupResult{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()

			if err := ctx.Err(); err != nil {
				results[idx] = groupResult{err: err}
				return
			}

			q := buildInsightsQuery(g)
			var raw json.RawMessage
			if err := c.graph.Get(ctx, endpoint, c.token, q, &raw); err != nil {
				results[idx] = groupResult{err: mapIGScopeError(err, c.insightsScopeName())}
				return
			}
			decoded, err := DecodeInsights(raw, scope)
			if err != nil {
				results[idx] = groupResult{err: err}
				return
			}
			results[idx] = groupResult{insights: decoded}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return Insights{}, err
	}

	allValues := make([]InsightMetric, 0, len(validated.Metrics))
	var firstNonMetricErr error
	var failedNonMetric []struct {
		group InsightsQueryGroup
		err   error
	}

	for i, res := range results {
		g := groups[i]
		if res.err != nil {
			if isFatalInsightsError(res.err) {
				return Insights{}, res.err
			}
			if isUnsupportedInsightsMetricError(res.err) {
				warnings = append(warnings, InsightWarning{
					Code:    InsightWarningMetricUnsupported,
					Group:   g.Name,
					Metrics: append([]string(nil), g.Metrics...),
					Message: fmt.Sprintf("metrics %s are unsupported for this %s target: %s", strings.Join(g.Metrics, ", "), scope, res.err.Error()),
				})
				continue
			}
			if firstNonMetricErr == nil {
				firstNonMetricErr = res.err
			}
			failedNonMetric = append(failedNonMetric, struct {
				group InsightsQueryGroup
				err   error
			}{group: g, err: res.err})
			continue
		}

		allValues = append(allValues, res.insights.Values...)

		// Detect Meta's <100 followers privacy floor when demographic buckets return empty.
		if g.Name == "demographics" {
			emptyDemo := detectEmptyDemographicMetrics(g.Metrics, res.insights.Values)
			if len(emptyDemo) > 0 {
				warnings = append(warnings, InsightWarning{
					Code:    InsightWarningPrivacyFloor,
					Group:   g.Name,
					Metrics: emptyDemo,
					Message: fmt.Sprintf("demographic buckets for %s returned empty; Meta requires at least 100 followers (privacy floor) to return audience demographics", strings.Join(emptyDemo, ", ")),
				})
			}
		}
	}

	if len(failedNonMetric) > 0 {
		if len(allValues) == 0 && len(warnings) == 0 {
			return Insights{}, firstNonMetricErr
		}
		for _, f := range failedNonMetric {
			warnings = append(warnings, InsightWarning{
				Code:    InsightWarningGroupFailed,
				Group:   f.group.Name,
				Metrics: append([]string(nil), f.group.Metrics...),
				Message: fmt.Sprintf("insights group %q failed: %s", f.group.Name, f.err.Error()),
			})
		}
	}

	out := Insights{
		Scope:  scope,
		Values: allValues,
	}
	if len(warnings) > 0 {
		out.Warnings = warnings
	}
	return out, nil
}

func buildInsightsQuery(g InsightsQueryGroup) url.Values {
	q := url.Values{}
	q.Set("metric", strings.Join(g.Metrics, ","))
	if g.Period != "" {
		q.Set("period", g.Period)
	}
	if g.MetricType != "" {
		q.Set("metric_type", g.MetricType)
	}
	if g.Breakdown != "" {
		q.Set("breakdown", g.Breakdown)
	}
	if g.Timeframe != "" {
		q.Set("timeframe", g.Timeframe)
	}
	if !g.Since.IsZero() {
		q.Set("since", g.Since.UTC().Format("2006-01-02"))
	}
	if !g.Until.IsZero() {
		q.Set("until", g.Until.UTC().Format("2006-01-02"))
	}
	return q
}

func isFatalInsightsError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	switch e.Code {
	case errs.CodeMissingScope, errs.CodeReauthRequired, errs.CodeAccountIneligible, errs.CodeRateLimited:
		return true
	default:
		return false
	}
}

func isUnsupportedInsightsMetricError(err error) bool {
	e, ok := errs.As(err)
	if !ok {
		return false
	}
	if e.Upstream != nil && e.Upstream.Code == 100 {
		return true
	}
	if e.Code == errs.CodeInvalidArgument {
		return true
	}
	msg := strings.ToLower(e.Error())
	return strings.Contains(msg, "valid insights metric") ||
		strings.Contains(msg, "unsupported metric") ||
		strings.Contains(msg, "not supported for this media")
}

func detectEmptyDemographicMetrics(requested []string, returned []InsightMetric) []string {
	byName := make(map[string]InsightMetric, len(returned))
	for _, m := range returned {
		byName[m.Metric] = m
	}
	var empty []string
	for _, name := range requested {
		m, ok := byName[name]
		if !ok || (len(m.BreakdownValues) == 0 && (m.Value == nil || *m.Value == 0)) {
			empty = append(empty, name)
		}
	}
	return empty
}
