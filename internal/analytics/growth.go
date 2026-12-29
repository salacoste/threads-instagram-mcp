package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// SnapshotCoverageFull indicates both current and previous comparison windows have snapshot data.
	SnapshotCoverageFull = "full"
	// SnapshotCoveragePartial indicates only partial snapshot data is available (e.g., missing prior window).
	SnapshotCoveragePartial = "partial"
	// SnapshotCoverageNone indicates no persisted snapshots were found in either window.
	SnapshotCoverageNone = "none"
)

// GrowthInput supplies snapshots and post metrics for ComputeGrowthReport.
type GrowthInput struct {
	Account             AccountTarget
	CurrentPeriodStart  time.Time
	CurrentPeriodEnd    time.Time
	PreviousPeriodStart time.Time
	PreviousPeriodEnd   time.Time
	CurrentSnapshots    []Snapshot
	PreviousSnapshots   []Snapshot
	Posts               []MediaMetric
	TopN                int
	IncludeMarkdown     bool
}

// GrowthReport is the deterministic output of ComputeGrowthReport.
type GrowthReport struct {
	Account               string        `json:"account"`
	Platform              string        `json:"platform"`
	PeriodStart           string        `json:"period_start,omitempty"`
	PeriodEnd             string        `json:"period_end,omitempty"`
	SnapshotCoverage      string        `json:"snapshot_coverage"`
	CoverageNote          string        `json:"coverage_note,omitempty"`
	FollowersStart        int           `json:"followers_start"`
	FollowersEnd          int           `json:"followers_end"`
	FollowersDelta        int           `json:"followers_delta"`
	FollowersPct          float64       `json:"followers_pct"`
	ViewsOrReachCurrent   int           `json:"views_or_reach_current"`
	ViewsOrReachPrevious  int           `json:"views_or_reach_previous"`
	ViewsOrReachDelta     int           `json:"views_or_reach_delta"`
	ViewsOrReachPct       float64       `json:"views_or_reach_pct"`
	InteractionsCurrent   int           `json:"interactions_current"`
	InteractionsPrevious  int           `json:"interactions_previous"`
	InteractionsDelta     int           `json:"interactions_delta"`
	InteractionsPct       float64       `json:"interactions_pct"`
	OverallEngagementRate float64       `json:"overall_engagement_rate"`
	PostingCadencePerWeek float64       `json:"posting_cadence_per_week"`
	FormatBreakdown       []FormatStats `json:"format_breakdown"`
	TopPosts              []RankedPost  `json:"top_posts"`
	BottomPosts           []RankedPost  `json:"bottom_posts"`
	Markdown              string        `json:"markdown,omitempty"`
}

// NormalizeTopN clamps topN to [1, MaxTopN], defaulting <= 0 to DefaultTopN (5).
func NormalizeTopN(topN int) int {
	if topN <= 0 {
		return DefaultTopN
	}
	if topN > MaxTopN {
		return MaxTopN
	}
	return topN
}

