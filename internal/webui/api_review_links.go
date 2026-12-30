package webui

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ReviewCSRFCookieName is the double-submit CSRF cookie set on scoped client review views.
	ReviewCSRFCookieName = "tim_review_csrf"

	// MaxReviewNoteBytes bounds the revision note submitted by an external client.
	MaxReviewNoteBytes = 2000
)

// ReviewOpService is the narrow port used by remote agency client review endpoints
// to load ONLY scoped operations, write revision notes into operation_events, and
// approve operations strictly via confirm.StudioDecider (R5-safe: never constructs confirm.Approval).
type ReviewOpService interface {
	GetScopedOperation(ctx context.Context, principalID, opID string) (domain.Operation, error)
	RecordRevisionNote(ctx context.Context, principalID, opID, linkID, label, note string) error
	ApproveViaStudio(ctx context.Context, req confirm.StudioDecision) (domain.Operation, jobs.JobID, error)
}

// DBReviewOpService is the default store.DB + confirm.StudioDecider implementation of ReviewOpService.
type DBReviewOpService struct {
	db      *store.DB
	decider *confirm.StudioDecider
	clk     clock.Clock
}

// NewDBReviewOpService constructs the default ReviewOpService backed by db and decider.
func NewDBReviewOpService(db *store.DB, decider *confirm.StudioDecider, clk clock.Clock) *DBReviewOpService {
	if clk == nil {
		clk = clock.Real{}
	}
	return &DBReviewOpService{
		db:      db,
		decider: decider,
		clk:     clk,
	}
}

// GetScopedOperation loads opID and verifies it belongs to principalID.
func (svc *DBReviewOpService) GetScopedOperation(ctx context.Context, principalID, opID string) (domain.Operation, error) {
	if svc == nil || svc.db == nil {
		return domain.Operation{}, errs.New(errs.CodeUnavailable, "operations store is not configured")
	}
	op, err := svc.db.Operations().Get(ctx, strings.TrimSpace(opID))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeNotFound, "operation not found")
		}
		return domain.Operation{}, fmt.Errorf("webui: load scoped operation %s: %w", opID, err)
	}
	if op.PrincipalID != strings.TrimSpace(principalID) {
		return domain.Operation{}, errs.New(errs.CodeNotFound, "operation not found")
	}
	return op, nil
}

// RecordRevisionNote appends a client revision note to operation_events without mutating
// the operation's FSM phase. Detail JSON is redacted through obs.RedactJSON before persistence.
func (svc *DBReviewOpService) RecordRevisionNote(
	ctx context.Context,
	principalID, opID, linkID, label, note string,
) error {
	if svc == nil || svc.db == nil || svc.db.SQL() == nil {
		return errs.New(errs.CodeUnavailable, "operations store is not configured")
	}
	op, err := svc.GetScopedOperation(ctx, principalID, opID)
	if err != nil {
		return err
	}

	detailBytes, err := json.Marshal(map[string]any{
		"action":         "request_changes",
		"review_link_id": strings.TrimSpace(linkID),
		"review_label":   strings.TrimSpace(label),
		"note":           strings.TrimSpace(note),
	})
	if err != nil {
		return fmt.Errorf("webui: marshal revision note detail: %w", err)
	}
	redacted := string(obs.RedactJSON(detailBytes))
	nowStr := svc.clk.Now().UTC().Format(time.RFC3339Nano)
	actor := "client_review:" + strings.TrimSpace(linkID)

	_, err = svc.db.SQL().ExecContext(ctx, `
		INSERT INTO operation_events (op_id, at, from_phase, to_phase, actor, detail_json)
		VALUES (?, ?, ?, ?, ?, ?)
	`, op.ID, nowStr, string(op.Phase), string(op.Phase), actor, redacted)
	if err != nil {
		return fmt.Errorf("webui: insert review revision event for %s: %w", op.ID, err)
	}
	return nil
}

// ApproveViaStudio delegates human approval strictly to confirm.StudioDecider.
func (svc *DBReviewOpService) ApproveViaStudio(
	ctx context.Context,
	req confirm.StudioDecision,
) (domain.Operation, jobs.JobID, error) {
	if svc == nil || svc.decider == nil {
		return domain.Operation{}, "", errs.New(errs.CodeUnavailable, "studio confirmation decider is not configured")
	}
	return svc.decider.Decide(ctx, req)
}

// ReviewLinkRouteConfig configures RegisterReviewLinkRoutes.
type ReviewLinkRouteConfig struct {
	Store    *ReviewLinkStore
	Ops      ReviewOpService
	ReadOnly bool
}

