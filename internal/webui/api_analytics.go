package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

type growthPoint struct {
	Date         string `json:"date"`
	Followers    int    `json:"followers"`
	ViewsOrReach int    `json:"views_or_reach"`
	Interactions int    `json:"interactions"`
}

func (s *Server) handleAnalyticsGrowth(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	store := s.analyticsStore()
	if store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "analytics store is not configured")
		return
	}

	days := 30
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 365 {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "days must be between 1 and 365")
			return
		}
		days = n
	}
	topN := analytics.DefaultTopN
	if raw := strings.TrimSpace(r.URL.Query().Get("top_n")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > analytics.MaxTopN {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "top_n must be between 1 and 20")
			return
		}
		topN = n
	}

	accountFilter := strings.TrimSpace(r.URL.Query().Get("account"))
	platformFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))

	now := s.clk.Now().UTC()
	curStart := now.Add(-time.Duration(days) * 24 * time.Hour)
	prevStart := curStart.Add(-time.Duration(days) * 24 * time.Hour)

	targets := s.listPrincipalAccounts(r.Context(), auth.PrincipalID, accountFilter, platformFilter)
	var (
		selected  analytics.AccountTarget
		curSnaps  []analytics.Snapshot
		prevSnaps []analytics.Snapshot
	)
	if len(targets) > 0 {
		selected = targets[0]
		if cs, err := store.ListRange(r.Context(), auth.PrincipalID, selected.AccountID, selected.Platform, curStart, now); err == nil {
			curSnaps = cs
		}
		if ps, err := store.ListRange(r.Context(), auth.PrincipalID, selected.AccountID, selected.Platform, prevStart, curStart.Add(-time.Nanosecond)); err == nil {
			prevSnaps = ps
		}
	}

	report := analytics.ComputeGrowthReport(analytics.GrowthInput{
		Account:             selected,
		CurrentPeriodStart:  curStart,
		CurrentPeriodEnd:    now,
		PreviousPeriodStart: prevStart,
		PreviousPeriodEnd:   curStart,
		CurrentSnapshots:    curSnaps,
		PreviousSnapshots:   prevSnaps,
		TopN:                topN,
	})

	series := make([]growthPoint, 0, len(curSnaps))
	for _, sn := range curSnaps {
		views := sn.PeriodMetrics["views"]
		if views == 0 {
			views = sn.PeriodMetrics["reach"]
		}
		inter := sn.PeriodMetrics["total_interactions"]
		series = append(series, growthPoint{
			Date:         sn.CapturedAt.UTC().Format("2006-01-02"),
			Followers:    sn.FollowersCount,
			ViewsOrReach: views,
			Interactions: inter,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"accounts": targets,
		"report":   report,
		"series":   series,
	})
}

func (s *Server) handleAnalyticsBestTime(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.analyticsStore() == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "analytics store is not configured")
		return
	}

	tz := strings.TrimSpace(r.URL.Query().Get("timezone"))
	if tz == "" {
		tz = "UTC"
	}
	topN := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("top_n")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > analytics.MaxTopN {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "top_n must be between 1 and 20")
			return
		}
		topN = n
	}

	accountFilter := strings.TrimSpace(r.URL.Query().Get("account"))
	platformFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	posts := s.loadPrincipalPostsForAnalytics(r.Context(), auth.PrincipalID, accountFilter, platformFilter, 90)

	report, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:    posts,
		Timezone: tz,
		TopN:     topN,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	heatmap := buildBestTimeHeatmap(posts, tz)

	writeJSON(w, http.StatusOK, map[string]any{
		"report":  report,
		"heatmap": heatmap,
	})
}