// ComputeGrowthReport computes period-over-period growth deltas, zero-guarded engagement rates,
// top/bottom post rankings by engagement rate, format breakdown, and posting cadence.
func ComputeGrowthReport(in GrowthInput) GrowthReport {
	topN := NormalizeTopN(in.TopN)

	curSnaps := sortedSnapshots(in.CurrentSnapshots)
	prevSnaps := sortedSnapshots(in.PreviousSnapshots)

	report := GrowthReport{
		Account:         in.Account.Handle,
		Platform:        in.Account.Platform,
		FormatBreakdown: []FormatStats{},
		TopPosts:        []RankedPost{},
		BottomPosts:     []RankedPost{},
	}
	if !in.CurrentPeriodStart.IsZero() {
		report.PeriodStart = in.CurrentPeriodStart.UTC().Format(time.RFC3339)
	}
	if !in.CurrentPeriodEnd.IsZero() {
		report.PeriodEnd = in.CurrentPeriodEnd.UTC().Format(time.RFC3339)
	}

	// Determine snapshot coverage and compute period-over-period deltas.
	switch {
	case len(curSnaps) == 0 && len(prevSnaps) == 0:
		report.SnapshotCoverage = SnapshotCoverageNone
		report.CoverageNote = "No historical analytics snapshots found for this period. Run analytics_snapshot regularly to enable period-over-period deltas."
	case len(curSnaps) > 0 && len(prevSnaps) > 0:
		report.SnapshotCoverage = SnapshotCoverageFull
	default:
		report.SnapshotCoverage = SnapshotCoveragePartial
		if len(prevSnaps) == 0 {
			report.CoverageNote = "Only current-period snapshots are available; previous-period comparison baseline is missing. Capture snapshots over time for full period-over-period deltas."
		} else {
			report.CoverageNote = "Only previous-period snapshots are available; capture a current snapshot with analytics_snapshot to compute up-to-date deltas."
		}
	}

	if len(curSnaps) > 0 {
		latestCur := curSnaps[len(curSnaps)-1]
		report.FollowersEnd = latestCur.FollowersCount
		if len(prevSnaps) > 0 {
			latestPrev := prevSnaps[len(prevSnaps)-1]
			report.FollowersStart = latestPrev.FollowersCount
		} else {
			report.FollowersStart = curSnaps[0].FollowersCount
		}
		report.FollowersDelta = report.FollowersEnd - report.FollowersStart
		report.FollowersPct = safeDeltaPct(report.FollowersEnd, report.FollowersStart)

		report.ViewsOrReachCurrent = extractSnapshotViewsOrReach(latestCur)
		report.InteractionsCurrent = extractSnapshotInteractions(latestCur)
	}
	if len(prevSnaps) > 0 {
		latestPrev := prevSnaps[len(prevSnaps)-1]
		if len(curSnaps) == 0 {
			report.FollowersStart = latestPrev.FollowersCount
		}
		report.ViewsOrReachPrevious = extractSnapshotViewsOrReach(latestPrev)
		report.InteractionsPrevious = extractSnapshotInteractions(latestPrev)
	}

	if len(curSnaps) > 0 && len(prevSnaps) > 0 {
		report.ViewsOrReachDelta = report.ViewsOrReachCurrent - report.ViewsOrReachPrevious
		report.ViewsOrReachPct = safeDeltaPct(report.ViewsOrReachCurrent, report.ViewsOrReachPrevious)
		report.InteractionsDelta = report.InteractionsCurrent - report.InteractionsPrevious
		report.InteractionsPct = safeDeltaPct(report.InteractionsCurrent, report.InteractionsPrevious)
	}

	// Collect posts: explicit in.Posts take precedence; otherwise use latest current snapshot's media metrics.
	posts := in.Posts
	if len(posts) == 0 && len(curSnaps) > 0 {
		posts = curSnaps[len(curSnaps)-1].MediaMetrics
	}

	// Normalize platform on posts if omitted.
	normalizedPosts := make([]MediaMetric, 0, len(posts))
	totalViews := 0
	totalInteractions := 0
	for _, p := range posts {
		if p.Platform == "" {
			p.Platform = in.Account.Platform
		}
		normalizedPosts = append(normalizedPosts, p)
		totalViews += p.EffectiveReachOrViews()
		totalInteractions += p.EffectiveInteractions()
	}

	// Overall engagement rate: prefer post-level totals when available, else snapshot totals.
	if totalViews > 0 {
		report.OverallEngagementRate = safeRate(totalInteractions, totalViews)
	} else {
		report.OverallEngagementRate = safeRate(report.InteractionsCurrent, report.ViewsOrReachCurrent)
	}

	report.FormatBreakdown = computeFormatBreakdown(normalizedPosts)
	report.TopPosts, report.BottomPosts = rankPosts(normalizedPosts, topN)
	report.PostingCadencePerWeek = computePostingCadence(normalizedPosts, in.CurrentPeriodStart, in.CurrentPeriodEnd)

	if in.IncludeMarkdown {
		report.Markdown = renderGrowthMarkdown(report)
	}
	return report
}

