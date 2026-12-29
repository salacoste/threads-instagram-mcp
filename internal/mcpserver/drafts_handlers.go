package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

type draftView struct {
	ID               string          `json:"id"`
	Platform         string          `json:"platform"`
	Account          string          `json:"account,omitempty"`
	Status           string          `json:"status"`
	Title            string          `json:"title,omitempty"`
	Payload          json.RawMessage `json:"payload"`
	Tags             []string        `json:"tags"`
	Notes            string          `json:"notes,omitempty"`
	TargetScheduleAt string          `json:"target_schedule_at,omitempty"`
	PromotedOpID     string          `json:"promoted_op_id,omitempty"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

func toDraftView(d drafts.Draft) draftView {
	tags := d.Tags
	if tags == nil {
		tags = []string{}
	}
	return draftView{
		ID:               d.ID,
		Platform:         string(d.Platform),
		Account:          d.Account,
		Status:           string(d.Status),
		Title:            d.Title,
		Payload:          d.Payload,
		Tags:             tags,
		Notes:            d.Notes,
		TargetScheduleAt: d.TargetScheduleAt,
		PromotedOpID:     d.PromotedOpID,
		CreatedAt:        d.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        d.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func (s *Server) draftsStore() (*drafts.Store, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "drafts store is not configured")
	}
	return drafts.NewStore(s.opts.DB, drafts.WithClock(s.opts.Clock)), nil
}

func (s *Server) principalForDraftCall(ctx context.Context) string {
	if v, ok := ctx.Value(callMetaKey{}).(callMeta); ok && strings.TrimSpace(v.principal) != "" {
		return strings.TrimSpace(v.principal)
	}
	return s.resolvePrincipal(ctx)
}

// ---- draft_save ----------------------------------------------------------------------

type draftSaveArgs struct {
	ID                  string          `json:"id"`
	Platform            string          `json:"platform"`
	Account             *string         `json:"account"`
	Status              string          `json:"status"`
	Title               *string         `json:"title"`
	Payload             json.RawMessage `json:"payload"`
	Tags                []string        `json:"tags"`
	Notes               *string         `json:"notes"`
	TargetScheduleAt    *string         `json:"target_schedule_at"`
	SourceInspirationID string          `json:"source_inspiration_id"`
}

type draftSaveOutput struct {
	Draft   draftView         `json:"draft"`
	Lint    drafts.LintReport `json:"lint"`
	Created bool              `json:"created"`
}

func (s *Server) handleDraftSave(ctx context.Context, call Call) (Reply, error) {
	st, err := s.draftsStore()
	if err != nil {
		return nil, err
	}
	var args draftSaveArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	principal := s.principalForDraftCall(ctx)
	draftID := strings.TrimSpace(args.ID)
	isCreate := draftID == ""

	var (
		platform = drafts.Platform(strings.TrimSpace(args.Platform))
		status   = drafts.Status(strings.TrimSpace(args.Status))
		account  string
		title    string
		notes    string
		sched    string
		tags     []string
		payload  = bytes.TrimSpace(args.Payload)
	)

	if !isCreate {
		existing, err := st.Get(ctx, principal, draftID)
		if err != nil {
			return nil, err
		}
		if platform == "" {
			platform = existing.Platform
		}
		if status == "" {
			if drafts.ValidSaveStatus(existing.Status) {
				status = existing.Status
			} else {
				status = drafts.StatusIdea
			}
		}
		account = existing.Account
		title = existing.Title
		notes = existing.Notes
		sched = existing.TargetScheduleAt
		tags = existing.Tags
		if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
			payload = existing.Payload
		}
	} else {
		if status == "" {
			status = drafts.StatusIdea
		}
		if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
			payload = json.RawMessage(`{}`)
		}
	}

	if args.Account != nil {
		account = strings.TrimSpace(*args.Account)
	}
	if args.Title != nil {
		title = *args.Title
	}
	if args.Notes != nil {
		notes = *args.Notes
	}
	if args.TargetScheduleAt != nil {
		sched = strings.TrimSpace(*args.TargetScheduleAt)
	}
	if args.Tags != nil {
		tags = args.Tags
	}

	if srcInspID := strings.TrimSpace(args.SourceInspirationID); srcInspID != "" {
		inspStore, err := s.intelStore()
		if err != nil {
			return nil, err
		}
		if _, err := inspStore.GetInspiration(ctx, principal, srcInspID); err != nil {
			return nil, err
		}
		provTag := "inspired-by:" + srcInspID
		hasProv := false
		for _, existingTag := range tags {
			if strings.EqualFold(strings.TrimSpace(existingTag), provTag) {
				hasProv = true
				break
			}
		}
		if !hasProv {
			tags = append(append([]string(nil), tags...), provTag)
		}
	}

	if !drafts.ValidPlatform(platform) {
		return nil, errs.InvalidArgument("platform", "platform must be 'threads' or 'instagram'")
	}
	if !drafts.ValidSaveStatus(status) {
		return nil, errs.InvalidArgument("status", "status must be 'idea' or 'ready'")
	}
	if err := drafts.ValidateMetadata(title, tags, notes, sched); err != nil {
		return nil, err
	}
	if err := drafts.ValidatePayloadNoSecrets(payload); err != nil {
		return nil, err
	}

	// Strict payload validation when status == "ready".
	if status == drafts.StatusReady {
		if err := s.validateReadyDraftPayload(ctx, principal, platform, payload); err != nil {
			return nil, err
		}
	}

	saved, err := st.Save(ctx, drafts.Draft{
		ID:               draftID,
		PrincipalID:      principal,
		Platform:         platform,
		Account:          account,
		Status:           status,
		Title:            title,
		Payload:          payload,
		Tags:             tags,
		Notes:            notes,
		TargetScheduleAt: sched,
	})
	if err != nil {
		return nil, err
	}

	var mediaGetter drafts.MediaGetter
	if s.opts.Stager != nil {
		mediaGetter = s.opts.Stager
	}
	report := drafts.Lint(ctx, drafts.LintInput{
		Platform:    saved.Platform,
		PrincipalID: principal,
		DraftID:     saved.ID,
		Payload:     saved.Payload,
		Store:       st,
		Media:       mediaGetter,
		Now:         s.now(),
	})

	out := draftSaveOutput{
		Draft:   toDraftView(saved),
		Lint:    report,
		Created: isCreate,
	}

	action := "Updated"
	if isCreate {
		action = "Created"
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "%s draft %s (platform=%s, status=%s, chars=%d/%d, bytes=%d, warnings=%d, errors=%d)",
		action, saved.ID, saved.Platform, saved.Status,
		report.Stats.CharCount, report.Stats.CharLimit, report.Stats.ByteCount,
		len(report.Warnings), len(report.Errors))
	for _, e := range report.Errors {
		_, _ = fmt.Fprintf(&b, "\n[error:%s] %s", e.Code, e.Message)
	}
	for _, w := range report.Warnings {
		_, _ = fmt.Fprintf(&b, "\n[warn:%s] %s", w.Code, w.Message)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

func (s *Server) validateReadyDraftPayload(ctx context.Context, principal string, platform drafts.Platform, payload json.RawMessage) error {
	switch platform {
	case drafts.PlatformThreads:
		var raw wirePostDTO
		if err := decodeArgsStrict(payload, &raw); err != nil {
			return err
		}
		if _, err := tools.ParsePost(raw.toToolsPostDTO()); err != nil {
			return err
		}
		return nil
	case drafts.PlatformInstagram:
		var lookup media.Lookup
		if s.opts.Stager != nil {
			lookup = s.opts.Stager.LookupFor(ctx, principal)
		}
		if _, err := tools.ParseIGPublish(payload, lookup); err != nil {
			return err
		}
		return nil
	default:
		return errs.InvalidArgument("platform", "platform must be 'threads' or 'instagram'")
	}
}

// ---- draft_list ----------------------------------------------------------------------

type draftListArgs struct {
	Platform string `json:"platform"`
	Status   string `json:"status"`
	Account  string `json:"account"`
	Tag      string `json:"tag"`
	Limit    *int   `json:"limit"`
	Cursor   string `json:"cursor"`
	Format   string `json:"format"`
}

type draftListOutput struct {
	Drafts     []draftView `json:"drafts"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

func (s *Server) handleDraftList(ctx context.Context, call Call) (Reply, error) {
	st, err := s.draftsStore()
	if err != nil {
		return nil, err
	}
	var args draftListArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}

	limit := drafts.DefaultLimit
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > drafts.MaxLimit {
			return nil, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", drafts.MaxLimit))
		}
		limit = *args.Limit
	}

	principal := s.principalForDraftCall(ctx)
	page, err := st.List(ctx, drafts.ListQuery{
		PrincipalID: principal,
		Platform:    drafts.Platform(strings.TrimSpace(args.Platform)),
		Status:      drafts.Status(strings.TrimSpace(args.Status)),
		Account:     strings.TrimSpace(args.Account),
		Tag:         strings.TrimSpace(args.Tag),
		Limit:       limit,
		Cursor:      args.Cursor,
	})
	if err != nil {
		return nil, err
	}

	views := make([]draftView, 0, len(page.Drafts))
	for _, d := range page.Drafts {
		views = append(views, toDraftView(d))
	}
	out := draftListOutput{
		Drafts:     views,
		NextCursor: page.NextCursor,
	}

	text := formatDraftListText(views, page.NextCursor, false)
	if format == string(FormatCompact) {
		compactItems := make([]CompactDraftItem, 0, len(views))
		for _, v := range views {
			compactItems = append(compactItems, CompactDraftItem{
				ID:               v.ID,
				Platform:         v.Platform,
				Status:           v.Status,
				Account:          v.Account,
				Title:            v.Title,
				TargetScheduleAt: v.TargetScheduleAt,
				UpdatedAt:        v.UpdatedAt,
			})
		}
		text = FormatCompactDrafts(compactItems, page.NextCursor)
	}

	return Result{
		Text:       text,
		Structured: out,
	}, nil
}

