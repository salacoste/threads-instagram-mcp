package webui

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
)

const (
	defaultLeadLimit = 50
	maxLeadLimit     = 200
	defaultDLQLimit  = 50
	maxDLQLimit      = 200
)

// CRMLeadFilter controls filtering and pagination on GET /api/v1/leads and CSV export.
type CRMLeadFilter struct {
	Account     string
	Tag         string
	HasEmail    *bool
	ConsentOnly bool
	Limit       int
	Cursor      string
}

// CRMLead is a principal-scoped CRM contact view with masked email and untrusted social fields.
type CRMLead struct {
	ContactID     string            `json:"contact_id"`
	PrincipalID   string            `json:"principal_id,omitempty"`
	AccountID     string            `json:"account_id"`
	IGScopedID    string            `json:"ig_scoped_id,omitempty"`
	Handle        untrustedEnvelope `json:"handle"`
	DisplayName   untrustedEnvelope `json:"display_name,omitempty"`
	MaskedEmail   string            `json:"masked_email,omitempty"`
	HasEmail      bool              `json:"has_email"`
	ConsentAt     string            `json:"consent_at,omitempty"`
	ConsentSource string            `json:"consent_source,omitempty"`
	ConsentFlowID string            `json:"consent_flow_id,omitempty"`
	Tags          []string          `json:"tags"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
}

// CRMLeadPage is a paginated list of CRM leads.
type CRMLeadPage struct {
	Items      []CRMLead `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
	Total      int       `json:"total,omitempty"`
}

// CRMLeadExportRow is a single row returned for audited formula-safe CSV export.
type CRMLeadExportRow struct {
	ContactID     string
	AccountID     string
	Handle        string
	Email         string
	ConsentAt     string
	ConsentSource string
	ConsentFlowID string
	Tags          []string
	CreatedAt     string
}

// CRMOutboxDLQItem represents a dead-lettered signed webhook outbox entry.
type CRMOutboxDLQItem struct {
	ID             string `json:"id"`
	FlowID         string `json:"flow_id,omitempty"`
	ContactID      string `json:"contact_id,omitempty"`
	TargetURL      string `json:"target_url"`
	EventType      string `json:"event_type"`
	IdempotencyKey string `json:"idempotency_key"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	MaxAttempts    int    `json:"max_attempts"`
	LastError      string `json:"last_error,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// CRMLeadService is the narrow port interface consumed by the Web Studio CRM lead & DLQ API.
// Implemented via a thin adapter in internal/app without importing internal/crm here.
type CRMLeadService interface {
	ListLeads(ctx context.Context, principalID string, filter CRMLeadFilter) (CRMLeadPage, error)
	GetLead(ctx context.Context, principalID, contactID string) (CRMLead, error)
	EraseContactGDPR(ctx context.Context, principalID, contactID string) error
	AddContactTag(ctx context.Context, principalID, contactID, tag string) (CRMLead, error)
	RemoveContactTag(ctx context.Context, principalID, contactID, tag string) (CRMLead, error)
	ListLeadsForExport(ctx context.Context, principalID string, filter CRMLeadFilter) ([]CRMLeadExportRow, error)
	ListOutboxDLQ(ctx context.Context, principalID string, limit int) ([]CRMOutboxDLQItem, error)
	ReplayOutboxDLQ(ctx context.Context, principalID, itemID string) (CRMOutboxDLQItem, error)
}

type crmLeadHandlers struct {
	srv *Server
	svc CRMLeadService
	cfg CRMRouteConfig
}

// RegisterCRMLeadRoutes attaches the /api/v1/leads* and /api/v1/outbox/dlq* REST endpoints to mux.
// When !(cfg.EnableIGDM && cfg.EnableIGAutoDM) or svc == nil, all routes fail closed with 404.
func (s *Server) RegisterCRMLeadRoutes(mux *http.ServeMux, svc CRMLeadService, cfg CRMRouteConfig) {
	if s == nil || mux == nil {
		return
	}
	h := &crmLeadHandlers{srv: s, svc: svc, cfg: cfg}
	wrap := func(fn http.HandlerFunc) http.Handler {
		return s.withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !h.cfg.enabled() || h.svc == nil {
				writeJSONError(w, http.StatusNotFound, "not_found", "CRM leads are not enabled")
				return
			}
			s.withAPIAuth(fn).ServeHTTP(w, r)
		}))
	}

	mux.Handle("GET /api/v1/leads", wrap(h.handleList))
	mux.Handle("GET /api/v1/leads/export.csv", wrap(h.handleExportCSV))
	mux.Handle("GET /api/v1/leads/{contact_id}", wrap(h.handleGet))
	mux.Handle("DELETE /api/v1/leads/{contact_id}", wrap(h.handleDeleteGDPR))
	mux.Handle("POST /api/v1/leads/{contact_id}/tags", wrap(h.handleAddTag))
	mux.Handle("DELETE /api/v1/leads/{contact_id}/tags", wrap(h.handleRemoveTag))
	mux.Handle("GET /api/v1/outbox/dlq", wrap(h.handleListDLQ))
	mux.Handle("POST /api/v1/outbox/dlq/{id}/replay", wrap(h.handleReplayDLQ))
}

