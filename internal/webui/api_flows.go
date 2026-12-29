package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
)

const (
	defaultFlowHourlyCap = 200
	maxFlowHourlyCap     = 700
	defaultSessionLimit  = 50
	maxSessionLimit      = 200
)

// CRMRouteConfig controls double opt-in gating and readonly enforcement for CRM Web Studio routes.
type CRMRouteConfig struct {
	EnableIGDM     bool
	EnableIGAutoDM bool
	ReadOnly       bool
}

func (c CRMRouteConfig) enabled() bool {
	return c.EnableIGDM && c.EnableIGAutoDM
}

// CRMFlow represents a versioned multi-step Instagram DM flow returned by the Web Studio REST API.
type CRMFlow struct {
	ID             string          `json:"id"`
	PrincipalID    string          `json:"principal_id,omitempty"`
	AccountID      string          `json:"account_id"`
	Name           string          `json:"name"`
	TriggerKind    string          `json:"trigger_kind"`
	TriggerConfig  json.RawMessage `json:"trigger_config,omitempty"`
	Enabled        bool            `json:"enabled"`
	HourlyCap      int             `json:"hourly_cap"`
	CurrentVersion int             `json:"current_version"`
	EntryNodeID    string          `json:"entry_node_id"`
	PendingOpID    string          `json:"pending_op_id,omitempty"`
	DAG            json.RawMessage `json:"dag"`
	StatsStarted   int64           `json:"stats_started"`
	StatsCompleted int64           `json:"stats_completed"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
}

// CRMFlowUpsert carries the fields for creating or updating a DM flow.
type CRMFlowUpsert struct {
	AccountID     string          `json:"account_id"`
	Name          string          `json:"name"`
	TriggerKind   string          `json:"trigger_kind"`
	TriggerConfig json.RawMessage `json:"trigger_config,omitempty"`
	HourlyCap     int             `json:"hourly_cap"`
	EntryNodeID   string          `json:"entry_node_id"`
	PendingOpID   string          `json:"pending_op_id,omitempty"`
	DAG           json.RawMessage `json:"dag"`
}

// CRMFlowValidationIssue is a single static DAG lint error or warning.
type CRMFlowValidationIssue struct {
	NodeID   string `json:"node_id,omitempty"`
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// CRMFlowValidationResult is the outcome of static DAG validation.
type CRMFlowValidationResult struct {
	Valid  bool                     `json:"valid"`
	Issues []CRMFlowValidationIssue `json:"issues"`
}

// CRMFlowSimEvent is a single mock event fed to the dry-run flow simulator.
type CRMFlowSimEvent struct {
	Kind          string `json:"kind"`
	Text          string `json:"text,omitempty"`
	Payload       string `json:"payload,omitempty"`
	OffsetSeconds int    `json:"offset_seconds,omitempty"`
}

// CRMFlowSimStep is a single state transition produced by the dry-run simulator.
type CRMFlowSimStep struct {
	Step            int                `json:"step"`
	NodeID          string             `json:"node_id"`
	NodeType        string             `json:"node_type"`
	Status          string             `json:"status"`
	OutboundPreview *untrustedEnvelope `json:"outbound_preview,omitempty"`
	PolicyCheck     string             `json:"policy_check,omitempty"`
	TagsAdded       []string           `json:"tags_added,omitempty"`
	WebhookPayload  json.RawMessage    `json:"webhook_payload,omitempty"`
	Error           string             `json:"error,omitempty"`
}

// CRMFlowSimResult is the pure dry-run simulation trace (always 0 Meta and 0 outbox HTTP calls).
type CRMFlowSimResult struct {
	FinalStatus     string            `json:"final_status"`
	Steps           []CRMFlowSimStep  `json:"steps"`
	WebhookJSON     []json.RawMessage `json:"webhook_json,omitempty"`
	MetaCalls       int               `json:"meta_calls"`
	OutboxHTTPCalls int               `json:"outbox_http_calls"`
}

// CRMFlowSession summarizes an active or recent DM flow session with PII masked by default.
type CRMFlowSession struct {
	ID              string            `json:"id"`
	FlowID          string            `json:"flow_id"`
	FlowVersion     int               `json:"flow_version"`
	ContactID       string            `json:"contact_id"`
	ContactHandle   untrustedEnvelope `json:"contact_handle"`
	MaskedEmail     string            `json:"masked_email,omitempty"`
	CurrentNodeID   string            `json:"current_node_id"`
	Status          string            `json:"status"`
	WindowExpiresAt string            `json:"window_expires_at,omitempty"`
	LastInboundAt   string            `json:"last_inbound_at,omitempty"`
	UpdatedAt       string            `json:"updated_at"`
}

// CRMFlowService is the narrow port interface consumed by the Web Studio flow builder API.
// Implemented via a thin adapter in internal/app without importing internal/crm here.
type CRMFlowService interface {
	ListFlows(ctx context.Context, principalID string) ([]CRMFlow, error)
	GetFlow(ctx context.Context, principalID, flowID string) (CRMFlow, error)
	CreateFlow(ctx context.Context, principalID string, in CRMFlowUpsert) (CRMFlow, error)
	UpdateFlow(ctx context.Context, principalID, flowID string, in CRMFlowUpsert) (CRMFlow, error)
	DeleteFlow(ctx context.Context, principalID, flowID string) error
	ValidateFlow(ctx context.Context, principalID, flowID string, dag json.RawMessage) (CRMFlowValidationResult, error)
	SimulateFlow(ctx context.Context, principalID, flowID string, dag json.RawMessage, events []CRMFlowSimEvent) (CRMFlowSimResult, error)
	SetFlowEnabled(ctx context.Context, principalID, flowID string, enabled bool) (CRMFlow, error)
	ListFlowSessions(ctx context.Context, principalID, flowID string, limit int) ([]CRMFlowSession, error)
}

type crmFlowHandlers struct {
	srv *Server
	svc CRMFlowService
	cfg CRMRouteConfig
}

// RegisterCRMFlowRoutes attaches the /api/v1/flows* REST endpoints to mux using the Server's
// security headers, cookie/Bearer auth middleware, CSRF protection, and StudioDecider.
// When !(cfg.EnableIGDM && cfg.EnableIGAutoDM) or svc == nil, all routes fail closed with 404.
func (s *Server) RegisterCRMFlowRoutes(mux *http.ServeMux, svc CRMFlowService, cfg CRMRouteConfig) {
	if s == nil || mux == nil {
		return
	}
	h := &crmFlowHandlers{srv: s, svc: svc, cfg: cfg}
	wrap := func(fn http.HandlerFunc) http.Handler {
		return s.withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !h.cfg.enabled() || h.svc == nil {
				writeJSONError(w, http.StatusNotFound, "not_found", "CRM DM flows are not enabled")
				return
			}
			s.withAPIAuth(fn).ServeHTTP(w, r)
		}))
	}

	mux.Handle("GET /api/v1/flows", wrap(h.handleList))
	mux.Handle("POST /api/v1/flows", wrap(h.handleCreate))
	mux.Handle("GET /api/v1/flows/{id}", wrap(h.handleGet))
	mux.Handle("PUT /api/v1/flows/{id}", wrap(h.handleUpdate))
	mux.Handle("DELETE /api/v1/flows/{id}", wrap(h.handleDelete))
	mux.Handle("POST /api/v1/flows/{id}/validate", wrap(h.handleValidate))
	mux.Handle("POST /api/v1/flows/{id}/simulate", wrap(h.handleSimulate))
	mux.Handle("POST /api/v1/flows/{id}/toggle", wrap(h.handleToggle))
	mux.Handle("GET /api/v1/flows/{id}/sessions", wrap(h.handleSessions))
}

func (h *crmFlowHandlers) isReadOnly() bool {
	return h.cfg.ReadOnly || h.srv.deps.ReadOnly
}

func (h *crmFlowHandlers) handleList(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	flows, err := h.svc.ListFlows(r.Context(), auth.PrincipalID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if flows == nil {
		flows = []CRMFlow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"flows": flows})
}

func (h *crmFlowHandlers) handleCreate(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	in, errMsg := decodeFlowUpsert(w, r)
	if errMsg != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", errMsg)
		return
	}

	created, err := h.svc.CreateFlow(r.Context(), auth.PrincipalID, in)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	// Newly created flows always start disabled until explicitly toggled by a human.
	created.Enabled = false

	h.srv.publishEvent(auth.PrincipalID, "crm.flow.updated", map[string]any{
		"flow_id": created.ID,
		"action":  "created",
	})
	writeJSON(w, http.StatusCreated, created)
}

func (h *crmFlowHandlers) handleGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}
	flow, err := h.svc.GetFlow(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if flow.PrincipalID != "" && flow.PrincipalID != auth.PrincipalID {
		writeJSONError(w, http.StatusNotFound, "not_found", "flow not found")
		return
	}
	writeJSON(w, http.StatusOK, flow)
}

func (h *crmFlowHandlers) handleUpdate(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}
	in, errMsg := decodeFlowUpsert(w, r)
	if errMsg != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", errMsg)
		return
	}

	updated, err := h.svc.UpdateFlow(r.Context(), auth.PrincipalID, id, in)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	h.srv.publishEvent(auth.PrincipalID, "crm.flow.updated", map[string]any{
		"flow_id": updated.ID,
		"version": updated.CurrentVersion,
		"action":  "updated",
	})
	writeJSON(w, http.StatusOK, updated)
}

type flowDeleteRequest struct {
	ConfirmPhrase  string `json:"confirm_phrase"`
	OpID           string `json:"op_id"`
	ExpectedDigest string `json:"expected_digest"`
	ReauthConfirm  string `json:"reauth_confirm"`
}

func (h *crmFlowHandlers) handleDelete(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	// Destructive flow deletion requires an authenticated human browser cookie session + CSRF.
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "deleting a flow requires an authenticated human browser session")
		return
	}
	if h.srv.deps.StudioDecider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "studio confirmation decider is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}

	var req flowDeleteRequest
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	if opID := strings.TrimSpace(req.OpID); opID != "" {
		if _, _, err := h.srv.deps.StudioDecider.Decide(r.Context(), confirm.StudioDecision{
			OpID:           opID,
			PrincipalID:    auth.PrincipalID,
			SessionID:      auth.SessionID,
			ExpectedDigest: strings.TrimSpace(req.ExpectedDigest),
			Decision:       "approve",
			ReauthConfirm:  req.ReauthConfirm,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	} else {
		phrase := strings.TrimSpace(req.ConfirmPhrase)
		if phrase == "" {
			phrase = strings.TrimSpace(r.Header.Get("X-Confirm-Phrase"))
		}
		if !matchesDeletePhrase(phrase, id) {
			writeJSONError(w, http.StatusForbidden, "confirmation_denied", "deleting a flow requires confirmation phrase \"DELETE\" or matching flow id")
			return
		}
	}

	if err := h.svc.DeleteFlow(r.Context(), auth.PrincipalID, id); err != nil {
		writeDomainError(w, err)
		return
	}
	h.recordAudit(r.Context(), auth.PrincipalID, id, "crm.flow_deleted", map[string]any{
		"channel": string(confirm.ChannelWebStudio),
	})
	h.srv.publishEvent(auth.PrincipalID, "crm.flow.updated", map[string]any{
		"flow_id": id,
		"action":  "deleted",
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (h *crmFlowHandlers) handleValidate(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}

	var body struct {
		DAG json.RawMessage `json:"dag"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&body)
	}

	res, err := h.svc.ValidateFlow(r.Context(), auth.PrincipalID, id, bytes.TrimSpace(body.DAG))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if res.Issues == nil {
		res.Issues = []CRMFlowValidationIssue{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *crmFlowHandlers) handleSimulate(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var body struct {
		DAG    json.RawMessage   `json:"dag"`
		Events []CRMFlowSimEvent `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}
	if len(body.Events) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "events must contain at least one mock event")
		return
	}

	res, err := h.svc.SimulateFlow(r.Context(), auth.PrincipalID, id, bytes.TrimSpace(body.DAG), body.Events)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if res.Steps == nil {
		res.Steps = []CRMFlowSimStep{}
	}
	res.MetaCalls = 0
	res.OutboxHTTPCalls = 0
	writeJSON(w, http.StatusOK, res)
}

type flowToggleRequest struct {
	Enabled        *bool  `json:"enabled"`
	Confirm        bool   `json:"confirm"`
	OpID           string `json:"op_id"`
	ExpectedDigest string `json:"expected_digest"`
}

func (h *crmFlowHandlers) handleToggle(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	// CRITICAL INVARIANT: Bearer-only callers (AI agents) MUST NEVER toggle live DM flows.
	// Only an authenticated human browser cookie session with verified X-CSRF-Token may toggle.
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "toggling a DM flow requires an authenticated human browser session")
		return
	}
	if h.srv.deps.StudioDecider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "studio confirmation decider is not configured")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req flowToggleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}
	if req.Enabled == nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "enabled boolean is required")
		return
	}

	if opID := strings.TrimSpace(req.OpID); opID != "" {
		if _, _, err := h.srv.deps.StudioDecider.Decide(r.Context(), confirm.StudioDecision{
			OpID:           opID,
			PrincipalID:    auth.PrincipalID,
			SessionID:      auth.SessionID,
			ExpectedDigest: strings.TrimSpace(req.ExpectedDigest),
			Decision:       "approve",
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	} else if !req.Confirm {
		writeJSONError(w, http.StatusForbidden, "confirmation_denied", "explicit human confirmation is required to toggle a DM flow")
		return
	}

	updated, err := h.svc.SetFlowEnabled(r.Context(), auth.PrincipalID, id, *req.Enabled)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	h.recordAudit(r.Context(), auth.PrincipalID, id, "crm.flow_toggled", map[string]any{
		"enabled": updated.Enabled,
		"channel": string(confirm.ChannelWebStudio),
	})
	h.srv.publishEvent(auth.PrincipalID, "crm.flow.updated", map[string]any{
		"flow_id": updated.ID,
		"enabled": updated.Enabled,
		"action":  "toggled",
	})
	writeJSON(w, http.StatusOK, updated)
}

func (h *crmFlowHandlers) handleSessions(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "flow id is required")
		return
	}

	limit := defaultSessionLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxSessionLimit {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "limit must be between 1 and 200")
			return
		}
		limit = n
	}

	sessions, err := h.svc.ListFlowSessions(r.Context(), auth.PrincipalID, id, limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	out := make([]CRMFlowSession, 0, len(sessions))
	for _, sess := range sessions {
		sess.ContactHandle.Untrusted = true
		if sess.ContactHandle.Source == "" {
			sess.ContactHandle.Source = "meta"
		}
		if sess.MaskedEmail != "" {
			sess.MaskedEmail = ensureMaskedEmail(sess.MaskedEmail)
		}
		out = append(out, sess)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (h *crmFlowHandlers) recordAudit(ctx context.Context, principalID, target, action string, detail map[string]any) {
	if h.srv.deps.Audit == nil {
		return
	}
	_, _ = h.srv.deps.Audit.Append(ctx, audit.Entry{
		At:          h.srv.clk.Now().UTC(),
		PrincipalID: principalID,
		Actor:       "human:" + principalID,
		Action:      action,
		Target:      target,
		Detail:      detail,
	})
}

func decodeFlowUpsert(w http.ResponseWriter, r *http.Request) (CRMFlowUpsert, string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var in CRMFlowUpsert
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return CRMFlowUpsert{}, "invalid JSON request body"
	}
	in.AccountID = strings.TrimSpace(in.AccountID)
	in.Name = strings.TrimSpace(in.Name)
	in.TriggerKind = strings.TrimSpace(in.TriggerKind)
	in.EntryNodeID = strings.TrimSpace(in.EntryNodeID)
	in.PendingOpID = strings.TrimSpace(in.PendingOpID)

	if in.Name == "" {
		return CRMFlowUpsert{}, "name is required"
	}
	switch in.TriggerKind {
	case "comment_keyword", "dm_keyword", "ice_breaker":
	default:
		return CRMFlowUpsert{}, "trigger_kind must be one of comment_keyword, dm_keyword, ice_breaker"
	}
	if in.HourlyCap == 0 {
		in.HourlyCap = defaultFlowHourlyCap
	}
	if in.HourlyCap < 1 || in.HourlyCap > maxFlowHourlyCap {
		return CRMFlowUpsert{}, "hourly_cap must be between 1 and 700"
	}
	in.DAG = bytes.TrimSpace(in.DAG)
	if len(in.DAG) == 0 || bytes.Equal(in.DAG, []byte("null")) {
		in.DAG = json.RawMessage(`{"nodes":[]}`)
	}
	if !json.Valid(in.DAG) {
		return CRMFlowUpsert{}, "dag must be valid JSON"
	}
	return in, ""
}

func matchesDeletePhrase(phrase, targetID string) bool {
	if phrase == "" {
		return false
	}
	return phrase == "DELETE" || phrase == targetID || phrase == "DELETE "+targetID
}

func ensureMaskedEmail(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "*") {
		return s
	}
	local, domainPart, ok := strings.Cut(s, "@")
	if !ok || local == "" || domainPart == "" {
		return "***"
	}
	prefix := local[:1]
	return prefix + "***@" + domainPart
}