// RegisterReviewLinkRoutes registers remote agency client review link endpoints on mux:
//   - Agency management (cookie + CSRF, remote mode only):
//     POST /api/v1/review-links, GET /api/v1/review-links, DELETE /api/v1/review-links/{id}
//   - Scoped client endpoints (link token + double-submit CSRF on POST, remote mode only):
//     GET /studio/review/{token}, GET /api/v1/review/{token}, POST /studio/review/{token}/decision
//
// In non-remote modes (e.g. daemon), all review link endpoints fail closed with 404.
func (s *Server) RegisterReviewLinkRoutes(mux *http.ServeMux, cfg ReviewLinkRouteConfig) {
	if s == nil || mux == nil {
		return
	}

	reviewStore := cfg.Store
	if reviewStore == nil && s.deps.DB != nil {
		reviewStore = NewReviewLinkStore(s.deps.DB, s.clk, nil, s.deps.Secrets)
	}
	reviewOps := cfg.Ops
	if reviewOps == nil && s.deps.DB != nil {
		reviewOps = NewDBReviewOpService(s.deps.DB, s.deps.StudioDecider, s.clk)
	}
	readOnly := cfg.ReadOnly || s.deps.ReadOnly

	agencyAPI := func(h http.HandlerFunc) http.Handler {
		return s.withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.isRemoteMode() {
				writeJSONError(w, http.StatusNotFound, "not_found", "client review links are only available in --mode=remote")
				return
			}
			s.withAPIAuth(h).ServeHTTP(w, r)
		}))
	}

	clientRoute := func(h http.HandlerFunc) http.Handler {
		return s.withSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.isRemoteMode() {
				writeJSONError(w, http.StatusNotFound, "not_found", "client review links are only available in --mode=remote")
				return
			}
			h(w, r)
		}))
	}

	mux.Handle("POST /api/v1/review-links", agencyAPI(func(w http.ResponseWriter, r *http.Request) {
		s.handleReviewLinkCreate(w, r, reviewStore, reviewOps, readOnly)
	}))
	mux.Handle("GET /api/v1/review-links", agencyAPI(func(w http.ResponseWriter, r *http.Request) {
		s.handleReviewLinkList(w, r, reviewStore)
	}))
	mux.Handle("DELETE /api/v1/review-links/{id}", agencyAPI(func(w http.ResponseWriter, r *http.Request) {
		s.handleReviewLinkRevoke(w, r, reviewStore, readOnly)
	}))

	mux.Handle("GET /studio/review/{token}", clientRoute(func(w http.ResponseWriter, r *http.Request) {
		s.handleClientReviewGet(w, r, reviewStore, reviewOps, false)
	}))
	mux.Handle("GET /api/v1/review/{token}", clientRoute(func(w http.ResponseWriter, r *http.Request) {
		s.handleClientReviewGet(w, r, reviewStore, reviewOps, true)
	}))
	mux.Handle("POST /studio/review/{token}/decision", clientRoute(func(w http.ResponseWriter, r *http.Request) {
		s.handleClientReviewDecision(w, r, reviewStore, reviewOps, readOnly)
	}))
}

func (s *Server) isRemoteMode() bool {
	return s != nil && s.normalizedMode() == "remote"
}

type createReviewLinkRequest struct {
	OpIDs               []string `json:"op_ids"`
	Label               string   `json:"label"`
	AllowApprove        *bool    `json:"allow_approve"`
	AllowRequestChanges *bool    `json:"allow_request_changes"`
	ExpiresInHours      int      `json:"expires_in_hours"`
}