func (h *crmLeadHandlers) isReadOnly() bool {
	return h.cfg.ReadOnly || h.srv.deps.ReadOnly
}

func (h *crmLeadHandlers) handleList(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	filter, errMsg := parseLeadFilter(r)
	if errMsg != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", errMsg)
		return
	}

	page, err := h.svc.ListLeads(r.Context(), auth.PrincipalID, filter)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	items := make([]CRMLead, 0, len(page.Items))
	for _, lead := range page.Items {
		items = append(items, sanitizeLeadView(lead))
	}
	page.Items = items
	writeJSON(w, http.StatusOK, page)
}

func (h *crmLeadHandlers) handleGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	contactID := strings.TrimSpace(r.PathValue("contact_id"))
	if contactID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "contact_id is required")
		return
	}
	lead, err := h.svc.GetLead(r.Context(), auth.PrincipalID, contactID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if lead.PrincipalID != "" && lead.PrincipalID != auth.PrincipalID {
		writeJSONError(w, http.StatusNotFound, "not_found", "contact not found")
		return
	}
	writeJSON(w, http.StatusOK, sanitizeLeadView(lead))
}

type gdprDeleteRequest struct {
	ConfirmPhrase string `json:"confirm_phrase"`
	Confirm       string `json:"confirm"`
}

func (h *crmLeadHandlers) handleDeleteGDPR(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	// GDPR erasure is irreversible and requires a human browser cookie session + CSRF + phrase.
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "GDPR contact erasure requires an authenticated human browser session")
		return
	}

	contactID := strings.TrimSpace(r.PathValue("contact_id"))
	if contactID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "contact_id is required")
		return
	}

	var req gdprDeleteRequest
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	phrase := strings.TrimSpace(req.ConfirmPhrase)
	if phrase == "" {
		phrase = strings.TrimSpace(req.Confirm)
	}
	if phrase == "" {
		phrase = strings.TrimSpace(r.Header.Get("X-Confirm-Phrase"))
	}
	if !matchesDeletePhrase(phrase, contactID) {
		writeJSONError(w, http.StatusForbidden, "confirmation_denied", "GDPR erasure requires exact confirmation phrase \"DELETE\" or matching contact_id")
		return
	}

	if err := h.svc.EraseContactGDPR(r.Context(), auth.PrincipalID, contactID); err != nil {
		writeDomainError(w, err)
		return
	}

	h.recordAudit(r.Context(), auth.PrincipalID, contactID, "crm.contact_erased", map[string]any{
		"channel": string(confirm.ChannelWebStudio),
	})
	h.srv.publishEvent(auth.PrincipalID, "crm.lead.erased", map[string]any{
		"contact_id": contactID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"erased":     true,
		"contact_id": contactID,
	})
}

type tagMutationRequest struct {
	Tag string `json:"tag"`
}

func (h *crmLeadHandlers) handleAddTag(w http.ResponseWriter, r *http.Request) {
	h.mutateTag(w, r, true)
}

func (h *crmLeadHandlers) handleRemoveTag(w http.ResponseWriter, r *http.Request) {
	h.mutateTag(w, r, false)
}

func (h *crmLeadHandlers) mutateTag(w http.ResponseWriter, r *http.Request, add bool) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	contactID := strings.TrimSpace(r.PathValue("contact_id"))
	if contactID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "contact_id is required")
		return
	}

	var req tagMutationRequest
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	tag := strings.TrimSpace(req.Tag)
	if tag == "" {
		tag = strings.TrimSpace(r.URL.Query().Get("tag"))
	}
	if tag == "" || len(tag) > 64 {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "tag is required and must be at most 64 characters")
		return
	}

	var (
		lead CRMLead
		err  error
	)
	if add {
		lead, err = h.svc.AddContactTag(r.Context(), auth.PrincipalID, contactID, tag)
	} else {
		lead, err = h.svc.RemoveContactTag(r.Context(), auth.PrincipalID, contactID, tag)
	}
	if err != nil {
		writeDomainError(w, err)
		return
	}
	h.srv.publishEvent(auth.PrincipalID, "crm.lead.updated", map[string]any{
		"contact_id": contactID,
	})
	writeJSON(w, http.StatusOK, sanitizeLeadView(lead))
}

