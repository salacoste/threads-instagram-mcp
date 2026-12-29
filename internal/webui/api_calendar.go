package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
)

type calendarItem struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind"` // "draft" | "operation"
	Platform      string            `json:"platform"`
	Account       string            `json:"account,omitempty"`
	Title         string            `json:"title,omitempty"`
	Status        string            `json:"status,omitempty"`
	Phase         string            `json:"phase,omitempty"`
	OpKind        string            `json:"op_kind,omitempty"`
	SafetyClass   string            `json:"safety_class,omitempty"`
	PayloadDigest string            `json:"payload_digest,omitempty"`
	ScheduledAt   string            `json:"scheduled_at,omitempty"`
	Preview       untrustedEnvelope `json:"preview"`
	LintOK        *bool             `json:"lint_ok,omitempty"`
	LintWarnings  int               `json:"lint_warnings,omitempty"`
	LintErrors    int               `json:"lint_errors,omitempty"`
}

func (s *Server) handleCalendarGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	now := s.clk.Now().UTC()
	from := now.Add(-7 * 24 * time.Hour)
	to := now.Add(30 * 24 * time.Hour)

	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "from must be RFC3339")
			return
		}
		from = parsed.UTC()
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "to must be RFC3339")
			return
		}
		to = parsed.UTC()
	}

	accountFilter := strings.TrimSpace(r.URL.Query().Get("account"))
	platformFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	tz := strings.TrimSpace(r.URL.Query().Get("timezone"))
	if tz == "" {
		tz = "UTC"
	}

	items := make([]calendarItem, 0)
	unscheduledDrafts := make([]calendarItem, 0)

	// 1. Merge local drafts + live lint badges.
	if ds := s.draftsStore(); ds != nil {
		var pFilter drafts.Platform
		if platformFilter == string(drafts.PlatformThreads) || platformFilter == string(drafts.PlatformInstagram) {
			pFilter = drafts.Platform(platformFilter)
		}
		page, err := ds.List(r.Context(), drafts.ListQuery{
			PrincipalID: auth.PrincipalID,
			Platform:    pFilter,
			Account:     accountFilter,
			Limit:       drafts.MaxLimit,
		})
		if err == nil {
			var mg drafts.MediaGetter
			if s.deps.Stager != nil {
				mg = s.deps.Stager
			}
			for _, d := range page.Drafts {
				if d.Status == drafts.StatusPromoted {
					continue
				}
				report := drafts.Lint(r.Context(), drafts.LintInput{
					Platform:    d.Platform,
					PrincipalID: auth.PrincipalID,
					DraftID:     d.ID,
					Payload:     d.Payload,
					Store:       ds,
					Media:       mg,
					Now:         now,
				})
				lintOK := report.OK
				ci := calendarItem{
					ID:           d.ID,
					Kind:         "draft",
					Platform:     string(d.Platform),
					Account:      d.Account,
					Title:        d.Title,
					Status:       string(d.Status),
					ScheduledAt:  d.TargetScheduleAt,
					Preview:      untrustedEnvelope{Text: extractDraftPreviewText(d), Untrusted: false, Source: "local"},
					LintOK:       &lintOK,
					LintWarnings: len(report.Warnings),
					LintErrors:   len(report.Errors),
				}
				if d.TargetScheduleAt == "" {
					unscheduledDrafts = append(unscheduledDrafts, ci)
					continue
				}
				t, parseErr := time.Parse(time.RFC3339, d.TargetScheduleAt)
				if parseErr == nil && !t.UTC().Before(from) && !t.UTC().After(to) {
					items = append(items, ci)
				}
			}
		}
	}

	// 2. Merge principal operations (PREPARED, APPROVED, SCHEDULED, PUBLISHED, FAILED).
	if s.deps.Ops != nil && s.deps.DB != nil {
		page, err := s.deps.Ops.List(r.Context(), auth.PrincipalID, ops.ListFilter{
			Phases: []domain.Phase{
				domain.PREPARED,
				domain.APPROVED,
				domain.SCHEDULED,
				domain.PUBLISHED,
				domain.FAILED,
			},
			Account: accountFilter,
			Limit:   ops.MaxListLimit,
		})
		if err == nil {
			for _, sum := range page.Items {
				op, getErr := s.deps.DB.Operations().Get(r.Context(), sum.OpID)
				if getErr != nil || op.PrincipalID != auth.PrincipalID {
					continue
				}
				plat := platformForOpKind(op.Kind)
				if platformFilter != "" && plat != platformFilter {
					continue
				}
				ts := op.ScheduledAt
				if ts.IsZero() {
					ts = op.CreatedAt
				}
				ts = ts.UTC()
				if ts.Before(from) || ts.After(to) {
					continue
				}
				items = append(items, calendarItem{
					ID:            op.ID,
					Kind:          "operation",
					Platform:      plat,
					Account:       op.AccountID,
					Phase:         string(op.Phase),
					OpKind:        op.Kind,
					SafetyClass:   string(confirm.ClassifyOperation(op)),
					PayloadDigest: op.PayloadDigest,
					ScheduledAt:   ts.Format(time.RFC3339),
					Preview:       untrustedEnvelope{Text: op.PreviewText, Untrusted: true, Source: "meta"},
				})
			}
		}
	}

	// 3. Best-time heatmap slots overlay.
	bestTimes := s.computeCalendarBestTimes(r.Context(), auth.PrincipalID, accountFilter, platformFilter, tz)

	writeJSON(w, http.StatusOK, map[string]any{
		"from":               from.Format(time.RFC3339),
		"to":                 to.Format(time.RFC3339),
		"timezone":           tz,
		"items":              items,
		"unscheduled_drafts": unscheduledDrafts,
		"best_times":         bestTimes,
	})
}