func (s *Server) handleReviewLinkCreate(
	w http.ResponseWriter,
	r *http.Request,
	reviewStore *ReviewLinkStore,
	reviewOps ReviewOpService,
	readOnly bool,
) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "creating review links requires an authenticated agency browser session")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	if reviewStore == nil || reviewOps == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "review link service is not configured")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req createReviewLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}

	opIDs := dedupeNonEmptyStrings(req.OpIDs)
	if len(opIDs) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "op_ids must contain at least one operation id")
		return
	}
	if len(opIDs) > MaxReviewLinkOpIDs {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", fmt.Sprintf("op_ids cannot exceed %d operations", MaxReviewLinkOpIDs))
		return
	}

	// Validate every op_id belongs to the authenticated principal and is strictly non-destructive.
	for _, opID := range opIDs {
		op, err := reviewOps.GetScopedOperation(r.Context(), auth.PrincipalID, opID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if confirm.ClassifyOperation(op) == confirm.ClassDestructive {
			writeJSONError(
				w,
				http.StatusForbidden,
				"confirmation_denied",
				fmt.Sprintf("destructive operation %s cannot be included in a client review link", op.ID),
			)
			return
		}
	}

	allowApprove := true
	if req.AllowApprove != nil {
		allowApprove = *req.AllowApprove
	}
	allowRequestChanges := true
	if req.AllowRequestChanges != nil {
		allowRequestChanges = *req.AllowRequestChanges
	}

	ttl := DefaultReviewLinkTTL
	if req.ExpiresInHours < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "expires_in_hours must be positive")
		return
	}
	if req.ExpiresInHours > 0 {
		ttl = time.Duration(req.ExpiresInHours) * time.Hour
	}

	link, rawToken, err := reviewStore.Create(r.Context(), ReviewLinkCreateInput{
		PrincipalID:         auth.PrincipalID,
		OpIDs:               opIDs,
		Label:               req.Label,
		AllowApprove:        allowApprove,
		AllowRequestChanges: allowRequestChanges,
		TTL:                 ttl,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if s.deps.Audit != nil {
		_, _ = s.deps.Audit.Append(r.Context(), audit.Entry{
			At:          s.clk.Now().UTC(),
			PrincipalID: auth.PrincipalID,
			Actor:       "human:" + auth.PrincipalID,
			Action:      "studio.review_link_created",
			Target:      link.ID,
			Detail: map[string]any{
				"review_link_id":        link.ID,
				"op_count":              len(link.OpIDs),
				"allow_approve":         link.AllowApprove,
				"allow_request_changes": link.AllowRequestChanges,
				"expires_at":            link.ExpiresAt,
			},
		})
	}

	reviewPath := "/studio/review/" + rawToken
	reviewURL := reviewPath
	if base := strings.TrimRight(strings.TrimSpace(s.deps.PublicURL), "/"); base != "" {
		reviewURL = base + reviewPath
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"link":       link,
		"token":      rawToken,
		"review_url": reviewURL,
	})
}

func (s *Server) handleReviewLinkList(
	w http.ResponseWriter,
	r *http.Request,
	reviewStore *ReviewLinkStore,
) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "listing review links requires an authenticated agency browser session")
		return
	}
	if reviewStore == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "review link store is not configured")
		return
	}

	links, err := reviewStore.List(r.Context(), auth.PrincipalID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": links,
	})
}

func (s *Server) handleReviewLinkRevoke(
	w http.ResponseWriter,
	r *http.Request,
	reviewStore *ReviewLinkStore,
	readOnly bool,
) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "revoking review links requires an authenticated agency browser session")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	if reviewStore == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "review link store is not configured")
		return
	}

	linkID := strings.TrimSpace(r.PathValue("id"))
	if err := reviewStore.Revoke(r.Context(), auth.PrincipalID, linkID); err != nil {
		writeDomainError(w, err)
		return
	}

	if s.deps.Audit != nil {
		_, _ = s.deps.Audit.Append(r.Context(), audit.Entry{
			At:          s.clk.Now().UTC(),
			PrincipalID: auth.PrincipalID,
			Actor:       "human:" + auth.PrincipalID,
			Action:      "studio.review_link_revoked",
			Target:      linkID,
			Detail: map[string]any{
				"review_link_id": linkID,
			},
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":      linkID,
		"revoked": true,
	})
}

type clientReviewItem struct {
	OpID          string                `json:"op_id"`
	ShortID       string                `json:"short_id"`
	Kind          string                `json:"kind"`
	Phase         domain.Phase          `json:"phase"`
	Preview       untrustedEnvelope     `json:"preview"`
	PayloadDigest string                `json:"payload_digest"`
	DigestPrefix  string                `json:"digest_prefix"`
	ScheduledAt   string                `json:"scheduled_at,omitempty"`
	ExpiresAt     string                `json:"expires_at,omitempty"`
	IntentPreview approvalIntentPreview `json:"intent_preview"`
}