func formatDraftListText(items []draftView, nextCursor string, compact bool) string {
	var b strings.Builder
	if compact {
		for i, it := range items {
			if i > 0 {
				b.WriteByte('\n')
			}
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s", it.ID, it.Platform, it.Status, it.UpdatedAt, it.Title)
		}
		if len(items) == 0 {
			b.WriteString("(no drafts)")
		}
		if nextCursor != "" {
			_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
		}
		return b.String()
	}

	_, _ = fmt.Fprintf(&b, "Drafts (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s platform=%s status=%s updated_at=%s", it.ID, it.Platform, it.Status, it.UpdatedAt)
		if it.Account != "" {
			_, _ = fmt.Fprintf(&b, " account=%s", it.Account)
		}
		if it.Title != "" {
			_, _ = fmt.Fprintf(&b, " title=%q", it.Title)
		}
		if it.PromotedOpID != "" {
			_, _ = fmt.Fprintf(&b, " promoted_op_id=%s", it.PromotedOpID)
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}
	return b.String()
}

// ---- draft_delete --------------------------------------------------------------------

type draftDeleteArgs struct {
	ID string `json:"id"`
}

type draftDeleteOutput struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

func (s *Server) handleDraftDelete(ctx context.Context, call Call) (Reply, error) {
	st, err := s.draftsStore()
	if err != nil {
		return nil, err
	}
	var args draftDeleteArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return nil, errs.InvalidArgument("id", "id is required")
	}

	principal := s.principalForDraftCall(ctx)
	res, err := st.Delete(ctx, principal, id)
	if err != nil {
		return nil, err
	}

	text := fmt.Sprintf("Draft %s not found (no changes).", res.DraftID)
	if res.Deleted {
		text = fmt.Sprintf("Deleted draft %s.", res.DraftID)
	}
	return Result{
		Text: text,
		Structured: draftDeleteOutput{
			ID:      res.DraftID,
			Deleted: res.Deleted,
		},
	}, nil
}

