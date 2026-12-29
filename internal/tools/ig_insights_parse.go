package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
)

// IGInsightsArgs holds validated arguments for ig_get_insights (STORY-24-04).
type IGInsightsArgs struct {
	Account string
	Request instagram.InsightsRequest
}

// ParseIGInsightsArgs parses and validates raw JSON arguments for ig_get_insights.
// Preserves full backward compatibility with v1.0.3 calls (account, media_id, metrics,
// since, until) while validating optional Graph API v22+ parameters (metric_type,
// breakdown, timeframe, period).
func ParseIGInsightsArgs(raw json.RawMessage, now time.Time) (IGInsightsArgs, error) {
	var in struct {
		Account    string   `json:"account"`
		MediaID    string   `json:"media_id"`
		Metrics    []string `json:"metrics"`
		Since      string   `json:"since"`
		Until      string   `json:"until"`
		MetricType string   `json:"metric_type"`
		Breakdown  string   `json:"breakdown"`
		Timeframe  string   `json:"timeframe"`
		Period     string   `json:"period"`
	}

	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return IGInsightsArgs{}, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_get_insights arguments: %v", err))
		}
	}

	since, err := parseIGInsightsDate("since", in.Since)
	if err != nil {
		return IGInsightsArgs{}, err
	}
	until, err := parseIGInsightsDate("until", in.Until)
	if err != nil {
		return IGInsightsArgs{}, err
	}

	req := instagram.InsightsRequest{
		MediaID:    strings.TrimSpace(in.MediaID),
		Metrics:    in.Metrics,
		Since:      since,
		Until:      until,
		MetricType: strings.TrimSpace(in.MetricType),
		Breakdown:  strings.TrimSpace(in.Breakdown),
		Timeframe:  strings.TrimSpace(in.Timeframe),
		Period:     strings.TrimSpace(in.Period),
	}

	validated, err := req.Validate(now)
	if err != nil {
		return IGInsightsArgs{}, err
	}

	return IGInsightsArgs{
		Account: strings.TrimSpace(in.Account),
		Request: validated,
	}, nil
}

func parseIGInsightsDate(field, raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errs.InvalidArgument(field, fmt.Sprintf("%s must be YYYY-MM-DD or RFC3339", field))
}