func (s *Server) handleClientReviewGet(
	w http.ResponseWriter,
	r *http.Request,
	reviewStore *ReviewLinkStore,
	reviewOps ReviewOpService,
	forceJSON bool,
) {
	if reviewStore == nil || reviewOps == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "review link service is not configured")
		return
	}

	wantsJSON := forceJSON || strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json")
	rawToken := strings.TrimSpace(r.PathValue("token"))
	link, err := reviewStore.LookupRawToken(r.Context(), rawToken)
	if err != nil {
		if !wantsJSON {
			status := http.StatusInternalServerError
			if e, ok := errs.As(err); ok {
				status = httpStatusForErrCode(e.Code)
			}
			s.serveClientReviewHTMLWithStatus(w, r, status)
			return
		}
		writeDomainError(w, err)
		return
	}

	csrfKey, err := s.resolveCSRFKey(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "csrf key unavailable")
		return
	}
	csrfToken := ComputeCSRFToken(csrfKey, "review:"+link.TokenHash)
	s.setReviewCSRFCookie(w, csrfToken)

	if !wantsJSON {
		s.serveClientReviewHTML(w, r)
		return
	}

	items := make([]clientReviewItem, 0, len(link.OpIDs))
	for _, opID := range link.OpIDs {
		op, opErr := reviewOps.GetScopedOperation(r.Context(), link.PrincipalID, opID)
		if opErr != nil {
			continue
		}
		// Defense-in-depth: never expose a destructive operation to an external client review link.
		if confirm.ClassifyOperation(op) == confirm.ClassDestructive {
			continue
		}
		digestPrefix := op.PayloadDigest
		if len(digestPrefix) > 12 {
			digestPrefix = digestPrefix[:12]
		}
		item := clientReviewItem{
			OpID:          op.ID,
			ShortID:       confirm.ShortOpID(op.ID),
			Kind:          op.Kind,
			Phase:         op.Phase,
			Preview:       untrustedEnvelope{Text: op.PreviewText, Untrusted: true, Source: "meta"},
			PayloadDigest: op.PayloadDigest,
			DigestPrefix:  digestPrefix,
			IntentPreview: extractIntentPreview(op.Kind, op.IntentJSON),
		}
		if !op.ScheduledAt.IsZero() {
			item.ScheduledAt = op.ScheduledAt.UTC().Format(time.RFC3339)
		}
		if !op.ExpiresAt.IsZero() {
			item.ExpiresAt = op.ExpiresAt.UTC().Format(time.RFC3339)
		}
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"label":                 link.Label,
		"expires_at":            link.ExpiresAt,
		"allow_approve":         link.AllowApprove,
		"allow_request_changes": link.AllowRequestChanges,
		"csrf_token":            csrfToken,
		"items":                 items,
	})
}

type clientReviewDecisionRequest struct {
	OpID           string `json:"op_id"`
	Action         string `json:"action"`          // "approve" | "request_changes"
	ExpectedDigest string `json:"expected_digest"` // required for "approve"
	Note           string `json:"note"`            // required for "request_changes"
}

func (s *Server) handleClientReviewDecision(
	w http.ResponseWriter,
	r *http.Request,
	reviewStore *ReviewLinkStore,
	reviewOps ReviewOpService,
	readOnly bool,
) {
	if reviewStore == nil || reviewOps == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "review link service is not configured")
		return
	}

	rawToken := strings.TrimSpace(r.PathValue("token"))
	link, err := reviewStore.LookupRawToken(r.Context(), rawToken)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if err := s.verifyReviewCSRF(r.Context(), r, link.TokenHash); err != nil {
		writeJSONError(w, http.StatusForbidden, "csrf_invalid", err.Error())
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req clientReviewDecisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}

	opID := strings.TrimSpace(req.OpID)
	if opID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "op_id is required")
		return
	}
	if !slices.Contains(link.OpIDs, opID) {
		writeJSONError(w, http.StatusNotFound, "not_found", "operation is not part of this review link")
		return
	}

	op, err := reviewOps.GetScopedOperation(r.Context(), link.PrincipalID, opID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if confirm.ClassifyOperation(op) == confirm.ClassDestructive {
		writeJSONError(w, http.StatusForbidden, "confirmation_denied", "destructive operations cannot be decided via client review links")
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "approve":
		if !link.AllowApprove {
			writeJSONError(w, http.StatusForbidden, "forbidden", "this review link does not permit approvals")
			return
		}
		expectedDigest := strings.TrimSpace(req.ExpectedDigest)
		if expectedDigest == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "expected_digest is required for approve")
			return
		}

		updatedOp, jobID, decErr := reviewOps.ApproveViaStudio(r.Context(), confirm.StudioDecision{
			OpID:           op.ID,
			PrincipalID:    link.PrincipalID,
			SessionID:      "review_link:" + link.ID,
			ExpectedDigest: expectedDigest,
			Decision:       "approve",
		})
		if decErr != nil {
			writeDomainError(w, decErr)
			return
		}

		s.publishEvent(link.PrincipalID, "op.updated", map[string]any{
			"op_id":          updatedOp.ID,
			"phase":          string(updatedOp.Phase),
			"decision":       "approve",
			"review_link_id": link.ID,
		})

		resp := map[string]any{
			"op_id":   updatedOp.ID,
			"phase":   string(updatedOp.Phase),
			"action":  "approve",
			"channel": updatedOp.ConfirmChannel,
		}
		if jobID != "" {
			resp["job_id"] = string(jobID)
		}
		writeJSON(w, http.StatusOK, resp)

	case "request_changes":
		if !link.AllowRequestChanges {
			writeJSONError(w, http.StatusForbidden, "forbidden", "this review link does not permit change requests")
			return
		}
		note := strings.TrimSpace(req.Note)
		if note == "" {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "note is required for request_changes")
			return
		}
		if len(note) > MaxReviewNoteBytes {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", fmt.Sprintf("note cannot exceed %d bytes", MaxReviewNoteBytes))
			return
		}

		if err := reviewOps.RecordRevisionNote(r.Context(), link.PrincipalID, op.ID, link.ID, link.Label, note); err != nil {
			writeDomainError(w, err)
			return
		}

		if s.deps.Audit != nil {
			_, _ = s.deps.Audit.Append(r.Context(), audit.Entry{
				At:          s.clk.Now().UTC(),
				PrincipalID: link.PrincipalID,
				Actor:       "client_review:" + link.ID,
				Action:      "studio.review_changes_requested",
				Target:      op.ID,
				OpID:        op.ID,
				Detail: map[string]any{
					"review_link_id": link.ID,
					"review_label":   link.Label,
				},
			})
		}

		s.publishEvent(link.PrincipalID, "review.changes_requested", map[string]any{
			"op_id":          op.ID,
			"review_link_id": link.ID,
		})

		writeJSON(w, http.StatusOK, map[string]any{
			"op_id":    op.ID,
			"action":   "request_changes",
			"recorded": true,
		})

	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "action must be 'approve' or 'request_changes'")
	}
}