// ---- draft_promote -------------------------------------------------------------------

type draftPromoteArgs struct {
	ID         string `json:"id"`
	Account    string `json:"account"`
	ScheduleAt string `json:"schedule_at"`
	DryRun     *bool  `json:"dry_run"`
}

type draftPromoteOutput struct {
	DraftID  string `json:"draft_id"`
	Platform string `json:"platform"`
	Promoted bool   `json:"promoted"`
	OpID     string `json:"op_id,omitempty"`
	Phase    string `json:"phase"`
	Result   any    `json:"result,omitempty"`
}

func (s *Server) handleDraftPromote(ctx context.Context, call Call) (Reply, error) {
	st, err := s.draftsStore()
	if err != nil {
		return nil, err
	}
	var args draftPromoteArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return nil, errs.InvalidArgument("id", "id is required")
	}

	principal := s.principalForDraftCall(ctx)
	d, err := st.Get(ctx, principal, id)
	if err != nil {
		return nil, err
	}

	merged := make(map[string]any)
	if len(bytes.TrimSpace(d.Payload)) > 0 && !bytes.Equal(bytes.TrimSpace(d.Payload), []byte("null")) {
		if err := json.Unmarshal(d.Payload, &merged); err != nil {
			return nil, errs.InvalidArgument("payload", fmt.Sprintf("draft payload is not a valid JSON object: %v", err))
		}
	}

	if acct := strings.TrimSpace(args.Account); acct != "" {
		merged["account"] = acct
	} else if d.Account != "" {
		if existing, ok := merged["account"].(string); !ok || strings.TrimSpace(existing) == "" {
			merged["account"] = d.Account
		}
	}

	if sched := strings.TrimSpace(args.ScheduleAt); sched != "" {
		merged["schedule_at"] = sched
	} else if d.TargetScheduleAt != "" {
		if existing, ok := merged["schedule_at"].(string); !ok || strings.TrimSpace(existing) == "" {
			merged["schedule_at"] = d.TargetScheduleAt
		}
	}

	isDryRun := s.isDryRun()
	if isDryRun {
		merged["dry_run"] = true
	} else if args.DryRun != nil {
		merged["dry_run"] = *args.DryRun
		isDryRun = *args.DryRun
	} else if dr, ok := merged["dry_run"].(bool); ok {
		isDryRun = dr
	}

	mergedBytes, err := json.Marshal(merged)
	if err != nil {
		return nil, errs.New(errs.CodeInternal, fmt.Sprintf("marshal promoted payload: %v", err))
	}

	var (
		subReply Reply
		subErr   error
	)
	switch d.Platform {
	case drafts.PlatformThreads:
		subReply, subErr = s.handleThreadsPost(ctx, Call{
			Tool:      "threads_post",
			Args:      mergedBytes,
			Era:       call.Era,
			Responses: call.Responses,
			State:     call.State,
		})
	case drafts.PlatformInstagram:
		subReply, subErr = s.handleIGPublish(ctx, Call{
			Tool:      "ig_publish",
			Args:      mergedBytes,
			Era:       call.Era,
			Responses: call.Responses,
			State:     call.State,
		})
	default:
		return nil, errs.InvalidArgument("platform", fmt.Sprintf("unsupported draft platform %q", d.Platform))
	}
	if subErr != nil {
		return nil, subErr
	}

	// Pass confirmation prompts (MRTR / elicitation) straight through without marking promoted.
	res, ok := subReply.(Result)
	if !ok {
		return subReply, nil
	}

	opID, phase := extractOpIDAndPhase(res.Structured)
	promoted := false
	if !isDryRun && opID != "" && isPromotablePhase(phase) {
		if _, err := st.MarkPromoted(ctx, principal, d.ID, opID); err != nil {
			return nil, err
		}
		promoted = true
	}

	out := draftPromoteOutput{
		DraftID:  d.ID,
		Platform: string(d.Platform),
		Promoted: promoted,
		OpID:     opID,
		Phase:    phase,
		Result:   res.Structured,
	}

	var b strings.Builder
	if promoted {
		_, _ = fmt.Fprintf(&b, "Promoted draft %s to %s (op_id=%s, phase=%s).\n%s", d.ID, d.Platform, opID, phase, res.Text)
	} else {
		_, _ = fmt.Fprintf(&b, "Draft %s not marked promoted (phase=%s).\n%s", d.ID, phase, res.Text)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

func extractOpIDAndPhase(structured any) (opID, phase string) {
	switch v := structured.(type) {
	case writeOpOutput:
		return strings.TrimSpace(v.OpID), strings.ToUpper(strings.TrimSpace(v.Phase))
	case *writeOpOutput:
		if v != nil {
			return strings.TrimSpace(v.OpID), strings.ToUpper(strings.TrimSpace(v.Phase))
		}
	case igPublishOutput:
		return strings.TrimSpace(v.OpID), strings.ToUpper(strings.TrimSpace(v.Phase))
	case *igPublishOutput:
		if v != nil {
			return strings.TrimSpace(v.OpID), strings.ToUpper(strings.TrimSpace(v.Phase))
		}
	}
	if structured == nil {
		return "", ""
	}
	b, err := json.Marshal(structured)
	if err != nil {
		return "", ""
	}
	var fallback struct {
		OpID  string `json:"op_id"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal(b, &fallback); err != nil {
		return "", ""
	}
	return strings.TrimSpace(fallback.OpID), strings.ToUpper(strings.TrimSpace(fallback.Phase))
}

func isPromotablePhase(phase string) bool {
	switch strings.ToUpper(strings.TrimSpace(phase)) {
	case "PUBLISHED", "SCHEDULED", "APPROVED", "PUBLISHING", "QUEUED":
		return true
	default:
		return false
	}
}

// ---- MCP Resource Builder (ready for Gate 8A wiring) ---------------------------------

func (s *Server) buildDraftsResource(ctx context.Context) (any, error) {
	st, err := s.draftsStore()
	if err != nil {
		return nil, err
	}
	principal := s.resolvePrincipal(ctx)
	page, err := st.List(ctx, drafts.ListQuery{
		PrincipalID: principal,
		Limit:       drafts.MaxLimit,
	})
	if err != nil {
		return nil, err
	}
	views := make([]draftView, 0, len(page.Drafts))
	for _, d := range page.Drafts {
		views = append(views, toDraftView(d))
	}
	return draftListOutput{
		Drafts:     views,
		NextCursor: page.NextCursor,
	}, nil
}