type rescheduleRequest struct {
	Kind           string `json:"kind"` // "draft" | "operation"
	ScheduleAt     string `json:"schedule_at"`
	ExpectedDigest string `json:"expected_digest"`
}

func (s *Server) handleCalendarReschedule(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "item id is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req rescheduleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		if strings.HasPrefix(id, "dft_") {
			kind = "draft"
		} else {
			kind = "operation"
		}
	}

	switch kind {
	case "draft":
		s.rescheduleDraft(w, r, auth, id, req.ScheduleAt)
	case "operation":
		s.rescheduleOperation(w, r, auth, id, req)
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "kind must be 'draft' or 'operation'")
	}
}

func (s *Server) rescheduleDraft(w http.ResponseWriter, r *http.Request, auth authContext, id, rawScheduleAt string) {
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}
	existing, err := ds.Get(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	sched := strings.TrimSpace(rawScheduleAt)
	if sched != "" {
		parsed, pErr := time.Parse(time.RFC3339, sched)
		if pErr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "schedule_at must be a valid RFC3339 timestamp")
			return
		}
		sched = parsed.UTC().Format(time.RFC3339)
	}

	existing.PrincipalID = auth.PrincipalID
	existing.TargetScheduleAt = sched
	updated, err := ds.Save(r.Context(), existing)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "draft.updated", map[string]any{
		"draft_id":           updated.ID,
		"target_schedule_at": updated.TargetScheduleAt,
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"id":                 updated.ID,
		"kind":               "draft",
		"target_schedule_at": updated.TargetScheduleAt,
		"draft":              updated,
	})
}

func (s *Server) rescheduleOperation(w http.ResponseWriter, r *http.Request, auth authContext, opID string, req rescheduleRequest) {
	// Rescheduling a live SCHEDULED operation mints a new ScheduledGrant -> requires human cookie session + CSRF.
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "rescheduling scheduled operations requires an authenticated human browser session")
		return
	}
	if s.deps.StudioDecider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "studio decider is not configured")
		return
	}

	rawSched := strings.TrimSpace(req.ScheduleAt)
	if rawSched == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "schedule_at is required")
		return
	}
	runAt, err := time.Parse(time.RFC3339, rawSched)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "schedule_at must be a valid RFC3339 timestamp")
		return
	}

	updatedOp, jobID, err := s.deps.StudioDecider.Decide(r.Context(), confirm.StudioDecision{
		OpID:           opID,
		PrincipalID:    auth.PrincipalID,
		SessionID:      auth.SessionID,
		ExpectedDigest: strings.TrimSpace(req.ExpectedDigest),
		Decision:       "reschedule",
		ScheduleAt:     runAt.UTC(),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "op.updated", map[string]any{
		"op_id":        updatedOp.ID,
		"phase":        string(updatedOp.Phase),
		"scheduled_at": updatedOp.ScheduledAt.UTC().Format(time.RFC3339),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"id":           updatedOp.ID,
		"kind":         "operation",
		"phase":        string(updatedOp.Phase),
		"scheduled_at": updatedOp.ScheduledAt.UTC().Format(time.RFC3339),
		"job_id":       string(jobID),
	})
}

func (s *Server) computeCalendarBestTimes(ctx context.Context, principalID, account, platform, tz string) analytics.BestTimeReport {
	posts := s.loadPrincipalPostsForAnalytics(ctx, principalID, account, platform, 90)
	report, err := analytics.ComputeBestTimes(analytics.BestTimeInput{
		Posts:    posts,
		Timezone: tz,
		TopN:     10,
	})
	if err != nil {
		return analytics.BestTimeReport{Timezone: "UTC", Slots: []analytics.BestTimeSlot{}}
	}
	return report
}

func extractDraftPreviewText(d drafts.Draft) string {
	var raw struct {
		Text    string `json:"text"`
		Caption string `json:"caption"`
	}
	if err := json.Unmarshal(d.Payload, &raw); err == nil {
		if d.Platform == drafts.PlatformInstagram && raw.Caption != "" {
			return raw.Caption
		}
		if raw.Text != "" {
			return raw.Text
		}
		if raw.Caption != "" {
			return raw.Caption
		}
	}
	return d.Title
}
