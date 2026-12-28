package confirm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// ApprovalPageCSP is the strict Content-Security-Policy applied to every /approve/* response.
	ApprovalPageCSP = "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'"

	// approvalPageMaxFormBytes bounds POST form bodies on /approve/{token}.
	approvalPageMaxFormBytes = 64 << 10

	// asSessionCookieHTTPS and asSessionCookieHTTP mirror authserver session cookie names
	// without creating a circular import.
	asSessionCookieHTTPS = "__Host-tim_as"
	asSessionCookieHTTP  = "tim_as"
)

// SessionLookup resolves the authenticated browser session from an incoming HTTP request.
// It returns (principalID, sessionID, ok).
type SessionLookup interface {
	LookupRequest(r *http.Request) (principalID string, sessionID string, ok bool)
}

// SessionLookupFunc adapts a function to SessionLookup.
type SessionLookupFunc func(r *http.Request) (principalID string, sessionID string, ok bool)

// LookupRequest implements SessionLookup.
func (f SessionLookupFunc) LookupRequest(r *http.Request) (string, string, bool) {
	if f == nil {
		return "", "", false
	}
	return f(r)
}

// AdaptPrincipalLookup wraps a principal-only session lookup (such as authserver.SessionLookup)
// into a SessionLookup without importing internal/authserver. It derives sessionID from the
// SHA-256 hash of the session cookie (__Host-tim_as or tim_as, or custom cookieNames).
func AdaptPrincipalLookup(fn func(r *http.Request) (principalID string, ok bool), cookieNames ...string) SessionLookup {
	names := cookieNames
	if len(names) == 0 {
		names = []string{asSessionCookieHTTPS, asSessionCookieHTTP}
	}
	return SessionLookupFunc(func(r *http.Request) (string, string, bool) {
		if fn == nil || r == nil {
			return "", "", false
		}
		principalID, ok := fn(r)
		if !ok || strings.TrimSpace(principalID) == "" {
			return "", "", false
		}
		for _, name := range names {
			if c, err := r.Cookie(name); err == nil && strings.TrimSpace(c.Value) != "" {
				return principalID, HashToken(c.Value), true
			}
		}
		return principalID, principalID, true
	})
}

// NewCookieSessionLookup returns a SessionLookup that validates the AS session cookie
// (__Host-tim_as or tim_as) directly against the as_sessions SQLite table.
func NewCookieSessionLookup(db *store.DB, clk clock.Clock) SessionLookup {
	if clk == nil {
		clk = clock.Real{}
	}
	return SessionLookupFunc(func(r *http.Request) (string, string, bool) {
		if db == nil || r == nil {
			return "", "", false
		}
		for _, name := range []string{asSessionCookieHTTPS, asSessionCookieHTTP} {
			c, err := r.Cookie(name)
			if err != nil || strings.TrimSpace(c.Value) == "" {
				continue
			}
			hash := HashToken(c.Value)
			var (
				storedHash  string
				principalID string
				expiresStr  string
				revokedStr  string
			)
			qErr := db.SQL().QueryRowContext(r.Context(), `
				SELECT session_hash, principal_id, expires_at, revoked_at
				FROM as_sessions
				WHERE session_hash = ?
			`, hash).Scan(&storedHash, &principalID, &expiresStr, &revokedStr)
			if qErr != nil {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
				continue
			}
			if revokedStr != "" || principalID == "" {
				continue
			}
			expiresAt, pErr := parseLinkTime(expiresStr)
			if pErr != nil || expiresAt.IsZero() || !clk.Now().UTC().Before(expiresAt) {
				continue
			}
			return principalID, hash, true
		}
		return "", "", false
	})
}

// PageOps is the minimal operation-service port required by NewApprovalPage.
// *ops.Service satisfies this interface directly without introducing a circular import.
type PageOps interface {
	Approve(ctx context.Context, approval Approval) (domain.Operation, error)
	Reject(ctx context.Context, opID, principal string) (domain.Operation, error)
	Schedule(ctx context.Context, approval Approval, runAt time.Time, codec *StateCodec, enq jobs.Enqueuer) (domain.Operation, jobs.JobID, error)
}

// PageDeps configures the remote approval web page handler created by NewApprovalPage (STORY-12-02).
type PageDeps struct {
	Links         *LinkIssuer
	Ops           PageOps
	Jobs          jobs.Enqueuer
	Sessions      SessionLookup
	Audit         *audit.Log
	Clock         clock.Clock
	CSRFKey       []byte
	CSRFKeyFn     func(ctx context.Context) ([]byte, error)
	GrantCodec    *StateCodec
	GrantCodecFn  func(ctx context.Context) (*StateCodec, error)
	LoginURL      func(returnTo string) string
	AccountHandle func(ctx context.Context, accountID string) string
}

