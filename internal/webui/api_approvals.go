package webui

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const maxStudioJSONBody = 256 << 10

type untrustedEnvelope struct {
	Text      string `json:"text"`
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
}

// UntrustedEnvelope wraps external/user-supplied text with explicit untrusted metadata
// for Web Studio JSON responses.
type UntrustedEnvelope = untrustedEnvelope

type approvalMediaRef struct {
	StagedID string `json:"staged_id,omitempty"`
	URL      string `json:"url,omitempty"`
	Kind     string `json:"kind,omitempty"`
	AltText  string `json:"alt_text,omitempty"`
}

type approvalIntentPreview struct {
	Text         string `json:"text,omitempty"`
	Caption      string `json:"caption,omitempty"`
	FirstComment string `json:"first_comment,omitempty"`
	MediaType    string `json:"media_type,omitempty"`
	Platform     string `json:"platform,omitempty"`
}

type approvalItemView struct {
	OpID          string                `json:"op_id"`
	ShortID       string                `json:"short_id"`
	Kind          string                `json:"kind"`
	Account       string                `json:"account"`
	Phase         domain.Phase          `json:"phase"`
	SafetyClass   string                `json:"safety_class"`
	ReauthPhrase  string                `json:"reauth_phrase,omitempty"`
	Preview       untrustedEnvelope     `json:"preview"`
	PreviewText   string                `json:"preview_text"`
	PayloadDigest string                `json:"payload_digest"`
	DigestPrefix  string                `json:"digest_prefix"`
	ScheduledAt   string                `json:"scheduled_at,omitempty"`
	ExpiresAt     string                `json:"expires_at,omitempty"`
	CreatedAt     string                `json:"created_at"`
	UpdatedAt     string                `json:"updated_at"`
	MediaRefs     []approvalMediaRef    `json:"media_refs,omitempty"`
	IntentPreview approvalIntentPreview `json:"intent_preview"`
	Events        []ops.OpEventView     `json:"events,omitempty"`
}

func (s *Server) handleApprovalsList(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.Ops == nil || s.deps.DB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "operations service is not configured")
		return
	}

	phases := []domain.Phase{domain.PREPARED}
	if rawPhase := strings.TrimSpace(r.URL.Query().Get("phase")); rawPhase != "" {
		parsed, err := domain.ParsePhase(strings.ToUpper(rawPhase))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid phase filter")
			return
		}
		phases = []domain.Phase{parsed}
	}

	page, err := s.deps.Ops.List(r.Context(), auth.PrincipalID, ops.ListFilter{
		Phases:  phases,
		Account: strings.TrimSpace(r.URL.Query().Get("account")),
		Limit:   ops.MaxListLimit,
		Cursor:  strings.TrimSpace(r.URL.Query().Get("cursor")),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	items := make([]approvalItemView, 0, len(page.Items))
	for _, sum := range page.Items {
		op, getErr := s.deps.DB.Operations().Get(r.Context(), sum.OpID)
		if getErr != nil || op.PrincipalID != auth.PrincipalID {
			continue
		}
		items = append(items, buildApprovalView(op, nil))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"next_cursor": page.NextCursor,
	})
}

func (s *Server) handleApprovalGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.Ops == nil || s.deps.DB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "operations service is not configured")
		return
	}

	opID := strings.TrimSpace(r.PathValue("op_id"))
	view, err := s.deps.Ops.Get(r.Context(), auth.PrincipalID, opID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	op, err := s.deps.DB.Operations().Get(r.Context(), opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", "operation not found")
			return
		}
		writeDomainError(w, err)
		return
	}
	if op.PrincipalID != auth.PrincipalID {
		writeJSONError(w, http.StatusNotFound, "not_found", "operation not found")
		return
	}

	writeJSON(w, http.StatusOK, buildApprovalView(op, view.Events))
}

type decisionRequest struct {
	Decision       string `json:"decision"`
	ExpectedDigest string `json:"expected_digest"`
	ScheduleAt     string `json:"schedule_at"`
	ReauthConfirm  string `json:"reauth_confirm"`
	EditedText     string `json:"edited_text"`
}

