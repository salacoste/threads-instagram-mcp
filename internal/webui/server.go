package webui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/salacoste/threads-instagram-mcp/internal/analytics"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/authserver"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// StudioCSP is the strict Content-Security-Policy applied to every Web Studio response.
const StudioCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// PDFMediaKitRenderer is the narrow interface for rendering branded PDF media kits
// from an analytics.MediaKit. Wired to internal/analytics/pdf in Gate 10.
type PDFMediaKitRenderer interface {
	RenderMediaKitPDF(ctx context.Context, kit analytics.MediaKit) ([]byte, error)
}

// PDFMediaKitRendererFunc adapts a function to PDFMediaKitRenderer.
type PDFMediaKitRendererFunc func(ctx context.Context, kit analytics.MediaKit) ([]byte, error)

// RenderMediaKitPDF implements PDFMediaKitRenderer.
func (f PDFMediaKitRendererFunc) RenderMediaKitPDF(ctx context.Context, kit analytics.MediaKit) ([]byte, error) {
	if f == nil {
		return nil, errs.New(errs.CodeUnavailable, "PDF renderer is not configured")
	}
	return f(ctx, kit)
}

// Deps holds all injected dependencies for mounting the embedded Web Studio.
type Deps struct {
	Enabled       bool
	Mode          string // "local" | "daemon" | "local-daemon" | "remote"
	PublicURL     string
	DaemonPort    int
	DaemonBearer  func() []byte
	ReadOnly      bool
	DryRun        bool
	DB            *store.DB
	Ops           *ops.Service
	Drafts        *drafts.Store
	Analytics     *analytics.Store
	Stager        *media.Stager
	MediaHost     media.MediaHost
	MediaReader   func(ctx context.Context, sm media.StagedMedia) ([]byte, string, error)
	Jobs          *jobs.Scheduler
	StudioDecider *confirm.StudioDecider
	Audit         *audit.Log
	Sessions      *authserver.SessionStore
	TokenVerifier authserver.TokenVerifier
	LoginURL      func(returnTo string) string
	CSRFKey       []byte
	CSRFKeyFn     func(ctx context.Context) ([]byte, error)
	Vault         *secrets.Vault
	Clock         clock.Clock
	Secrets       *obs.SecretRegistry
	SSE           *SSEBroker
	PDFRenderer    PDFMediaKitRenderer
	Features       map[string]bool
	AuthStore      *DaemonAuthStore
	CRMFlows       CRMFlowService
	CRMLeads       CRMLeadService
	EnableIGDM     bool
	EnableIGAutoDM bool
	ReviewLinks    *ReviewLinkStore
	ReviewOps      ReviewOpService
}

// Server serves the embedded Web Studio SPA, REST endpoints, and live SSE stream.
type Server struct {
	deps         Deps
	clk          clock.Clock
	manifest     *AssetManifest
	daemonAuth   *DaemonAuthStore
	sse          *SSEBroker
	cop          *http.CrossOriginProtection
	remoteOrigin string

	csrfMu     sync.Mutex
	ephemCSRFK []byte
}

// ValidateMode verifies that Web Studio is never enabled in stdio ("local") mode.
func ValidateMode(mode string, enabled bool) error {
	if !enabled {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(mode), "local") {
		return errs.InvalidArgument(
			"enable_web_ui",
			"Web Studio cannot bind a socket in --mode=local (stdio); run with --mode=daemon --enable-web-ui or --mode=remote --enable-web-ui",
		)
	}
	return nil
}