type approvedJobPayload struct {
	OpID  string         `json:"op_id"`
	Grant ScheduledGrant `json:"grant"`
}

type approvalPage struct {
	deps PageDeps
	clk  clock.Clock
}

// NewApprovalPage constructs the HTTP handler serving GET/POST /approve/{token} (STORY-12-02).
func NewApprovalPage(deps PageDeps) http.Handler {
	clk := deps.Clock
	if clk == nil {
		if deps.Links != nil && deps.Links.clk != nil {
			clk = deps.Links.clk
		} else {
			clk = clock.Real{}
		}
	}
	if len(deps.CSRFKey) > 0 {
		cp := make([]byte, len(deps.CSRFKey))
		copy(cp, deps.CSRFKey)
		deps.CSRFKey = cp
	}
	return &approvalPage{
		deps: deps,
		clk:  clk,
	}
}

func setApprovalSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", ApprovalPageCSP)
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

func (p *approvalPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setApprovalSecurityHeaders(w)

	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		p.renderStatus(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method Not Allowed", "Only GET and POST requests are supported.")
		return
	}

	rawToken, ok := extractApprovalToken(r.URL.Path)
	if !ok {
		p.renderStatus(w, http.StatusNotFound, "not_found", "Not Found", "Approval link not found.")
		return
	}

	if p.deps.Links == nil || p.deps.Links.db == nil || p.deps.Ops == nil || p.deps.Sessions == nil {
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Approval page is not configured.")
		return
	}

	ctx := r.Context()
	link, err := p.deps.Links.Lookup(ctx, rawToken)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
			p.renderStatus(w, http.StatusNotFound, "not_found", "Not Found", "Approval link not found.")
			return
		}
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Unable to load approval link.")
		return
	}

	principalID, sessionID, loggedIn := p.deps.Sessions.LookupRequest(r)
	if !loggedIn || strings.TrimSpace(principalID) == "" {
		returnTo := "/approve/" + rawToken
		target := p.loginRedirectURL(returnTo)
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusFound)
		return
	}

	op, err := p.deps.Links.db.Operations().Get(ctx, link.OpID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			p.renderStatus(w, http.StatusNotFound, "not_found", "Not Found", "Approval link not found.")
			return
		}
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Unable to load operation.")
		return
	}

	if principalID != op.PrincipalID {
		p.recordForeignPrincipal(ctx, principalID, op)
		p.renderStatus(w, http.StatusForbidden, string(errs.CodeConfirmationDenied), "Forbidden", "This approval belongs to another account.")
		return
	}

	switch r.Method {
	case http.MethodGet:
		p.handleGet(w, r, rawToken, link, op, sessionID)
	case http.MethodPost:
		p.handlePost(w, r, rawToken, link, op, principalID, sessionID)
	}
}