func (s *Server) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.ReadOnly {
		writeJSONError(w, http.StatusForbidden, "readonly_mode", "server is running in --readonly mode")
		return
	}
	// CRITICAL INVARIANT: Bearer-only callers (AI agents / programmatic tokens) MUST NEVER
	// self-approve operations via Web Studio. Only authenticated human browser cookie sessions
	// with verified X-CSRF-Token may decide approvals.
	if auth.Kind != authKindCookie || strings.TrimSpace(auth.SessionID) == "" {
		writeJSONError(w, http.StatusForbidden, "human_session_required", "approval decisions require an authenticated human browser session")
		return
	}
	if s.deps.StudioDecider == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "studio confirmation decider is not configured")
		return
	}

	opID := strings.TrimSpace(r.PathValue("op_id"))
	if opID == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "op_id is required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStudioJSONBody)
	var req decisionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "invalid JSON request body")
		return
	}

	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if decision == "edit_reprepare" {
		s.handleApprovalEditReprepare(w, r, auth, opID, req)
		return
	}

	var schedAt time.Time
	if rawSched := strings.TrimSpace(req.ScheduleAt); rawSched != "" {
		parsed, err := time.Parse(time.RFC3339, rawSched)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "schedule_at must be a valid RFC3339 timestamp")
			return
		}
		schedAt = parsed.UTC()
	}

	updatedOp, jobID, err := s.deps.StudioDecider.Decide(r.Context(), confirm.StudioDecision{
		OpID:           opID,
		PrincipalID:    auth.PrincipalID,
		SessionID:      auth.SessionID,
		ExpectedDigest: strings.TrimSpace(req.ExpectedDigest),
		Decision:       decision,
		ScheduleAt:     schedAt,
		ReauthConfirm:  req.ReauthConfirm,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "op.updated", map[string]any{
		"op_id":    updatedOp.ID,
		"phase":    string(updatedOp.Phase),
		"decision": decision,
	})

	resp := map[string]any{
		"op_id":   updatedOp.ID,
		"phase":   string(updatedOp.Phase),
		"channel": updatedOp.ConfirmChannel,
	}
	if jobID != "" {
		resp["job_id"] = string(jobID)
	}
	if !updatedOp.ScheduledAt.IsZero() {
		resp["scheduled_at"] = updatedOp.ScheduledAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleApprovalEditReprepare cancels a PREPARED non-destructive post operation and prepares
// a brand-new operation with the edited copy, minting a fresh op_id and payload_digest.
func (s *Server) handleApprovalEditReprepare(
	w http.ResponseWriter,
	r *http.Request,
	auth authContext,
	opID string,
	req decisionRequest,
) {
	if s.deps.Ops == nil || s.deps.DB == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "operations service is not configured")
		return
	}
	op, err := s.deps.DB.Operations().Get(r.Context(), opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", "operation not found")
			return
		}
		writeDomainError(w, err)
		return
	}
	if op.PrincipalID != auth.PrincipalID {
		writeJSONError(w, http.StatusNotFound, "not_found", "operation not found")
		return
	}
	if op.Phase != domain.PREPARED {
		writeJSONError(w, http.StatusConflict, "conflict", "only PREPARED operations can be edited and re-prepared")
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(req.ExpectedDigest)), []byte(op.PayloadDigest)) != 1 {
		writeJSONError(w, http.StatusConflict, "conflict", "payload digest mismatch")
		return
	}
	if confirm.ClassifyOperation(op) == confirm.ClassDestructive {
		writeJSONError(w, http.StatusForbidden, "confirmation_denied", "destructive operations cannot be edited inline")
		return
	}

	edited := strings.TrimSpace(req.EditedText)
	if edited == "" {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "edited_text is required")
		return
	}

	var (
		newIntent  domain.Intent
		newPreview string
	)
	switch domain.Kind(op.Kind) {
	case domain.KindPost, domain.KindQuote:
		var pi domain.PostIntent
		if err := json.Unmarshal([]byte(op.IntentJSON), &pi); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "operation intent cannot be edited")
			return
		}
		pi.Text = edited
		newIntent = pi
		newPreview = fmt.Sprintf("Threads %s (%s): %s", pi.Kind(), op.AccountID, edited)
	case domain.KindIGPublish:
		var ig domain.IGPostIntent
		if err := json.Unmarshal([]byte(op.IntentJSON), &ig); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_argument", "operation intent cannot be edited")
			return
		}
		ig.Caption = edited
		newIntent = ig
		newPreview = fmt.Sprintf("Instagram publish (%s): %s", op.AccountID, edited)
	case domain.KindReply,
		domain.KindChain,
		domain.KindRepost,
		domain.KindHideReply,
		domain.KindUnhideReply,
		domain.KindDeletePost,
		domain.KindReviewReply,
		domain.KindDisconnect,
		domain.KindIGCommentReply,
		domain.KindIGCommentHide,
		domain.KindIGCommentDelete,
		domain.KindIGDMSend,
		domain.KindIGPrivateReply,
		domain.KindIGToggleComments,
		domain.KindIGDeleteMedia,
		domain.KindIGCollabRespond,
		domain.KindIGBatchCommentActions,
		domain.KindThreadsBatchReplyActions,
		domain.KindIGDMSetProfile:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "inline edit_reprepare is supported for post and ig_publish operations")
		return
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", "inline edit_reprepare is supported for post and ig_publish operations")
		return
	}

	if _, err := s.deps.Ops.CancelForPrincipal(r.Context(), auth.PrincipalID, op.ID, ops.HumanActor(auth.PrincipalID), "edited_in_studio"); err != nil {
		writeDomainError(w, err)
		return
	}

	fresh, err := s.deps.Ops.Prepare(r.Context(), ops.PrepareInput{
		Principal: auth.PrincipalID,
		AccountID: op.AccountID,
		Intent:    newIntent,
		Preview:   newPreview,
		Actor:     ops.HumanActor(auth.PrincipalID),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	s.publishEvent(auth.PrincipalID, "op.updated", map[string]any{
		"op_id":       fresh.ID,
		"replaced_id": op.ID,
		"phase":       string(fresh.Phase),
	})

	writeJSON(w, http.StatusCreated, buildApprovalView(fresh, nil))
}

func (s *Server) handleMediaPreview(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.deps.Stager == nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "staged media is not available")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	sm, err := s.deps.Stager.Get(r.Context(), auth.PrincipalID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if sm.State == media.StateReleased {
		writeJSONError(w, http.StatusGone, "gone", "staged media has been released")
		return
	}

	data, contentType, err := s.readStagedMediaBytes(r.Context(), sm)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "not_found", "staged media content not available")
		return
	}
	if contentType == "" {
		contentType = sm.ContentType
	}
	contentType = safePreviewContentType(contentType)

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data) // #nosec G705 -- binary media bytes served with allowlisted non-HTML Content-Type and nosniff
}