// Mount attaches Web Studio routes (/studio* and /api/v1/*) onto mux ONLY when deps.Enabled is true
// and mode is not "local". When disabled, nothing is mounted so requests return 404.
func Mount(mux *http.ServeMux, deps Deps) *Server {
	if mux == nil || !deps.Enabled {
		return nil
	}
	if err := ValidateMode(deps.Mode, deps.Enabled); err != nil {
		return nil
	}

	manifest, err := NewAssetManifest()
	if err != nil {
		return nil
	}

	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	reg := deps.Secrets
	if reg == nil {
		reg = obs.DefaultRegistry()
	}

	if len(deps.CSRFKey) > 0 {
		cp := make([]byte, len(deps.CSRFKey))
		copy(cp, deps.CSRFKey)
		deps.CSRFKey = cp
	}

	daemonAuth := deps.AuthStore
	if daemonAuth == nil {
		daemonAuth = NewDaemonAuthStore(clk, reg, deps.Vault)
	}
	sse := deps.SSE
	if sse == nil {
		sse = NewSSEBroker(clk)
	}

	cop := http.NewCrossOriginProtection()
	var remoteOrigin string
	if isDaemonModeStr(deps.Mode) {
		if deps.DaemonPort > 0 {
			_ = cop.AddTrustedOrigin(fmt.Sprintf("http://127.0.0.1:%d", deps.DaemonPort))
			_ = cop.AddTrustedOrigin(fmt.Sprintf("http://localhost:%d", deps.DaemonPort))
			_ = cop.AddTrustedOrigin(fmt.Sprintf("http://[::1]:%d", deps.DaemonPort))
		}
	} else if u, pErr := url.Parse(strings.TrimSpace(deps.PublicURL)); pErr == nil && u.Scheme != "" && u.Host != "" {
		remoteOrigin = strings.ToLower(u.Scheme + "://" + u.Host)
		_ = cop.AddTrustedOrigin(remoteOrigin)
	}

	s := &Server{
		deps:         deps,
		clk:          clk,
		manifest:     manifest,
		daemonAuth:   daemonAuth,
		sse:          sse,
		cop:          cop,
		remoteOrigin: remoteOrigin,
	}

	s.registerRoutes(mux)
	return s
}

// SSE returns the principal-scoped SSEBroker used by this Studio server.
func (s *Server) SSE() *SSEBroker {
	if s == nil {
		return nil
	}
	return s.sse
}

// Manifest returns the content-hashed embedded asset manifest.
func (s *Server) Manifest() *AssetManifest {
	if s == nil {
		return nil
	}
	return s.manifest
}