func (p *approvalPage) handleGet(
	w http.ResponseWriter,
	r *http.Request,
	rawToken string,
	link LinkRecord,
	op domain.Operation,
	sessionID string,
) {
	if status, code, title, msg, terminal := p.checkLinkAndOpState(link, op); terminal {
		p.renderStatus(w, status, code, title, msg)
		return
	}

	csrfKey, err := p.resolveCSRFKey(r.Context())
	if err != nil {
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Approval page signing key is unavailable.")
		return
	}

	csrfToken := computeApprovalCSRF(csrfKey, sessionID, link.TokenHash)
	digestPrefix := op.PayloadDigest
	if len(digestPrefix) > 12 {
		digestPrefix = digestPrefix[:12]
	}

	var scheduleAt string
	if !op.ScheduledAt.IsZero() {
		scheduleAt = op.ScheduledAt.UTC().Format(time.RFC3339)
	}

	data := previewPageData{
		Title:        "Approve Operation",
		Account:      p.resolveAccountHandle(r.Context(), op.AccountID),
		Kind:         op.Kind,
		PreviewText:  op.PreviewText,
		Media:        extractPreviewMedia(op.IntentJSON),
		ScheduleAt:   scheduleAt,
		DigestPrefix: digestPrefix,
		ExpiresAt:    link.ExpiresAt.UTC().Format(time.RFC3339),
		ActionURL:    "/approve/" + rawToken,
		CSRF:         csrfToken,
	}

	var buf bytes.Buffer
	if err := approvalPreviewTmpl.Execute(&buf, data); err != nil {
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to render approval page.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (p *approvalPage) handlePost(
	w http.ResponseWriter,
	r *http.Request,
	rawToken string,
	link LinkRecord,
	op domain.Operation,
	principalID string,
	sessionID string,
) {
	ctx := r.Context()

	r.Body = http.MaxBytesReader(w, r.Body, approvalPageMaxFormBytes)
	if err := r.ParseForm(); err != nil {
		p.renderStatus(w, http.StatusBadRequest, string(errs.CodeInvalidArgument), "Bad Request", "Invalid form submission.")
		return
	}

	// Strictly read from POST body only (never query string).
	gotCSRF := r.PostFormValue("csrf")
	action := strings.TrimSpace(r.PostFormValue("action"))

	csrfKey, err := p.resolveCSRFKey(ctx)
	if err != nil {
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Approval page signing key is unavailable.")
		return
	}
	expectedCSRF := computeApprovalCSRF(csrfKey, sessionID, link.TokenHash)
	if gotCSRF == "" || subtle.ConstantTimeCompare([]byte(gotCSRF), []byte(expectedCSRF)) != 1 {
		p.renderStatus(w, http.StatusForbidden, "csrf_invalid", "Forbidden", "Invalid or missing CSRF token.")
		return
	}

	switch action {
	case "approve":
		p.handleApprove(w, ctx, rawToken, op, principalID)
	case "reject":
		p.handleReject(w, ctx, rawToken, op, principalID)
	default:
		p.renderStatus(w, http.StatusBadRequest, string(errs.CodeInvalidArgument), "Bad Request", "Unsupported action.")
	}
}

func (p *approvalPage) handleApprove(
	w http.ResponseWriter,
	ctx context.Context,
	rawToken string,
	op domain.Operation,
	principalID string,
) {
	approval, err := p.deps.Links.Consume(ctx, rawToken, principalID, op)
	if err != nil {
		p.renderConsumeError(w, err)
		return
	}

	approvedOp, err := p.deps.Ops.Approve(ctx, approval)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeConflict {
			if phase, _ := e.Details["phase"].(string); phase == string(domain.EXPIRED) {
				p.renderStatus(w, http.StatusGone, string(errs.CodeApprovalExpired), "Link Expired", "This approval link has expired.")
				return
			}
			p.renderStatus(w, http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used.")
			return
		}
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to approve operation.")
		return
	}

	codec, err := p.resolveGrantCodec(ctx)
	if err != nil {
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Approval grant codec is unavailable.")
		return
	}

	now := p.clk.Now().UTC()
	if !approvedOp.ScheduledAt.IsZero() && approvedOp.ScheduledAt.UTC().After(now) {
		if p.deps.Jobs == nil {
			p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Job scheduler is unavailable.")
			return
		}
		if _, _, err := p.deps.Ops.Schedule(ctx, approval, approvedOp.ScheduledAt.UTC(), codec, p.deps.Jobs); err != nil {
			p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to schedule approved operation.")
			return
		}
		p.renderStatus(w, http.StatusOK, "approved", "Approved", "Operation approved and scheduled for publishing.")
		return
	}

	if p.deps.Jobs != nil {
		grant, err := SealApproved(codec, approval, approvedOp)
		if err != nil {
			p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to seal approval grant.")
			return
		}
		payloadBytes, err := json.Marshal(approvedJobPayload{
			OpID:  approvedOp.ID,
			Grant: grant,
		})
		if err != nil {
			p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to encode execution job.")
			return
		}
		if _, err := p.deps.Jobs.Enqueue(ctx, jobs.Job{
			Kind:        jobs.KindExecuteApproved,
			PayloadJSON: payloadBytes,
			DedupeKey:   "execute_approved:" + approvedOp.ID,
		}, now); err != nil {
			p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to enqueue approved operation.")
			return
		}
	}

	p.renderStatus(w, http.StatusOK, "approved", "Approved", "Operation approved and queued for publishing.")
}

func (p *approvalPage) handleReject(
	w http.ResponseWriter,
	ctx context.Context,
	rawToken string,
	op domain.Operation,
	principalID string,
) {
	if op.Phase != domain.PREPARED {
		if op.Phase == domain.EXPIRED {
			p.renderStatus(w, http.StatusGone, string(errs.CodeApprovalExpired), "Link Expired", "This approval link has expired.")
			return
		}
		p.renderStatus(w, http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used.")
		return
	}

	if err := p.deps.Links.MarkUsed(ctx, rawToken); err != nil {
		p.renderConsumeError(w, err)
		return
	}

	if _, err := p.deps.Ops.Reject(ctx, op.ID, principalID); err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeConflict {
			p.renderStatus(w, http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used.")
			return
		}
		p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Failed to reject operation.")
		return
	}

	p.renderStatus(w, http.StatusOK, "rejected", "Rejected", "Operation rejected and cancelled.")
}

func (p *approvalPage) checkLinkAndOpState(link LinkRecord, op domain.Operation) (status int, code, title, msg string, terminal bool) {
	if !link.UsedAt.IsZero() {
		return http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used.", true
	}
	now := p.clk.Now().UTC()
	if !now.Before(link.ExpiresAt) || (!op.ExpiresAt.IsZero() && !now.Before(op.ExpiresAt.UTC())) {
		return http.StatusGone, string(errs.CodeApprovalExpired), "Link Expired", "This approval link has expired.", true
	}
	if op.Phase != domain.PREPARED {
		if op.Phase == domain.EXPIRED {
			return http.StatusGone, string(errs.CodeApprovalExpired), "Link Expired", "This approval link has expired.", true
		}
		return http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used.", true
	}
	return 0, "", "", "", false
}

func (p *approvalPage) renderConsumeError(w http.ResponseWriter, err error) {
	if e, ok := errs.As(err); ok {
		type pageErr struct {
			status  int
			code    string
			title   string
			message string
		}
		mapped := map[errs.Code]pageErr{
			errs.CodeApprovalUsed:       {http.StatusGone, string(errs.CodeApprovalUsed), "Already Used", "This approval link has already been used."},
			errs.CodeApprovalExpired:    {http.StatusGone, string(errs.CodeApprovalExpired), "Link Expired", "This approval link has expired."},
			errs.CodeConfirmationDenied: {http.StatusForbidden, string(errs.CodeConfirmationDenied), "Forbidden", "This approval belongs to another account."},
			errs.CodeNotFound:           {http.StatusNotFound, "not_found", "Not Found", "Approval link not found."},
		}
		if pe, found := mapped[e.Code]; found {
			p.renderStatus(w, pe.status, pe.code, pe.title, pe.message)
			return
		}
	}
	p.renderStatus(w, http.StatusInternalServerError, "internal", "Server Error", "Unable to process approval.")
}

func (p *approvalPage) recordForeignPrincipal(ctx context.Context, actorPrincipal string, op domain.Operation) {
	if p.deps.Audit == nil {
		return
	}
	_, _ = p.deps.Audit.Append(ctx, audit.Entry{
		At:          p.clk.Now().UTC(),
		PrincipalID: actorPrincipal,
		Actor:       "human:" + actorPrincipal,
		Action:      "approval_denied",
		Target:      op.ID,
		OpID:        op.ID,
		Detail: map[string]any{
			"reason":             "foreign_principal",
			"owner_principal_id": op.PrincipalID,
		},
	})
}

func (p *approvalPage) resolveCSRFKey(ctx context.Context) ([]byte, error) {
	if p.deps.CSRFKeyFn != nil {
		key, err := p.deps.CSRFKeyFn(ctx)
		if err != nil {
			return nil, err
		}
		if len(key) == 0 {
			return nil, errors.New("confirm: empty CSRF key")
		}
		return key, nil
	}
	if len(p.deps.CSRFKey) > 0 {
		return p.deps.CSRFKey, nil
	}
	if p.deps.GrantCodec != nil && len(p.deps.GrantCodec.key) > 0 {
		return p.deps.GrantCodec.key, nil
	}
	return nil, errors.New("confirm: CSRF key is not configured")
}

func (p *approvalPage) resolveGrantCodec(ctx context.Context) (*StateCodec, error) {
	if p.deps.GrantCodecFn != nil {
		codec, err := p.deps.GrantCodecFn(ctx)
		if err != nil {
			return nil, err
		}
		if codec == nil || len(codec.key) == 0 {
			return nil, errors.New("confirm: empty grant codec")
		}
		return codec, nil
	}
	if p.deps.GrantCodec != nil && len(p.deps.GrantCodec.key) > 0 {
		return p.deps.GrantCodec, nil
	}
	key, err := p.resolveCSRFKey(ctx)
	if err != nil {
		return nil, err
	}
	c := NewStateCodec(key)
	return &c, nil
}

func (p *approvalPage) loginRedirectURL(returnTo string) string {
	if p.deps.LoginURL != nil {
		return p.deps.LoginURL(returnTo)
	}
	return "/login?return_to=" + url.QueryEscape(returnTo)
}

func (p *approvalPage) resolveAccountHandle(ctx context.Context, accountID string) string {
	if p.deps.AccountHandle != nil {
		if h := strings.TrimSpace(p.deps.AccountHandle(ctx, accountID)); h != "" {
			return h
		}
	}
	if p.deps.Links != nil && p.deps.Links.db != nil && strings.TrimSpace(accountID) != "" {
		var handle string
		err := p.deps.Links.db.SQL().QueryRowContext(ctx,
			`SELECT handle FROM accounts WHERE id = ?`, accountID,
		).Scan(&handle)
		if err == nil && strings.TrimSpace(handle) != "" {
			return handle
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return accountID
		}
	}
	return accountID
}

func (p *approvalPage) renderStatus(w http.ResponseWriter, status int, code, title, message string) {
	var buf bytes.Buffer
	if err := approvalStatusTmpl.Execute(&buf, statusPageData{
		Title:   title,
		Code:    code,
		Message: message,
	}); err != nil {
		http.Error(w, title, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func computeApprovalCSRF(key []byte, sessionID, tokenHash string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(sessionID))
	_, _ = mac.Write([]byte(":"))
	_, _ = mac.Write([]byte(tokenHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func extractApprovalToken(path string) (string, bool) {
	const prefix = "/approve/"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	token := strings.TrimPrefix(path, prefix)
	if token == "" || strings.ContainsAny(token, "/ \t\r\n") {
		return "", false
	}
	return token, true
}

type previewMediaItem struct {
	Kind    string
	Host    string
	AltText string
}

func extractPreviewMedia(intentJSON string) []previewMediaItem {
	if strings.TrimSpace(intentJSON) == "" {
		return nil
	}
	var raw struct {
		Media []domain.MediaRef `json:"media"`
	}
	if err := json.Unmarshal([]byte(intentJSON), &raw); err != nil || len(raw.Media) == 0 {
		return nil
	}
	out := make([]previewMediaItem, 0, len(raw.Media))
	for _, m := range raw.Media {
		host := ""
		if m.URL != "" {
			if u, err := url.Parse(m.URL); err == nil {
				host = u.Host
			}
		}
		if host == "" && m.StagedID != "" {
			host = "staged"
		}
		kind := string(m.Kind)
		if kind == "" {
			kind = "media"
		}
		out = append(out, previewMediaItem{
			Kind:    kind,
			Host:    host,
			AltText: m.AltText,
		})
	}
	return out
}

type previewPageData struct {
	Title        string
	Account      string
	Kind         string
	PreviewText  string
	Media        []previewMediaItem
	ScheduleAt   string
	DigestPrefix string
	ExpiresAt    string
	ActionURL    string
	CSRF         string
}

type statusPageData struct {
	Title   string
	Code    string
	Message string
}

var approvalPreviewTmpl = template.Must(template.New("approval_preview").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>{{.Title}}</title>
</head>
<body>
<main data-code="ok">
<h1>{{.Title}}</h1>
<dl>
<dt>Account</dt><dd>{{.Account}}</dd>
<dt>Operation</dt><dd>{{.Kind}}</dd>
<dt>Digest</dt><dd>{{.DigestPrefix}}</dd>
<dt>Expires</dt><dd>{{.ExpiresAt}}</dd>
{{- if .ScheduleAt}}
<dt>Scheduled At</dt><dd>{{.ScheduleAt}}</dd>
{{- end}}
</dl>
<section>
<h2>Preview</h2>
<pre>{{.PreviewText}}</pre>
{{- if .Media}}
<ul>
{{- range .Media}}
<li>{{.Kind}}{{if .Host}} ({{.Host}}){{end}}{{if .AltText}} - {{.AltText}}{{end}}</li>
{{- end}}
</ul>
{{- end}}
</section>
<form id="approval" method="post" action="{{.ActionURL}}">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit" name="action" value="approve">Approve</button>
<button type="submit" name="action" value="reject">Reject</button>
</form>
</main>
</body>
</html>
`))

var approvalStatusTmpl = template.Must(template.New("approval_status").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>{{.Title}}</title>
</head>
<body>
<main data-code="{{.Code}}">
<h1>{{.Title}}</h1>
<p>{{.Message}}</p>
</main>
</body>
</html>
`))

// ApprovedJobDedupeKey returns the canonical deduplication key for an execute_approved job.
func ApprovedJobDedupeKey(opID string) string {
	return fmt.Sprintf("execute_approved:%s", opID)
}
