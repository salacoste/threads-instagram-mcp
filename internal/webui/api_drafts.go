package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

type draftSaveRequest struct {
	Platform         string          `json:"platform"`
	Account          string          `json:"account"`
	Status           string          `json:"status"`
	Title            string          `json:"title"`
	Payload          json.RawMessage `json:"payload"`
	Tags             []string        `json:"tags"`
	Notes            string          `json:"notes"`
	TargetScheduleAt string          `json:"target_schedule_at"`
}

func (s *Server) handleDraftsList(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}

	limit := drafts.DefaultLimit
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 || n > drafts.MaxLimit {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "limit must be between 1 and 100")
			return
		}
		limit = n
	}

	page, err := ds.List(r.Context(), drafts.ListQuery{
		PrincipalID: auth.PrincipalID,
		Platform:    drafts.Platform(strings.TrimSpace(r.URL.Query().Get("platform"))),
		Status:      drafts.Status(strings.TrimSpace(r.URL.Query().Get("status"))),
		Account:     strings.TrimSpace(r.URL.Query().Get("account")),
		Tag:         strings.TrimSpace(r.URL.Query().Get("tag")),
		Limit:       limit,
		Cursor:      strings.TrimSpace(r.URL.Query().Get("cursor")),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleDraftCreate(w http.ResponseWriter, r *http.Request) {
	s.saveDraft(w, r, "")
}

func (s *Server) handleDraftUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "draft id is required")
		return
	}
	s.saveDraft(w, r, id)
}

func (s *Server) saveDraft(w http.ResponseWriter, r *http.Request, draftID string) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req draftSaveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}

	payload := bytes.TrimSpace(req.Payload)
	if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
		payload = json.RawMessage(`{}`)
	}
	if err := drafts.ValidatePayloadNoSecrets(payload); err != nil {
		writeDomainError(w, err)
		return
	}

	saved, err := ds.Save(r.Context(), drafts.Draft{
		ID:               draftID,
		PrincipalID:      auth.PrincipalID,
		Platform:         drafts.Platform(strings.TrimSpace(req.Platform)),
		Account:          strings.TrimSpace(req.Account),
		Status:           drafts.Status(strings.TrimSpace(req.Status)),
		Title:            req.Title,
		Payload:          payload,
		Tags:             req.Tags,
		Notes:            req.Notes,
		TargetScheduleAt: strings.TrimSpace(req.TargetScheduleAt),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var mg drafts.MediaGetter
	if s.deps.Stager != nil {
		mg = s.deps.Stager
	}
	lintReport := drafts.Lint(r.Context(), drafts.LintInput{
		Platform:    saved.Platform,
		PrincipalID: auth.PrincipalID,
		DraftID:     saved.ID,
		Payload:     saved.Payload,
		Store:       ds,
		Media:       mg,
		Now:         s.clk.Now().UTC(),
	})

	s.publishEvent(auth.PrincipalID, "draft.updated", map[string]any{
		"draft_id": saved.ID,
		"action":   "saved",
	})

	status := http.StatusOK
	if draftID == "" {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{
		"draft": saved,
		"lint":  lintReport,
	})
}

func (s *Server) handleDraftGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	d, err := ds.Get(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleDraftDelete(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	res, err := ds.Delete(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	s.publishEvent(auth.PrincipalID, "draft.updated", map[string]any{
		"draft_id": id,
		"action":   "deleted",
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDraftLint(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	ds := s.draftsStore()
	if ds == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts store is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	d, err := ds.Get(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	payload := d.Payload
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		var body struct {
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			trimmed := bytes.TrimSpace(body.Payload)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				if vErr := drafts.ValidatePayloadNoSecrets(trimmed); vErr != nil {
					writeDomainError(w, vErr)
					return
				}
				payload = trimmed
			}
		}
	}

	var mg drafts.MediaGetter
	if s.deps.Stager != nil {
		mg = s.deps.Stager
	}
	report := drafts.Lint(r.Context(), drafts.LintInput{
		Platform:    d.Platform,
		PrincipalID: auth.PrincipalID,
		DraftID:     d.ID,
		Payload:     payload,
		Store:       ds,
		Media:       mg,
		Now:         s.clk.Now().UTC(),
	})
	writeJSON(w, http.StatusOK, report)
}

// handleDraftPromote creates a PREPARED operation from a draft so the human can review
// and confirm it in the Approvals inbox. It NEVER publishes directly.
func (s *Server) handleDraftPromote(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	ds := s.draftsStore()
	if ds == nil || s.deps.Ops == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "drafts or ops service is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	d, err := ds.Get(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		Account    string `json:"account"`
		ScheduleAt string `json:"schedule_at"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	account := strings.TrimSpace(req.Account)
	if account == "" {
		account = d.Account
	}
	sched := strings.TrimSpace(req.ScheduleAt)
	if sched == "" {
		sched = d.TargetScheduleAt
	}
	if sched != "" {
		parsed, pErr := time.Parse(time.RFC3339, sched)
		if pErr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "schedule_at must be a valid RFC3339 timestamp")
			return
		}
		if d.Platform == drafts.PlatformThreads {
			if err := ops.ValidateScheduleAt(s.clk.Now().UTC(), parsed.UTC()); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		sched = parsed.UTC().Format(time.RFC3339)
	}

	var (
		intent  domain.Intent
		preview string
	)
	switch d.Platform {
	case drafts.PlatformThreads:
		var dto tools.PostDTO
		if err := json.Unmarshal(d.Payload, &dto); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "draft payload is not valid Threads post JSON")
			return
		}
		if dto.Account == "" && account != "" {
			dto.Account = account
		}
		pi, err := tools.ParsePost(dto)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		intent = pi
		preview = fmt.Sprintf("Threads %s (%s): %s", pi.Kind(), account, pi.Text)
	case drafts.PlatformInstagram:
		var lookup media.Lookup
		if s.deps.Stager != nil {
			lookup = s.deps.Stager.LookupFor(r.Context(), auth.PrincipalID)
		}
		ig, err := tools.ParseIGPublishAt(d.Payload, lookup, s.clk.Now().UTC())
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if ig.Account == "" && account != "" {
			ig.Account = account
		}
		intent = ig
		preview = fmt.Sprintf("Instagram publish (%s): %s", account, ig.Caption)
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "unsupported draft platform")
		return
	}

	op, err := s.deps.Ops.Prepare(r.Context(), ops.PrepareInput{
		Principal: auth.PrincipalID,
		AccountID: account,
		Intent:    intent,
		Preview:   preview,
		Actor:     ops.HumanActor(auth.PrincipalID),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "op.updated", map[string]any{
		"op_id":    op.ID,
		"draft_id": d.ID,
		"phase":    string(op.Phase),
	})

	resp := map[string]any{
		"draft_id":       d.ID,
		"op_id":          op.ID,
		"phase":          string(op.Phase),
		"payload_digest": op.PayloadDigest,
		"preview_text":   op.PreviewText,
	}
	if sched != "" {
		resp["schedule_at"] = sched
	}
	writeJSON(w, http.StatusCreated, resp)
}