// DaemonAuth returns the daemon session & bootstrap code store.
func (s *Server) DaemonAuth() *DaemonAuthStore {
	if s == nil {
		return nil
	}
	return s.daemonAuth
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	// Embedded immutable content-hashed static assets (GET also matches HEAD in net/http ServeMux).
	mux.Handle("GET /studio/assets/", s.withSecurityHeaders(http.HandlerFunc(s.handleAssets)))

	// Daemon loopback bootstrap / cookie exchange endpoints (no prior cookie required).
	mux.Handle("GET /studio/auth/mode", s.withSecurityHeaders(http.HandlerFunc(s.handleAuthMode)))
	mux.Handle("POST /studio/auth/demo", s.withSecurityHeaders(http.HandlerFunc(s.handleDemoSession)))
	mux.Handle("POST /studio/auth/bootstrap", s.withSecurityHeaders(http.HandlerFunc(s.handleDaemonBootstrap)))
	mux.Handle("POST /studio/auth/exchange", s.withSecurityHeaders(http.HandlerFunc(s.handleDaemonExchange)))
	mux.Handle("POST /studio/auth/logout", s.withSecurityHeaders(s.withAPIAuth(http.HandlerFunc(s.handleLogout))))

	// SPA shell routes (GET also matches HEAD).
	mux.Handle("GET /studio", s.withSecurityHeaders(http.HandlerFunc(s.handleSPA)))
	mux.Handle("GET /studio/{path...}", s.withSecurityHeaders(http.HandlerFunc(s.handleSPA)))

	// Authenticated REST & SSE APIs (/api/v1/*).
	api := func(h http.HandlerFunc) http.Handler {
		return s.withSecurityHeaders(s.withAPIAuth(h))
	}

	mux.Handle("GET /api/v1/session", api(s.handleSession))
	mux.Handle("GET /api/v1/events", api(s.handleEvents))

	// Approvals & staged media preview.
	mux.Handle("GET /api/v1/approvals", api(s.handleApprovalsList))
	mux.Handle("GET /api/v1/approvals/{op_id}", api(s.handleApprovalGet))
	mux.Handle("POST /api/v1/approvals/{op_id}/decision", api(s.handleApprovalDecision))
	mux.Handle("GET /api/v1/media/{id}", api(s.handleMediaPreview))

	// Calendar & drag-and-drop reschedule.
	mux.Handle("GET /api/v1/calendar", api(s.handleCalendarGet))
	mux.Handle("PATCH /api/v1/calendar/items/{id}/reschedule", api(s.handleCalendarReschedule))

	// Drafts CRUD, lint & promote.
	mux.Handle("GET /api/v1/drafts", api(s.handleDraftsList))
	mux.Handle("POST /api/v1/drafts", api(s.handleDraftCreate))
	mux.Handle("GET /api/v1/drafts/{id}", api(s.handleDraftGet))
	mux.Handle("PUT /api/v1/drafts/{id}", api(s.handleDraftUpdate))
	mux.Handle("DELETE /api/v1/drafts/{id}", api(s.handleDraftDelete))
	mux.Handle("POST /api/v1/drafts/{id}/lint", api(s.handleDraftLint))
	mux.Handle("POST /api/v1/drafts/{id}/promote", api(s.handleDraftPromote))

	// Analytics & PDF Media Kit.
	mux.Handle("GET /api/v1/analytics/growth", api(s.handleAnalyticsGrowth))
	mux.Handle("GET /api/v1/analytics/best-time", api(s.handleAnalyticsBestTime))
	mux.Handle("GET /api/v1/analytics/media-kit", api(s.handleAnalyticsMediaKit))
	mux.Handle("POST /api/v1/analytics/snapshot", api(s.handleAnalyticsSnapshot))

	// Wave 11 CRM DM Flows, Leads & Outbox DLQ (double opt-in: EnableIGDM && EnableIGAutoDM).
	crmCfg := CRMRouteConfig{
		EnableIGDM:     s.deps.EnableIGDM,
		EnableIGAutoDM: s.deps.EnableIGAutoDM,
		ReadOnly:       s.deps.ReadOnly,
	}
	if s.deps.CRMFlows != nil {
		s.RegisterCRMFlowRoutes(mux, s.deps.CRMFlows, crmCfg)
	}
	if s.deps.CRMLeads != nil {
		s.RegisterCRMLeadRoutes(mux, s.deps.CRMLeads, crmCfg)
	}

	// Wave 12 Remote Agency Client Review Links (remote mode only; 404 in daemon mode).
	if s.deps.ReviewLinks != nil || s.deps.ReviewOps != nil {
		s.RegisterReviewLinkRoutes(mux, ReviewLinkRouteConfig{
			Store:    s.deps.ReviewLinks,
			Ops:      s.deps.ReviewOps,
			ReadOnly: s.deps.ReadOnly,
		})
	}
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", StudioCSP)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if next != nil {
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) withAPIAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.isDaemonMode() {
			if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
				writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
				return
			}
		}

		auth, ok := s.authenticateRequest(r)
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}

		if err := s.verifyCSRF(r.Context(), r, auth); err != nil {
			writeJSONError(w, http.StatusForbidden, "csrf_invalid", err.Error())
			return
		}

		if next != nil {
			next.ServeHTTP(w, r.WithContext(withAuthContext(r.Context(), auth)))
		}
	})
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	if s.isDaemonMode() {
		if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
			writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
			return
		}
	}
	s.manifest.ServeAsset(w, r)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if s.isDaemonMode() {
		if ok, reason := s.checkDaemonHostAndOrigin(r); !ok {
			writeJSONError(w, http.StatusForbidden, "forbidden", "blocked by daemon "+reason+" guard")
			return
		}
		// In daemon mode, always serve SPA shell so unauthenticated browsers render the bootstrap code form.
		s.manifest.ServeIndex(w, r)
		return
	}

	// Remote mode: require authenticated AS session cookie on HTML navigation; otherwise 302 redirect.
	if _, ok := s.authenticateRequest(r); !ok {
		returnTo := SanitizeReturnTo(r.URL.RequestURI())
		target := s.loginRedirectURL(returnTo)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
		return
	}

	s.manifest.ServeIndex(w, r)
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var csrfToken string
	if auth.Kind == authKindCookie && auth.SessionID != "" {
		if key, err := s.resolveCSRFKey(r.Context()); err == nil {
			csrfToken = ComputeCSRFToken(key, auth.SessionID)
		}
	}

	features := map[string]bool{
		"calendar":     true,
		"approvals":    s.deps.StudioDecider != nil,
		"drafts":       s.draftsStore() != nil,
		"analytics":    s.analyticsStore() != nil,
		"pdf":          s.deps.PDFRenderer != nil,
		"sse":          s.sse != nil,
		"crm_flows":    s.deps.EnableIGDM && s.deps.EnableIGAutoDM && s.deps.CRMFlows != nil,
		"review_links": s.isRemoteMode() && s.deps.ReviewLinks != nil,
	}
	for k, v := range s.deps.Features {
		features[k] = v
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"principal_id": auth.PrincipalID,
		"mode":         s.normalizedMode(),
		"auth_kind":    string(auth.Kind),
		"readonly":     s.deps.ReadOnly,
		"dry_run":      s.deps.DryRun,
		"features":     features,
		"csrf_token":   csrfToken,
	})
}