func (h *crmLeadHandlers) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	filter, errMsg := parseLeadFilter(r)
	if errMsg != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", errMsg)
		return
	}
	rows, err := h.svc.ListLeadsForExport(r.Context(), auth.PrincipalID, filter)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"contact_id",
		"account_id",
		"handle",
		"email",
		"consent_at",
		"consent_source",
		"consent_flow_id",
		"tags",
		"created_at",
	})
	for _, row := range rows {
		_ = cw.Write([]string{
			sanitizeCSVCell(row.ContactID),
			sanitizeCSVCell(row.AccountID),
			sanitizeCSVCell(row.Handle),
			sanitizeCSVCell(row.Email),
			sanitizeCSVCell(row.ConsentAt),
			sanitizeCSVCell(row.ConsentSource),
			sanitizeCSVCell(row.ConsentFlowID),
			sanitizeCSVCell(strings.Join(row.Tags, ";")),
			sanitizeCSVCell(row.CreatedAt),
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "failed to render CSV export")
		return
	}

	// Emit a PII-free audit entry for every CSV export.
	h.recordAudit(r.Context(), auth.PrincipalID, "crm-leads.csv", "crm.leads_exported", map[string]any{
		"row_count":    len(rows),
		"account":      filter.Account,
		"consent_only": filter.ConsentOnly,
		"channel":      string(confirm.ChannelWebStudio),
	})

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="crm-leads.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes()) // #nosec G705 -- RFC4180 formula-sanitized CSV attachment with nosniff
}

func (h *crmLeadHandlers) handleListDLQ(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	limit := defaultDLQLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxDLQLimit {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "limit must be between 1 and 200")
			return
		}
		limit = n
	}
	items, err := h.svc.ListOutboxDLQ(r.Context(), auth.PrincipalID, limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if items == nil {
		items = []CRMOutboxDLQItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *crmLeadHandlers) handleReplayDLQ(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if h.isReadOnly() {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "replaying DLQ items requires an authenticated human browser session")
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	if itemID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "dlq item id is required")
		return
	}

	replayed, err := h.svc.ReplayOutboxDLQ(r.Context(), auth.PrincipalID, itemID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	h.recordAudit(r.Context(), auth.PrincipalID, itemID, "crm.outbox_dlq_replayed", map[string]any{
		"channel": string(confirm.ChannelWebStudio),
	})
	h.srv.publishEvent(auth.PrincipalID, "crm.outbox.updated", map[string]any{
		"item_id": replayed.ID,
		"status":  replayed.Status,
	})
	writeJSON(w, http.StatusOK, replayed)
}

func (h *crmLeadHandlers) recordAudit(ctx context.Context, principalID, target, action string, detail map[string]any) {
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

func parseLeadFilter(r *http.Request) (CRMLeadFilter, string) {
	q := r.URL.Query()
	filter := CRMLeadFilter{
		Account: strings.TrimSpace(q.Get("account")),
		Tag:     strings.TrimSpace(q.Get("tag")),
		Cursor:  strings.TrimSpace(q.Get("cursor")),
		Limit:   defaultLeadLimit,
	}
	if raw := strings.TrimSpace(q.Get("has_email")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return CRMLeadFilter{}, "has_email must be a boolean"
		}
		filter.HasEmail = &b
	}
	if raw := strings.TrimSpace(q.Get("consent_only")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return CRMLeadFilter{}, "consent_only must be a boolean"
		}
		filter.ConsentOnly = b
	}
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxLeadLimit {
			return CRMLeadFilter{}, "limit must be between 1 and 200"
		}
		filter.Limit = n
	}
	return filter, ""
}

func sanitizeLeadView(lead CRMLead) CRMLead {
	lead.Handle.Untrusted = true
	if lead.Handle.Source == "" {
		lead.Handle.Source = "meta"
	}
	if lead.DisplayName.Text != "" {
		lead.DisplayName.Untrusted = true
		if lead.DisplayName.Source == "" {
			lead.DisplayName.Source = "meta"
		}
	}
	if lead.MaskedEmail != "" {
		lead.MaskedEmail = ensureMaskedEmail(lead.MaskedEmail)
	}
	if lead.Tags == nil {
		lead.Tags = []string{}
	}
	return lead
}

// sanitizeCSVCell neutralizes spreadsheet formula injection (=, +, -, @, tab, CR) by prefixing with '.
func sanitizeCSVCell(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	default:
		return v
	}
}