func sortedSnapshots(in []Snapshot) []Snapshot {
	if len(in) == 0 {
		return nil
	}
	out := make([]Snapshot, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CapturedAt.Equal(out[j].CapturedAt) {
			return out[i].CapturedAt.Before(out[j].CapturedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func extractSnapshotViewsOrReach(snap Snapshot) int {
	if strings.EqualFold(snap.Platform, PlatformInstagram) {
		if v := snap.PeriodMetrics["reach"]; v > 0 {
			return v
		}
		if v := snap.PeriodMetrics["views"]; v > 0 {
			return v
		}
	} else {
		if v := snap.PeriodMetrics["views"]; v > 0 {
			return v
		}
		if v := snap.PeriodMetrics["reach"]; v > 0 {
			return v
		}
	}
	sum := 0
	for _, m := range snap.MediaMetrics {
		if m.Platform == "" {
			m.Platform = snap.Platform
		}
		sum += m.EffectiveReachOrViews()
	}
	return sum
}

func extractSnapshotInteractions(snap Snapshot) int {
	if v := snap.PeriodMetrics["total_interactions"]; v > 0 {
		return v
	}
	pmSum := snap.PeriodMetrics["likes"] +
		snap.PeriodMetrics["comments"] +
		snap.PeriodMetrics["replies"] +
		snap.PeriodMetrics["reposts"] +
		snap.PeriodMetrics["quotes"] +
		snap.PeriodMetrics["shares"] +
		snap.PeriodMetrics["saves"] +
		snap.PeriodMetrics["saved"]
	if pmSum > 0 {
		return pmSum
	}
	sum := 0
	for _, m := range snap.MediaMetrics {
		sum += m.EffectiveInteractions()
	}
	return sum
}

func computeFormatBreakdown(posts []MediaMetric) []FormatStats {
	if len(posts) == 0 {
		return []FormatStats{}
	}
	type acc struct {
		count        int
		views        int
		interactions int
		rateSum      float64
	}
	byFmt := make(map[string]*acc)
	for _, p := range posts {
		f := p.NormalizedFormat()
		a := byFmt[f]
		if a == nil {
			a = &acc{}
			byFmt[f] = a
		}
		a.count++
		a.views += p.EffectiveReachOrViews()
		a.interactions += p.EffectiveInteractions()
		a.rateSum += p.EngagementRate()
	}

	out := make([]FormatStats, 0, len(byFmt))
	for f, a := range byFmt {
		out = append(out, FormatStats{
			Format:            f,
			Count:             a.count,
			AvgViewsOrReach:   round4(float64(a.views) / float64(a.count)),
			AvgInteractions:   round4(float64(a.interactions) / float64(a.count)),
			AvgEngagementRate: round6(a.rateSum / float64(a.count)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AvgEngagementRate != out[j].AvgEngagementRate {
			return out[i].AvgEngagementRate > out[j].AvgEngagementRate
		}
		return out[i].Format < out[j].Format
	})
	return out
}

func rankPosts(posts []MediaMetric, topN int) (top []RankedPost, bottom []RankedPost) {
	if len(posts) == 0 {
		return []RankedPost{}, []RankedPost{}
	}
	ranked := make([]RankedPost, 0, len(posts))
	for _, p := range posts {
		ts := ""
		if !p.Timestamp.IsZero() {
			ts = p.Timestamp.UTC().Format(time.RFC3339)
		}
		ranked = append(ranked, RankedPost{
			ID:             p.ID,
			Platform:       p.Platform,
			Format:         p.NormalizedFormat(),
			Timestamp:      ts,
			Permalink:      p.Permalink,
			Caption:        SanitizeTableCell(p.Caption, DefaultCaptionMaxRunes),
			ViewsOrReach:   p.EffectiveReachOrViews(),
			Interactions:   p.EffectiveInteractions(),
			EngagementRate: p.EngagementRate(),
		})
	}

	// Sort strictly by EngagementRate descending (tie-break: Interactions desc, ID asc).
	desc := make([]RankedPost, len(ranked))
	copy(desc, ranked)
	sort.Slice(desc, func(i, j int) bool {
		if desc[i].EngagementRate != desc[j].EngagementRate {
			return desc[i].EngagementRate > desc[j].EngagementRate
		}
		if desc[i].Interactions != desc[j].Interactions {
			return desc[i].Interactions > desc[j].Interactions
		}
		return desc[i].ID < desc[j].ID
	})

	limit := topN
	if limit > len(desc) {
		limit = len(desc)
	}
	top = desc[:limit]

	// Bottom posts: lowest engagement rate first (tie-break: Interactions asc, ID asc).
	asc := make([]RankedPost, len(ranked))
	copy(asc, ranked)
	sort.Slice(asc, func(i, j int) bool {
		if asc[i].EngagementRate != asc[j].EngagementRate {
			return asc[i].EngagementRate < asc[j].EngagementRate
		}
		if asc[i].Interactions != asc[j].Interactions {
			return asc[i].Interactions < asc[j].Interactions
		}
		return asc[i].ID < asc[j].ID
	})
	bottom = asc[:limit]

	return top, bottom
}

func computePostingCadence(posts []MediaMetric, start, end time.Time) float64 {
	if len(posts) == 0 {
		return 0.0
	}
	count := 0
	var minTS, maxTS time.Time
	hasWindow := !start.IsZero() && !end.IsZero() && end.After(start)

	for _, p := range posts {
		if hasWindow {
			if !p.Timestamp.IsZero() && (p.Timestamp.Before(start) || p.Timestamp.After(end)) {
				continue
			}
			count++
		} else {
			count++
			if !p.Timestamp.IsZero() {
				if minTS.IsZero() || p.Timestamp.Before(minTS) {
					minTS = p.Timestamp
				}
				if maxTS.IsZero() || p.Timestamp.After(maxTS) {
					maxTS = p.Timestamp
				}
			}
		}
	}
	if count == 0 {
		return 0.0
	}

	var span time.Duration
	if hasWindow {
		span = end.Sub(start)
	} else if !minTS.IsZero() && maxTS.After(minTS) {
		span = maxTS.Sub(minTS)
	} else {
		span = 7 * 24 * time.Hour
	}

	weeks := span.Hours() / (7.0 * 24.0)
	if weeks <= 0 {
		return 0.0
	}
	return round4(float64(count) / weeks)
}

func renderGrowthMarkdown(r GrowthReport) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "# Growth Report — @%s (%s)\n\n", SanitizeMarkdownText(r.Account, 64), r.Platform)
	if r.PeriodStart != "" && r.PeriodEnd != "" {
		_, _ = fmt.Fprintf(&b, "- **Period:** %s to %s\n", r.PeriodStart, r.PeriodEnd)
	}
	_, _ = fmt.Fprintf(&b, "- **Snapshot Coverage:** `%s`\n", r.SnapshotCoverage)
	if r.CoverageNote != "" {
		_, _ = fmt.Fprintf(&b, "- **Note:** %s\n", r.CoverageNote)
	}
	_, _ = fmt.Fprintf(&b, "- **Followers:** %d -> %d (%+d, %.2f%%)\n", r.FollowersStart, r.FollowersEnd, r.FollowersDelta, r.FollowersPct)
	_, _ = fmt.Fprintf(&b, "- **Views / Reach:** %d (delta %+d, %.2f%%)\n", r.ViewsOrReachCurrent, r.ViewsOrReachDelta, r.ViewsOrReachPct)
	_, _ = fmt.Fprintf(&b, "- **Interactions:** %d (delta %+d, %.2f%%)\n", r.InteractionsCurrent, r.InteractionsDelta, r.InteractionsPct)
	_, _ = fmt.Fprintf(&b, "- **Overall Engagement Rate:** %.2f%%\n", r.OverallEngagementRate*100)
	_, _ = fmt.Fprintf(&b, "- **Posting Cadence:** %.2f posts/week\n", r.PostingCadencePerWeek)

	if len(r.FormatBreakdown) > 0 {
		b.WriteString("\n## Format Breakdown\n\n")
		b.WriteString("| Format | Posts | Avg Views/Reach | Avg Interactions | Avg Engagement |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		for _, f := range r.FormatBreakdown {
			_, _ = fmt.Fprintf(&b, "| %s | %d | %.1f | %.1f | %.2f%% |\n",
				SanitizeTableCell(f.Format, 32), f.Count, f.AvgViewsOrReach, f.AvgInteractions, f.AvgEngagementRate*100)
		}
	}

	if len(r.TopPosts) > 0 {
		b.WriteString("\n## Top Posts\n\n")
		b.WriteString("| ID | Format | Views/Reach | Interactions | Engagement | Caption |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | --- |\n")
		for _, p := range r.TopPosts {
			_, _ = fmt.Fprintf(&b, "| %s | %s | %d | %d | %.2f%% | %s |\n",
				SanitizeTableCell(p.ID, 48),
				SanitizeTableCell(p.Format, 24),
				p.ViewsOrReach,
				p.Interactions,
				p.EngagementRate*100,
				WrapUntrustedCaption(p.Caption, DefaultCaptionMaxRunes),
			)
		}
	}

	return b.String()
}