func (s *Server) isDaemonMode() bool {
	return isDaemonModeStr(s.deps.Mode)
}

func isDaemonModeStr(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "daemon", "local-daemon":
		return true
	default:
		return false
	}
}

func (s *Server) normalizedMode() string {
	if s.isDaemonMode() {
		return "daemon"
	}
	if strings.EqualFold(strings.TrimSpace(s.deps.Mode), "remote") {
		return "remote"
	}
	return strings.TrimSpace(s.deps.Mode)
}

func (s *Server) resolveDaemonBearer() []byte {
	if s.deps.DaemonBearer != nil {
		return s.deps.DaemonBearer()
	}
	return nil
}

func (s *Server) resolveCSRFKey(ctx context.Context) ([]byte, error) {
	if s.deps.CSRFKeyFn != nil {
		k, err := s.deps.CSRFKeyFn(ctx)
		if err != nil {
			return nil, err
		}
		if len(k) == 0 {
			return nil, errors.New("webui: empty csrf key")
		}
		return k, nil
	}
	if len(s.deps.CSRFKey) > 0 {
		return s.deps.CSRFKey, nil
	}
	s.csrfMu.Lock()
	defer s.csrfMu.Unlock()
	if len(s.ephemCSRFK) == 0 {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("webui: generate ephemeral csrf key: %w", err)
		}
		s.ephemCSRFK = buf
	}
	return s.ephemCSRFK, nil
}

func (s *Server) loginRedirectURL(returnTo string) string {
	safe := SanitizeReturnTo(returnTo)
	if s.deps.LoginURL != nil {
		return s.deps.LoginURL(safe)
	}
	return "/login?return_to=" + url.QueryEscape(safe)
}

func (s *Server) draftsStore() *drafts.Store {
	if s.deps.Drafts != nil {
		return s.deps.Drafts
	}
	if s.deps.DB != nil {
		return drafts.NewStore(s.deps.DB, drafts.WithClock(s.clk))
	}
	return nil
}

func (s *Server) analyticsStore() *analytics.Store {
	if s.deps.Analytics != nil {
		return s.deps.Analytics
	}
	if s.deps.DB != nil {
		return analytics.NewStore(s.deps.DB, s.clk, nil)
	}
	return nil
}

func (s *Server) publishEvent(principalID, eventType string, data any) {
	if s.sse != nil {
		s.sse.Publish(principalID, eventType, data)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error":   code,
		"message": message,
	})
}

func writeDomainError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if e, ok := errs.As(err); ok {
		status := httpStatusForErrCode(e.Code)
		payload := map[string]any{
			"error":   string(e.Code),
			"message": e.Error(),
		}
		if len(e.Details) > 0 {
			payload["details"] = e.Details
		}
		if e.Hint != "" {
			payload["hint"] = e.Hint
		}
		writeJSON(w, status, payload)
		return
	}
	writeJSONError(w, http.StatusInternalServerError, "internal", "internal server error")
}

func httpStatusForErrCode(code errs.Code) int {
	switch code {
	case errs.CodeInvalidArgument,
		errs.CodeMediaInvalid,
		errs.CodeURLBlocked,
		errs.CodeAccountRequired,
		errs.CodeAccountIneligible,
		errs.CodeUnsupportedProfile:
		return http.StatusBadRequest
	case errs.CodeNotFound:
		return http.StatusNotFound
	case errs.CodeConflict, errs.CodeConfirmationMismatch, errs.CodeConfirmationCodeInvalid:
		return http.StatusConflict
	case errs.CodeConfirmationDenied,
		errs.CodeMissingScope,
		errs.CodePolicyViolation,
		errs.CodeToolDisabled,
		errs.CodeReauthRequired:
		return http.StatusForbidden
	case errs.CodeApprovalExpired, errs.CodeApprovalUsed:
		return http.StatusGone
	case errs.CodeRateLimited, errs.CodeQuotaExceeded:
		return http.StatusTooManyRequests
	case errs.CodeUnavailable,
		errs.CodeCircuitOpen,
		errs.CodeKEKUnavailable,
		errs.CodeMediaUnreachable:
		return http.StatusServiceUnavailable
	case errs.CodeUpstreamError:
		return http.StatusBadGateway
	case errs.CodeInternal:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}