func (s *Server) setReviewCSRFCookie(w http.ResponseWriter, csrfToken string) {
	secure := strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.deps.PublicURL)), "https://")
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- double-submit CSRF cookie intentionally readable by review.mjs; SameSite=Strict and Secure follows PublicURL HTTPS
		Name:     ReviewCSRFCookieName,
		Value:    csrfToken,
		Path:     "/",
		HttpOnly: false, // double-submit cookie readable by isolated review.mjs
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) verifyReviewCSRF(ctx context.Context, r *http.Request, tokenHash string) error {
	if err := s.cop.Check(r); err != nil {
		return errors.New("cross-origin request blocked")
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if s.remoteOrigin != "" && !strings.EqualFold(origin, s.remoteOrigin) {
			return errors.New("untrusted origin")
		}
	}
	cookie, err := r.Cookie(ReviewCSRFCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return errors.New("missing review CSRF cookie")
	}
	gotHeader := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if gotHeader == "" {
		gotHeader = strings.TrimSpace(r.Header.Get("X-Review-CSRF"))
	}
	if gotHeader == "" {
		return errors.New("missing X-CSRF-Token header")
	}
	csrfKey, err := s.resolveCSRFKey(ctx)
	if err != nil {
		return errors.New("csrf key unavailable")
	}
	want := ComputeCSRFToken(csrfKey, "review:"+tokenHash)
	if subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(gotHeader)) != 1 ||
		subtle.ConstantTimeCompare([]byte(gotHeader), []byte(want)) != 1 {
		return errors.New("invalid review CSRF token")
	}
	return nil
}

func (s *Server) serveClientReviewHTML(w http.ResponseWriter, r *http.Request) {
	s.serveClientReviewHTMLWithStatus(w, r, http.StatusOK)
}

func (s *Server) serveClientReviewHTMLWithStatus(w http.ResponseWriter, r *http.Request, status int) {
	prefix := ""
	if s.manifest != nil {
		prefix = s.manifest.Prefix()
	}
	htmlDoc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Client Content Review</title>
  <link rel="stylesheet" href="%s/tokens.css">
  <link rel="stylesheet" href="%s/studio.css">
  <link rel="stylesheet" href="%s/studio_dark.css">
</head>
<body>
  <div id="review-root"></div>
  <script type="module" src="%s/app/views/review.mjs"></script>
</body>
</html>
`, prefix, prefix, prefix, prefix)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r == nil || r.Method != http.MethodHead {
		_, _ = w.Write([]byte(htmlDoc))
	}
}