func (s *Server) handleAnalyticsMediaKit(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	store := s.analyticsStore()
	if store == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "analytics store is not configured")
		return
	}

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "json"
	}
	switch format {
	case "json", "markdown", "pdf":
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "format must be json, markdown, or pdf")
		return
	}

	creatorName := strings.TrimSpace(r.URL.Query().Get("creator_name"))
	now := s.clk.Now().UTC()
	since30 := now.Add(-30 * 24 * time.Hour)
	since90 := now.Add(-90 * 24 * time.Hour)

	targets := s.listPrincipalAccounts(r.Context(), auth.PrincipalID, "", "")
	acctInputs := make([]analytics.MediaKitAccountInput, 0, len(targets))
	for _, tgt := range targets {
		snaps90, err := store.ListRange(r.Context(), auth.PrincipalID, tgt.AccountID, tgt.Platform, since90, now)
		if err != nil || len(snaps90) == 0 {
			continue
		}
		latest := snaps90[len(snaps90)-1]
		posts90 := collectUniqueMediaMetrics(snaps90)
		var posts30 []analytics.MediaMetric
		for _, p := range posts90 {
			if p.Timestamp.IsZero() || !p.Timestamp.Before(since30) {
				posts30 = append(posts30, p)
			}
		}
		acctInputs = append(acctInputs, analytics.MediaKitAccountInput{
			Account:        tgt,
			FollowersCount: latest.FollowersCount,
			MediaCount:     latest.MediaCount,
			Posts30d:       posts30,
			Posts90d:       posts90,
		})
	}

	kit := analytics.BuildMediaKit(analytics.MediaKitInput{
		CreatorName:     creatorName,
		Accounts:        acctInputs,
		GeneratedAt:     now,
		IncludeMarkdown: format != "pdf",
	})

	switch format {
	case "pdf":
		if s.deps.PDFRenderer == nil {
			writeJSONError(w, http.StatusNotImplemented, "pdf_unavailable", "PDF media kit renderer is not configured")
			return
		}
		pdfBytes, err := s.deps.PDFRenderer.RenderMediaKitPDF(r.Context(), kit)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="media-kit.pdf"`)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pdfBytes)
	case "markdown":
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(kit.Markdown))
	default:
		writeJSON(w, http.StatusOK, kit)
	}
}

func (s *Server) handleAnalyticsSnapshot(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	if s.deps.Jobs == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "job scheduler is not configured")
		return
	}

	var req struct {
		Account  string `json:"account"`
		Platform string `json:"platform"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	payload, err := json.Marshal(map[string]any{
		"principal_id": auth.PrincipalID,
		"account":      strings.TrimSpace(req.Account),
		"platform":     strings.TrimSpace(req.Platform),
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "failed to encode snapshot job")
		return
	}

	jobID, err := s.deps.Jobs.Enqueue(r.Context(), jobs.Job{
		Kind:        jobs.Kind(analytics.JobKindAnalyticsSnapshot),
		PayloadJSON: payload,
	}, s.clk.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "analytics.updated", map[string]any{
		"job_id": string(jobID),
		"status": "queued",
	})

	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued": true,
		"job_id": string(jobID),
	})
}

func (s *Server) listPrincipalAccounts(ctx context.Context, principalID, accountFilter, platformFilter string) []analytics.AccountTarget {
	if s.deps.DB == nil || s.deps.DB.SQL() == nil {
		return nil
	}
	rows, err := s.deps.DB.SQL().QueryContext(ctx, `
		SELECT id, handle, platform, meta_user_id, auth_profile
		FROM accounts
		WHERE principal_id = ? AND status = 'active'
		ORDER BY is_default DESC, id ASC
	`, principalID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []analytics.AccountTarget
	for rows.Next() {
		var tgt analytics.AccountTarget
		if scanErr := rows.Scan(&tgt.AccountID, &tgt.Handle, &tgt.Platform, &tgt.MetaUserID, &tgt.AuthProfile); scanErr != nil {
			continue
		}
		if platformFilter != "" && !strings.EqualFold(tgt.Platform, platformFilter) {
			continue
		}
		if accountFilter != "" && tgt.AccountID != accountFilter && !strings.EqualFold(tgt.Handle, strings.TrimPrefix(accountFilter, "@")) {
			continue
		}
		out = append(out, tgt)
	}
	return out
}

func (s *Server) loadPrincipalPostsForAnalytics(ctx context.Context, principalID, accountFilter, platformFilter string, days int) []analytics.MediaMetric {
	store := s.analyticsStore()
	if store == nil {
		return nil
	}
	now := s.clk.Now().UTC()
	since := now.Add(-time.Duration(days) * 24 * time.Hour)
	targets := s.listPrincipalAccounts(ctx, principalID, accountFilter, platformFilter)
	var allSnaps []analytics.Snapshot
	for _, tgt := range targets {
		snaps, err := store.ListRange(ctx, principalID, tgt.AccountID, tgt.Platform, since, now)
		if err == nil {
			allSnaps = append(allSnaps, snaps...)
		}
	}
	return collectUniqueMediaMetrics(allSnaps)
}

func collectUniqueMediaMetrics(snaps []analytics.Snapshot) []analytics.MediaMetric {
	byKey := make(map[string]analytics.MediaMetric)
	for _, sn := range snaps {
		for _, m := range sn.MediaMetrics {
			if m.Platform == "" {
				m.Platform = sn.Platform
			}
			key := m.Platform + ":" + m.ID
			byKey[key] = m
		}
	}
	out := make([]analytics.MediaMetric, 0, len(byKey))
	for _, m := range byKey {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.After(out[j].Timestamp)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func buildBestTimeHeatmap(posts []analytics.MediaMetric, tz string) [7][24]float64 {
	var grid [7][24]float64
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	var counts [7][24]int
	var maxAvg float64
	for _, p := range posts {
		if p.Timestamp.IsZero() {
			continue
		}
		local := p.Timestamp.In(loc)
		d := int(local.Weekday())
		h := local.Hour()
		grid[d][h] += p.EngagementRate()
		counts[d][h]++
	}
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			if counts[d][h] > 0 {
				grid[d][h] /= float64(counts[d][h])
				if grid[d][h] > maxAvg {
					maxAvg = grid[d][h]
				}
			}
		}
	}
	if maxAvg > 0 {
		for d := 0; d < 7; d++ {
			for h := 0; h < 24; h++ {
				grid[d][h] = grid[d][h] / maxAvg
			}
		}
	}
	return grid
}