func safePreviewContentType(raw string) string {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	switch ct {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "video/mp4", "video/quicktime":
		return ct
	default:
		return "application/octet-stream"
	}
}

func (s *Server) readStagedMediaBytes(ctx context.Context, sm media.StagedMedia) ([]byte, string, error) {
	if s.deps.MediaReader != nil {
		return s.deps.MediaReader(ctx, sm)
	}
	if mh, ok := s.deps.MediaHost.(*media.MemHost); ok && mh != nil {
		if obj, exists := mh.Objects()[sm.Key]; exists {
			return obj.Data, obj.ContentType, nil
		}
	}
	if s.deps.Stager != nil && s.deps.Stager.LocalFilesAllowed() && strings.TrimSpace(sm.LocalPath) != "" {
		cleaned := filepath.Clean(sm.LocalPath)
		info, err := os.Stat(cleaned)
		if err != nil || !info.Mode().IsRegular() {
			return nil, "", errors.New("staged file unavailable")
		}
		data, err := os.ReadFile(cleaned) // #nosec G304 -- reading principal-owned staged media local_path in local/daemon mode only
		if err != nil {
			return nil, "", err
		}
		return data, sm.ContentType, nil
	}
	return nil, "", errors.New("media reader unavailable")
}

func buildApprovalView(op domain.Operation, events []ops.OpEventView) approvalItemView {
	class := confirm.ClassifyOperation(op)
	digestPrefix := op.PayloadDigest
	if len(digestPrefix) > 12 {
		digestPrefix = digestPrefix[:12]
	}

	view := approvalItemView{
		OpID:          op.ID,
		ShortID:       confirm.ShortOpID(op.ID),
		Kind:          op.Kind,
		Account:       op.AccountID,
		Phase:         op.Phase,
		SafetyClass:   string(class),
		Preview:       untrustedEnvelope{Text: op.PreviewText, Untrusted: true, Source: "meta"},
		PreviewText:   op.PreviewText,
		PayloadDigest: op.PayloadDigest,
		DigestPrefix:  digestPrefix,
		CreatedAt:     op.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:     op.UpdatedAt.UTC().Format(time.RFC3339),
		MediaRefs:     extractIntentMediaRefs(op.IntentJSON),
		IntentPreview: extractIntentPreview(op.Kind, op.IntentJSON),
		Events:        events,
	}
	if class == confirm.ClassDestructive {
		view.ReauthPhrase = confirm.DestructiveConfirmPhrase(op.ID)
	}
	if !op.ScheduledAt.IsZero() {
		view.ScheduledAt = op.ScheduledAt.UTC().Format(time.RFC3339)
	}
	if !op.ExpiresAt.IsZero() {
		view.ExpiresAt = op.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return view
}

func extractIntentMediaRefs(intentJSON string) []approvalMediaRef {
	if strings.TrimSpace(intentJSON) == "" {
		return nil
	}
	var raw struct {
		Media []domain.MediaRef `json:"media"`
		Items []struct {
			StagedID string `json:"staged_id"`
			URL      string `json:"url"`
			Kind     string `json:"kind"`
			AltText  string `json:"alt_text"`
		} `json:"items"`
		StagedID string `json:"staged_id"`
		ImageURL string `json:"image_url"`
		VideoURL string `json:"video_url"`
	}
	if err := json.Unmarshal([]byte(intentJSON), &raw); err != nil {
		return nil
	}
	var out []approvalMediaRef
	for _, m := range raw.Media {
		out = append(out, approvalMediaRef{
			StagedID: m.StagedID,
			URL:      m.URL,
			Kind:     string(m.Kind),
			AltText:  m.AltText,
		})
	}
	for _, it := range raw.Items {
		out = append(out, approvalMediaRef{
			StagedID: it.StagedID,
			URL:      it.URL,
			Kind:     it.Kind,
			AltText:  it.AltText,
		})
	}
	if len(out) == 0 && (raw.StagedID != "" || raw.ImageURL != "" || raw.VideoURL != "") {
		u := raw.ImageURL
		k := "image"
		if u == "" && raw.VideoURL != "" {
			u = raw.VideoURL
			k = "video"
		}
		out = append(out, approvalMediaRef{
			StagedID: raw.StagedID,
			URL:      u,
			Kind:     k,
		})
	}
	return out
}

func extractIntentPreview(kind, intentJSON string) approvalIntentPreview {
	out := approvalIntentPreview{Platform: platformForOpKind(kind)}
	if strings.TrimSpace(intentJSON) == "" {
		return out
	}
	var raw struct {
		Text         string `json:"text"`
		Caption      string `json:"caption"`
		FirstComment string `json:"first_comment"`
		MediaType    string `json:"media_type"`
		MediaKind    string `json:"media_kind"`
	}
	if err := json.Unmarshal([]byte(intentJSON), &raw); err != nil {
		return out
	}
	out.Text = raw.Text
	out.Caption = raw.Caption
	out.FirstComment = raw.FirstComment
	if raw.MediaType != "" {
		out.MediaType = raw.MediaType
	} else {
		out.MediaType = raw.MediaKind
	}
	return out
}

func platformForOpKind(kind string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(kind)), "ig_") {
		return "instagram"
	}
	return "threads"
}
