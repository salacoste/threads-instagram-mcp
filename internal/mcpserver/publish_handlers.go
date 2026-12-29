package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

const scopeThreadsLocationTagging = "threads_location_tagging"

type writeOpOutput struct {
	OpID        string                   `json:"op_id"`
	Kind        string                   `json:"kind,omitempty"`
	Account     string                   `json:"account,omitempty"`
	Phase       string                   `json:"phase"`
	PreviewText string                   `json:"preview_text,omitempty"`
	Digest      string                   `json:"digest,omitempty"`
	Channel     string                   `json:"channel,omitempty"`
	Instruction string                   `json:"instruction,omitempty"`
	ApprovalURL string                   `json:"approval_url,omitempty"`
	ExpiresAt   string                   `json:"expires_at,omitempty"`
	ScheduledAt string                   `json:"scheduled_at,omitempty"`
	JobID       string                   `json:"job_id,omitempty"`
	MediaID     string                   `json:"media_id,omitempty"`
	Permalink   string                   `json:"permalink,omitempty"`
	Reason      string                   `json:"reason,omitempty"`
	Links       []publish.ChainLinkState `json:"links,omitempty"`
	Error       json.RawMessage          `json:"error,omitempty"`
}

// wireMediaDTO accepts both staged_id and staged_media_id on the wire and normalizes
// them into tools.MediaDTO.
type wireMediaDTO struct {
	StagedID      string `json:"staged_id,omitempty"`
	StagedMediaID string `json:"staged_media_id,omitempty"`
	URL           string `json:"url,omitempty"`
	Kind          string `json:"kind,omitempty"`
	AltText       string `json:"alt_text,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
}

func normalizeMediaDTOs(items []wireMediaDTO) []tools.MediaDTO {
	if len(items) == 0 {
		return nil
	}
	out := make([]tools.MediaDTO, len(items))
	for i, it := range items {
		sid := strings.TrimSpace(it.StagedID)
		if sid == "" {
			sid = strings.TrimSpace(it.StagedMediaID)
		}
		out[i] = tools.MediaDTO{
			StagedID: sid,
			URL:      it.URL,
			Kind:     it.Kind,
			AltText:  it.AltText,
			SHA256:   it.SHA256,
		}
	}
	return out
}

type wirePostDTO struct {
	Text                 string                   `json:"text,omitempty"`
	Media                []wireMediaDTO           `json:"media,omitempty"`
	Carousel             []wireMediaDTO           `json:"carousel,omitempty"`
	LinkAttachment       string                   `json:"link_attachment,omitempty"`
	QuotePostID          string                   `json:"quote_post_id,omitempty"`
	ReplyTo              string                   `json:"reply_to,omitempty"`
	AltText              string                   `json:"alt_text,omitempty"`
	ReplyControl         string                   `json:"reply_control,omitempty"`
	TopicTag                 tools.TopicTagField      `json:"topic_tag,omitempty"`
	Poll                     *tools.PollDTO           `json:"poll,omitempty"`
	PollAttachment           json.RawMessage          `json:"poll_attachment,omitempty"`
	GIF                      *tools.GIFDTO            `json:"gif,omitempty"`
	GIFAttachment            json.RawMessage          `json:"gif_attachment,omitempty"`
	Ghost                    bool                     `json:"ghost,omitempty"`
	SpoilerMedia         bool                     `json:"spoiler_media,omitempty"`
	TextSpoilers         []tools.TextSpoilerDTO   `json:"text_spoilers,omitempty"`
	TextAttachment       *tools.TextAttachmentDTO `json:"text_attachment,omitempty"`
	IsMadeWithAI             bool                     `json:"is_made_with_ai,omitempty"`
	LocationID               string                   `json:"location_id,omitempty"`
	EnableReplyApprovals     bool                     `json:"enable_reply_approvals,omitempty"`
	CrossreshareToIG         bool                     `json:"crossreshare_to_ig,omitempty"`
	CrossreshareToIGDarkMode bool                     `json:"crossreshare_to_ig_dark_mode,omitempty"`
	AllowlistedCountryCodes  []string                 `json:"allowlisted_country_codes,omitempty"`
	GeoGating                json.RawMessage          `json:"geo_gating,omitempty"`
	Account                  string                   `json:"account,omitempty"`
	DryRun                   bool                     `json:"dry_run,omitempty"`
	ScheduleAt               string                   `json:"schedule_at,omitempty"`
}

func (w wirePostDTO) toToolsPostDTO() tools.PostDTO {
	return tools.PostDTO{
		Text:                     w.Text,
		Media:                    normalizeMediaDTOs(w.Media),
		Carousel:                 normalizeMediaDTOs(w.Carousel),
		LinkAttachment:           w.LinkAttachment,
		QuotePostID:              w.QuotePostID,
		ReplyTo:                  w.ReplyTo,
		AltText:                  w.AltText,
		ReplyControl:             w.ReplyControl,
		TopicTag:                 w.TopicTag,
		Poll:                     w.Poll,
		PollAttachment:           w.PollAttachment,
		GIF:                      w.GIF,
		GIFAttachment:            w.GIFAttachment,
		Ghost:                    w.Ghost,
		SpoilerMedia:             w.SpoilerMedia,
		TextSpoilers:             w.TextSpoilers,
		TextAttachment:           w.TextAttachment,
		IsMadeWithAI:             w.IsMadeWithAI,
		LocationID:               w.LocationID,
		EnableReplyApprovals:     w.EnableReplyApprovals,
		CrossreshareToIG:         w.CrossreshareToIG,
		CrossreshareToIGDarkMode: w.CrossreshareToIGDarkMode,
		AllowlistedCountryCodes:  w.AllowlistedCountryCodes,
		GeoGating:                w.GeoGating,
		Account:                  w.Account,
		DryRun:                   w.DryRun,
	}
}

type wireReplyDTO struct {
	ReplyTo              string                   `json:"reply_to"`
	Text                 string                   `json:"text,omitempty"`
	Media                []wireMediaDTO           `json:"media,omitempty"`
	Carousel             []wireMediaDTO           `json:"carousel,omitempty"`
	LinkAttachment       string                   `json:"link_attachment,omitempty"`
	AltText              string                   `json:"alt_text,omitempty"`
	ReplyControl         string                   `json:"reply_control,omitempty"`
	TopicTag                 tools.TopicTagField      `json:"topic_tag,omitempty"`
	Poll                     *tools.PollDTO           `json:"poll,omitempty"`
	PollAttachment           json.RawMessage          `json:"poll_attachment,omitempty"`
	GIF                      *tools.GIFDTO            `json:"gif,omitempty"`
	GIFAttachment            json.RawMessage          `json:"gif_attachment,omitempty"`
	Ghost                    bool                     `json:"ghost,omitempty"`
	SpoilerMedia         bool                     `json:"spoiler_media,omitempty"`
	TextSpoilers         []tools.TextSpoilerDTO   `json:"text_spoilers,omitempty"`
	TextAttachment       *tools.TextAttachmentDTO `json:"text_attachment,omitempty"`
	IsMadeWithAI         bool                     `json:"is_made_with_ai,omitempty"`
	LocationID           string                   `json:"location_id,omitempty"`
	EnableReplyApprovals bool                     `json:"enable_reply_approvals,omitempty"`
	GeoGating            json.RawMessage          `json:"geo_gating,omitempty"`
	Account              string                   `json:"account,omitempty"`
	DryRun               bool                     `json:"dry_run,omitempty"`
	ScheduleAt           string                   `json:"schedule_at,omitempty"`
}

func (w wireReplyDTO) toToolsReplyDTO() tools.ReplyDTO {
	return tools.ReplyDTO{
		ReplyTo:              w.ReplyTo,
		Text:                 w.Text,
		Media:                normalizeMediaDTOs(w.Media),
		Carousel:             normalizeMediaDTOs(w.Carousel),
		LinkAttachment:       w.LinkAttachment,
		AltText:              w.AltText,
		ReplyControl:         w.ReplyControl,
		TopicTag:             w.TopicTag,
		Poll:                 w.Poll,
		GIF:                  w.GIF,
		Ghost:                w.Ghost,
		SpoilerMedia:         w.SpoilerMedia,
		TextSpoilers:         w.TextSpoilers,
		TextAttachment:       w.TextAttachment,
		IsMadeWithAI:         w.IsMadeWithAI,
		LocationID:           w.LocationID,
		EnableReplyApprovals: w.EnableReplyApprovals,
		GeoGating:            w.GeoGating,
		Account:              w.Account,
		DryRun:               w.DryRun,
	}
}

type wireChainDTO struct {
	Links   []wirePostDTO `json:"links"`
	Account string        `json:"account,omitempty"`
	DryRun  bool          `json:"dry_run,omitempty"`
}

func (w wireChainDTO) toToolsChainDTO() tools.ChainDTO {
	links := make([]tools.PostDTO, len(w.Links))
	for i, l := range w.Links {
		links[i] = l.toToolsPostDTO()
	}
	return tools.ChainDTO{
		Links:   links,
		Account: w.Account,
		DryRun:  w.DryRun,
	}
}

type hideReplyArgs struct {
	ReplyID string `json:"reply_id"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

type deletePostArgs struct {
	PostID  string `json:"post_id"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

type reviewPendingReplyArgs struct {
	ReplyID string `json:"reply_id"`
	Action  string `json:"action"`
	Account string `json:"account,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

func decodeArgsStrict(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errs.InvalidArgument("arguments", fmt.Sprintf("invalid arguments: %v", err))
	}
	return nil
}

func isValidMetaID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		isDigit := r >= '0' && r <= '9'
		isUpper := r >= 'A' && r <= 'Z'
		isLower := r >= 'a' && r <= 'z'
		if !isDigit && !isUpper && !isLower && r != '_' {
			return false
		}
	}
	return true
}

// ---- Individual tool handlers --------------------------------------------------------

func (s *Server) handleThreadsPost(ctx context.Context, call Call) (Reply, error) {
	var raw wirePostDTO
	if err := decodeArgs(call.Args, &raw); err != nil {
		return nil, err
	}
	var scheduleAt time.Time
	if rawSched := strings.TrimSpace(raw.ScheduleAt); rawSched != "" {
		parsed, err := parseScheduleAtArg(rawSched)
		if err != nil {
			return nil, err
		}
		if err := ops.ValidateScheduleAt(s.now(), parsed); err != nil {
			return nil, err
		}
		scheduleAt = parsed
	}
	intent, err := tools.ParsePost(raw.toToolsPostDTO())
	if err != nil {
		return nil, err
	}
	reqScope := ""
	if strings.TrimSpace(intent.LocationID) != "" {
		reqScope = scopeThreadsLocationTagging
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        intent.DryRun,
		intent:        intent,
		requiredScope: reqScope,
		stagedIDs:     collectMediaStagedIDs(intent.Media),
		scheduleAt:    scheduleAt,
		buildPreview: func(_ context.Context, ref domain.AccountRef) string {
			p := buildPostPreview(ref.Handle, intent)
			if !scheduleAt.IsZero() {
				p += fmt.Sprintf(" [scheduled_at=%s]", scheduleAt.UTC().Format(time.RFC3339))
			}
			return p
		},
	})
}

func parseScheduleAtArg(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errs.New(
		errs.CodeInvalidArgument,
		"schedule_at must be a valid RFC 3339 timestamp with timezone offset",
		errs.WithDetails{"field": "schedule_at", "reason": "format"},
	)
}

func (s *Server) handleThreadsReply(ctx context.Context, call Call) (Reply, error) {
	var raw wireReplyDTO
	if err := decodeArgs(call.Args, &raw); err != nil {
		return nil, err
	}
	intent, err := tools.ParseReply(raw.toToolsReplyDTO())
	if err != nil {
		return nil, err
	}
	reqScope := ""
	if strings.TrimSpace(intent.LocationID) != "" {
		reqScope = scopeThreadsLocationTagging
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        intent.DryRun,
		intent:        intent,
		requiredScope: reqScope,
		stagedIDs:     collectMediaStagedIDs(intent.Media),
		buildPreview: func(_ context.Context, ref domain.AccountRef) string {
			return buildReplyPreview(ref.Handle, intent)
		},
	})
}

func (s *Server) handleThreadsRepost(ctx context.Context, call Call) (Reply, error) {
	var dto tools.RepostDTO
	if err := decodeArgs(call.Args, &dto); err != nil {
		return nil, err
	}
	intent, err := tools.ParseRepost(dto)
	if err != nil {
		return nil, err
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:      confirm.ClassWrite,
		accountArg: intent.Account,
		dryRun:     intent.DryRun,
		intent:     intent,
		buildPreview: func(_ context.Context, ref domain.AccountRef) string {
			return fmt.Sprintf("Repost %s as @%s.", intent.PostID, ref.Handle)
		},
	})
}

func (s *Server) handleThreadsPostChain(ctx context.Context, call Call) (Reply, error) {
	var raw wireChainDTO
	if err := decodeArgs(call.Args, &raw); err != nil {
		return nil, err
	}
	intent, err := tools.ParseChain(raw.toToolsChainDTO())
	if err != nil {
		return nil, err
	}
	reqScope := ""
	var stagedIDs []string
	for _, l := range intent.Links {
		if strings.TrimSpace(l.LocationID) != "" {
			reqScope = scopeThreadsLocationTagging
		}
		stagedIDs = append(stagedIDs, collectMediaStagedIDs(l.Media)...)
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        intent.DryRun,
		intent:        intent,
		requiredScope: reqScope,
		stagedIDs:     stagedIDs,
		quotaUnits:    len(intent.Links),
		buildPreview: func(_ context.Context, ref domain.AccountRef) string {
			return buildChainPreview(ref.Handle, intent)
		},
	})
}

func (s *Server) handleThreadsHideReply(ctx context.Context, call Call) (Reply, error) {
	var args hideReplyArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	replyID := strings.TrimSpace(args.ReplyID)
	if !isValidMetaID(replyID) {
		return nil, errs.InvalidArgument("reply_id", "reply_id must be a non-empty alphanumeric/underscore ID")
	}
	intent := domain.HideReplyIntent{
		ReplyID: replyID,
		Account: strings.TrimSpace(args.Account),
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        args.DryRun,
		intent:        intent,
		requiredScope: accounts.ScopeThreadsManageReplies,
		buildPreview: func(pctx context.Context, ref domain.AccountRef) string {
			return s.buildModerationPreview(pctx, ref, "Hide reply", replyID, args.DryRun)
		},
	})
}

func (s *Server) handleThreadsUnhideReply(ctx context.Context, call Call) (Reply, error) {
	var args hideReplyArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	replyID := strings.TrimSpace(args.ReplyID)
	if !isValidMetaID(replyID) {
		return nil, errs.InvalidArgument("reply_id", "reply_id must be a non-empty alphanumeric/underscore ID")
	}
	intent := domain.UnhideReplyIntent{
		ReplyID: replyID,
		Account: strings.TrimSpace(args.Account),
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        args.DryRun,
		intent:        intent,
		requiredScope: accounts.ScopeThreadsManageReplies,
		buildPreview: func(pctx context.Context, ref domain.AccountRef) string {
			return s.buildModerationPreview(pctx, ref, "Unhide reply", replyID, args.DryRun)
		},
	})
}

func (s *Server) handleThreadsDeletePost(ctx context.Context, call Call) (Reply, error) {
	var args deletePostArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	postID := strings.TrimSpace(args.PostID)
	if !isValidMetaID(postID) {
		return nil, errs.InvalidArgument("post_id", "post_id must be a non-empty alphanumeric/underscore ID")
	}
	intent := domain.DeletePostIntent{
		PostID:  postID,
		Account: strings.TrimSpace(args.Account),
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassDestructive,
		accountArg:    intent.Account,
		dryRun:        args.DryRun,
		intent:        intent,
		requiredScope: accounts.ScopeThreadsDelete,
		buildPreview: func(pctx context.Context, ref domain.AccountRef) string {
			return s.buildDeletePreview(pctx, ref, postID, args.DryRun)
		},
	})
}

func (s *Server) handleThreadsReviewPendingReply(ctx context.Context, call Call) (Reply, error) {
	var args reviewPendingReplyArgs
	if err := decodeArgsStrict(call.Args, &args); err != nil {
		return nil, err
	}
	replyID := strings.TrimSpace(args.ReplyID)
	if !isValidMetaID(replyID) {
		return nil, errs.InvalidArgument("reply_id", "reply_id must be a non-empty alphanumeric/underscore ID")
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action != "approve" && action != "ignore" {
		return nil, errs.InvalidArgument("action", "action must be approve or ignore")
	}
	intent := domain.ReviewReplyIntent{
		ReplyID: replyID,
		Action:  action,
		Account: strings.TrimSpace(args.Account),
	}
	verb := "Approve pending reply"
	if action == "ignore" {
		verb = "Ignore pending reply"
	}
	return s.runWriteOp(ctx, call, writeOpSpec{
		class:         confirm.ClassWrite,
		accountArg:    intent.Account,
		dryRun:        args.DryRun,
		intent:        intent,
		requiredScope: accounts.ScopeThreadsManageReplies,
		buildPreview: func(pctx context.Context, ref domain.AccountRef) string {
			return s.buildModerationPreview(pctx, ref, verb, replyID, args.DryRun)
		},
	})
}

// ---- Shared write pipeline -----------------------------------------------------------

type writeOpSpec struct {
	class         confirm.Class
	accountArg    string
	dryRun        bool
	intent        domain.Intent
	requiredScope string
	stagedIDs     []string
	quotaUnits    int
	scheduleAt    time.Time
	buildPreview  func(ctx context.Context, ref domain.AccountRef) string
}

func (s *Server) runWriteOp(ctx context.Context, call Call, spec writeOpSpec) (Reply, error) {
	if s.opts.Accounts == nil || s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "publishing confirmation services are not configured")
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""

	ref, err := s.opts.Accounts.Resolve(ctx, principal, spec.accountArg)
	if err != nil {
		if isRoundTwo {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
				return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation arguments do not match any connected account")
			}
		}
		return nil, err
	}

	if err := s.checkAccountScope(ctx, principal, ref, spec.requiredScope); err != nil {
		return nil, err
	}

	digest, err := domain.PayloadDigest(spec.intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	now := s.now()
	gateIn := confirm.GateInput{
		Class:           spec.class,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		preview := spec.buildPreview(ctx, ref)

		// Global --dry-run forces every write/destructive tool into non-mutating DRY_RUN.
		if s.isDryRun() {
			if err := s.preflightBreakerAndQuota(ctx, ref.ID, spec.intent, spec.quotaUnits); err != nil {
				return nil, err
			}
			dryOut := writeOpOutput{
				OpID:        "",
				Kind:        string(spec.intent.Kind()),
				Account:     ref.Handle,
				Phase:       "DRY_RUN",
				PreviewText: preview,
				Digest:      digest,
			}
			if !spec.scheduleAt.IsZero() {
				dryOut.ScheduledAt = spec.scheduleAt.UTC().Format(time.RFC3339)
			}
			return Result{
				Text:       fmt.Sprintf("DRY_RUN (%s): %s", call.Tool, preview),
				Structured: dryOut,
			}, nil
		}

		// Dry run: parse, check scope, prepare preview op without reserving quota or calling Meta.
		if spec.dryRun {
			op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
				Principal: principal,
				AccountID: ref.ID,
				Intent:    spec.intent,
				Preview:   preview,
				Actor:     ops.ActorAgent,
			})
			if prepErr != nil {
				return nil, prepErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))
			dryOut := writeOpOutput{
				OpID:        op.ID,
				Kind:        op.Kind,
				Account:     ref.Handle,
				Phase:       string(op.Phase),
				PreviewText: op.PreviewText,
				Digest:      op.PayloadDigest,
			}
			if !spec.scheduleAt.IsZero() {
				dryOut.ScheduledAt = spec.scheduleAt.UTC().Format(time.RFC3339)
			}
			return Result{
				Structured: dryOut,
			}, nil
		}

		// Pre-flight breaker & local quota check BEFORE creating any operation row so
		// exhausted buckets / tripped breakers leave 0 ops and 0 Meta writes.
		if err := s.preflightBreakerAndQuota(ctx, ref.ID, spec.intent, spec.quotaUnits); err != nil {
			return nil, err
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: ref.ID,
			Intent:    spec.intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		if !spec.scheduleAt.IsZero() && s.opts.DB != nil {
			schedStr := spec.scheduleAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
			if _, updErr := s.opts.DB.SQL().ExecContext(ctx,
				`UPDATE operations SET scheduled_at = ? WHERE id = ?`,
				schedStr, op.ID,
			); updErr != nil {
				_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "schedule_persist_failed")
				return nil, errs.New(errs.CodeInternal, fmt.Sprintf("persist scheduled_at: %v", updErr))
			}
			op.ScheduledAt = spec.scheduleAt.UTC()
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		// Reserve quota bound to op.ID (or per-link op.ID#i for chains).
		if err := s.reserveOpQuota(ctx, ref.ID, op.ID, spec.intent, spec.quotaUnits); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "quota_reserve_failed")
			s.releaseOpQuota(ctx, op.ID, spec.intent)
			return nil, err
		}

		// Attach any staged media items to op.ID so they cannot be released while active.
		if err := s.attachStagedMedia(ctx, principal, op.ID, spec.stagedIDs); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "media_attach_failed")
			s.releaseOpQuota(ctx, op.ID, spec.intent)
			return nil, err
		}

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordGateAudit(ctx, principal, ops.ActorAgent, op.ID, dec)

		switch d := dec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Pending:
			if d.Channel == confirm.ChannelApprovalLink && s.opts.LinkIssuer != nil {
				_, approvalURL, expiresAt, linkErr := s.opts.LinkIssuer.Issue(ctx, op)
				if linkErr != nil {
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "approval_link_failed")
					s.releaseOpQuota(ctx, op.ID, spec.intent)
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				out := writeOpOutput{
					OpID:        op.ID,
					Kind:        op.Kind,
					Account:     ref.Handle,
					Phase:       string(op.Phase),
					PreviewText: op.PreviewText,
					Channel:     string(confirm.ChannelApprovalLink),
					ApprovalURL: approvalURL,
					ExpiresAt:   expStr,
				}
				if !spec.scheduleAt.IsZero() {
					out.ScheduledAt = spec.scheduleAt.UTC().Format(time.RFC3339)
				}
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s\nPoll operation_get or subscribe to %s for updates.", op.ID, expStr, approvalURL, ops.OperationResourceURI(op.ID)),
					Structured: out,
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					s.releaseOpQuota(ctx, op.ID, spec.intent)
					return nil, codeErr
				}
				return Result{
					Structured: writeOpOutput{
						OpID:        reqRes.OpID,
						Kind:        op.Kind,
						Account:     ref.Handle,
						Phase:       string(reqRes.Phase),
						PreviewText: op.PreviewText,
						Channel:     reqRes.Channel,
						Instruction: reqRes.Instruction,
					},
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			s.releaseOpQuota(ctx, op.ID, spec.intent)
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			s.releaseOpQuota(ctx, op.ID, spec.intent)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishWriteOp(ctx, principal, ref, d.Approval, spec.scheduleAt)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			s.releaseOpQuota(ctx, op.ID, spec.intent)
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state, then let confirm.Gate cryptographically
	// verify requestState HMAC, expiry, digest, and principal.
	opID, ok := peekStateOpID(call.State)
	if !ok {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state is invalid")
	}

	opView, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state does not match an active operation")
	}
	if opView.Phase != domain.PREPARED {
		return nil, errs.New(
			errs.CodeConfirmationMismatch,
			fmt.Sprintf("operation %s is no longer PREPARED (phase %s)", opID, opView.Phase),
		)
	}

	gateIn.Op = confirm.OpMeta{
		ID:        opID,
		Digest:    digest,
		Principal: principal,
		Preview:   opView.PreviewText,
	}
	if opView.ExpiresAt != nil {
		gateIn.Op.ExpiresAt = opView.ExpiresAt.UTC()
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	dec := s.opts.Gate.Decide(gateIn)
	s.recordGateAudit(ctx, principal, ops.HumanActor(principal), opID, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishWriteOp(ctx, principal, ref, d.Approval, spec.scheduleAt)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.releaseOpQuota(ctx, opID, spec.intent)
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: writeOpOutput{
					OpID:    rejOp.ID,
					Kind:    rejOp.Kind,
					Account: ref.Handle,
					Phase:   string(rejOp.Phase),
					Reason:  "rejected_by_human",
				},
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishWriteOp(ctx context.Context, principal string, ref domain.AccountRef, approval confirm.Approval, scheduleAt time.Time) (Reply, error) {
	if !scheduleAt.IsZero() {
		if s.opts.StateCodec == nil || s.opts.Jobs == nil {
			return nil, errs.New(errs.CodeUnavailable, "scheduler is not configured")
		}
		schedOp, jobID, err := s.opts.Ops.Schedule(ctx, approval, scheduleAt, s.opts.StateCodec, s.opts.Jobs)
		if err != nil {
			return nil, err
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(schedOp.ID))
		return Result{
			Structured: writeOpOutput{
				OpID:        schedOp.ID,
				Kind:        schedOp.Kind,
				Account:     ref.Handle,
				Phase:       string(schedOp.Phase),
				Channel:     approval.Channel(),
				ScheduledAt: schedOp.ScheduledAt.UTC().Format(time.RFC3339),
				JobID:       string(jobID),
			},
		}, nil
	}

	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.Execute(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	out := writeOpOutput{
		OpID:      finalOp.ID,
		Kind:      finalOp.Kind,
		Account:   ref.Handle,
		Phase:     string(finalOp.Phase),
		Channel:   finalOp.ConfirmChannel,
		MediaID:   finalOp.MediaID,
		Permalink: finalOp.Permalink,
	}
	if domain.Kind(finalOp.Kind) == domain.KindChain {
		if links, lErr := publish.ParseChainLinks(finalOp); lErr == nil && len(links) > 0 {
			out.Links = links
		}
	}
	if finalOp.ErrorJSON != "" {
		out.Error = json.RawMessage(finalOp.ErrorJSON)
	}
	return Result{Structured: out}, nil
}

// ---- Quota, breaker, scope, and media helpers ----------------------------------------

func (s *Server) checkAccountScope(ctx context.Context, principal string, ref domain.AccountRef, requiredScope string) error {
	if requiredScope == "" || s.opts.Accounts == nil {
		return nil
	}
	acct, err := s.opts.Accounts.Get(ctx, principal, ref.ID)
	if err != nil {
		return err
	}
	if !hasScope(acct.Scopes, requiredScope) {
		return errs.New(
			errs.CodeMissingScope,
			fmt.Sprintf("account @%s is missing required scope %s", ref.Handle, requiredScope),
			errs.WithDetails{"scope": requiredScope},
			errs.WithHint(fmt.Sprintf("Reconnect @%s with accounts_connect and grant the %s permission.", ref.Handle, requiredScope)),
		)
	}
	return nil
}

func (s *Server) preflightBreakerAndQuota(ctx context.Context, accountID string, intent domain.Intent, quotaUnits int) error {
	bucket, hasBucket := publish.BucketForKind(intent.Kind())
	checkBucket := bucket
	if !hasBucket {
		checkBucket = domain.BucketPosts
	}

	if s.opts.Breaker != nil {
		if err := s.opts.Breaker.Check(ctx, accountID, checkBucket); err != nil {
			return err
		}
	}

	if !hasBucket {
		return nil
	}

	needed := quotaUnits
	if needed <= 0 {
		needed = 1
	}

	if s.opts.Quota != nil {
		usage, err := s.opts.Quota.Usage(ctx, accountID, bucket)
		if err != nil {
			return err
		}
		if usage.Remaining < needed {
			resetsAt := usage.ResetsAt
			if resetsAt.IsZero() {
				resetsAt = s.now().Add(quota.Window)
			}
			return errs.New(
				errs.CodeQuotaExceeded,
				fmt.Sprintf("quota exceeded for bucket %s", bucket),
				errs.WithDetails{
					"bucket":    string(bucket),
					"resets_at": resetsAt.UTC().Format(time.RFC3339),
				},
			)
		}
	}
	return nil
}

func (s *Server) reserveOpQuota(ctx context.Context, accountID, opID string, intent domain.Intent, quotaUnits int) error {
	bucket, hasBucket := publish.BucketForKind(intent.Kind())
	if !hasBucket {
		return nil
	}

	reserveOne := func(key string) error {
		if s.opts.Guard != nil {
			_, err := s.opts.Guard.Reserve(ctx, accountID, bucket, key)
			return err
		}
		if s.opts.Quota != nil {
			_, err := s.opts.Quota.Reserve(ctx, accountID, bucket, key)
			if err != nil {
				var bf *quota.BucketFull
				if errors.As(err, &bf) {
					resetsAt := bf.ResetsAt
					if resetsAt.IsZero() {
						resetsAt = s.now().Add(quota.Window)
					}
					return errs.New(
						errs.CodeQuotaExceeded,
						fmt.Sprintf("quota exceeded for bucket %s", bucket),
						errs.WithDetails{
							"bucket":    string(bucket),
							"resets_at": resetsAt.UTC().Format(time.RFC3339),
						},
					)
				}
				return err
			}
		}
		return nil
	}

	if intent.Kind() == domain.KindChain {
		n := quotaUnits
		if n <= 0 {
			if ci, ok := intent.(domain.ChainIntent); ok {
				n = len(ci.Links)
			}
		}
		for i := 0; i < n; i++ {
			if err := reserveOne(publish.ChainLinkQuotaOpID(opID, i)); err != nil {
				return err
			}
		}
		return nil
	}
	return reserveOne(opID)
}

func (s *Server) releaseOpQuota(ctx context.Context, opID string, intent domain.Intent) {
	if s.opts.Quota == nil || opID == "" {
		return
	}
	if ci, ok := intent.(domain.ChainIntent); ok {
		for i := range ci.Links {
			_ = s.opts.Quota.ApplyPhase(ctx, publish.ChainLinkQuotaOpID(opID, i), domain.CANCELLED)
		}
	}
	_ = s.opts.Quota.ApplyPhase(ctx, opID, domain.CANCELLED)
}

func (s *Server) attachStagedMedia(ctx context.Context, principal, opID string, stagedIDs []string) error {
	if s.opts.Stager == nil || len(stagedIDs) == 0 {
		return nil
	}
	for _, id := range stagedIDs {
		if err := s.opts.Stager.Attach(ctx, principal, id, opID); err != nil {
			return err
		}
	}
	return nil
}

func collectMediaStagedIDs(refs []domain.MediaRef) []string {
	var ids []string
	for _, r := range refs {
		if sid := strings.TrimSpace(r.StagedID); sid != "" {
			ids = append(ids, sid)
		}
	}
	return ids
}

// ---- Preview builders ----------------------------------------------------------------

func buildPostPreview(handle string, intent domain.PostIntent) string {
	var b strings.Builder
	if intent.QuotePostID != "" {
		_, _ = fmt.Fprintf(&b, "Publish quote post of %s as @%s", intent.QuotePostID, handle)
	} else {
		_, _ = fmt.Fprintf(&b, "Publish post as @%s", handle)
	}
	if intent.Ghost {
		b.WriteString(" [ghost]")
	}
	if intent.Text != "" {
		_, _ = fmt.Fprintf(&b, ": %s", intent.Text)
	}
	if len(intent.Media) > 0 {
		_, _ = fmt.Fprintf(&b, " (%d media item(s), %s)", len(intent.Media), intent.MediaKind)
	}
	if intent.Poll != nil && len(intent.Poll.Options) > 0 {
		_, _ = fmt.Fprintf(&b, " [poll: %s]", strings.Join(intent.Poll.Options, " | "))
	}
	if intent.GIF != nil {
		_, _ = fmt.Fprintf(&b, " [gif: %s/%s]", intent.GIF.Provider, intent.GIF.ID)
	}
	if intent.TopicTag != "" {
		_, _ = fmt.Fprintf(&b, " #%s", intent.TopicTag)
	}
	if intent.ReplyControl != "" {
		_, _ = fmt.Fprintf(&b, " [reply_control=%s]", intent.ReplyControl)
	}
	if intent.EnableReplyApprovals {
		b.WriteString(" [reply_approvals=on]")
	}
	if intent.IsMadeWithAI {
		b.WriteString(" [is_made_with_ai=true]")
	}
	if intent.CrossreshareToIG {
		if intent.CrossreshareToIGDarkMode {
			b.WriteString(" [crossreshare_to_ig=true, crossreshare_to_ig_dark_mode=true]")
		} else {
			b.WriteString(" [crossreshare_to_ig=true]")
		}
	}
	if len(intent.AllowlistedCountryCodes) > 0 {
		_, _ = fmt.Fprintf(&b, " [allowlisted_country_codes=%s]", strings.Join(intent.AllowlistedCountryCodes, ","))
	}
	return b.String()
}

func buildReplyPreview(handle string, intent domain.ReplyIntent) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Reply to %s as @%s", intent.ReplyTo, handle)
	if intent.Text != "" {
		_, _ = fmt.Fprintf(&b, ": %s", intent.Text)
	}
	if len(intent.Media) > 0 {
		_, _ = fmt.Fprintf(&b, " (%d media item(s))", len(intent.Media))
	}
	if intent.Poll != nil && len(intent.Poll.Options) > 0 {
		_, _ = fmt.Fprintf(&b, " [poll: %s]", strings.Join(intent.Poll.Options, " | "))
	}
	if intent.GIF != nil {
		_, _ = fmt.Fprintf(&b, " [gif: %s/%s]", intent.GIF.Provider, intent.GIF.ID)
	}
	return b.String()
}

func buildChainPreview(handle string, intent domain.ChainIntent) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Publish %d-post chain as @%s:", len(intent.Links), handle)
	for i, l := range intent.Links {
		_, _ = fmt.Fprintf(&b, "\n%d. %s", i+1, l.Text)
	}
	return b.String()
}

func (s *Server) buildModerationPreview(ctx context.Context, ref domain.AccountRef, verb, replyID string, dryRun bool) string {
	if dryRun || s.isDryRun() || s.opts.Threads == nil || s.opts.Accounts == nil {
		return fmt.Sprintf("%s %s on @%s.", verb, replyID, ref.Handle)
	}
	var post threads.Post
	principal := callMetaFrom(ctx).principal
	fetchErr := s.opts.Accounts.Use(ctx, principal, ref, func(useCtx context.Context, tok accounts.Token) error {
		p, err := s.opts.Threads.GetPost(useCtx, tok.Value, replyID, []string{"id", "text", "username", "permalink"})
		if err != nil {
			return err
		}
		post = p
		return nil
	})
	if fetchErr != nil || (post.Text == "" && post.Username == "") {
		return fmt.Sprintf("%s %s on @%s.", verb, replyID, ref.Handle)
	}
	return fmt.Sprintf("%s %s by %s on @%s: %s", verb, replyID, wrapUntrustedText(post.Username), ref.Handle, wrapUntrustedText(post.Text))
}

func (s *Server) buildDeletePreview(ctx context.Context, ref domain.AccountRef, postID string, dryRun bool) string {
	if dryRun || s.isDryRun() || s.opts.Threads == nil || s.opts.Accounts == nil {
		return fmt.Sprintf("Permanently delete post %s on @%s.", postID, ref.Handle)
	}
	var post threads.Post
	principal := callMetaFrom(ctx).principal
	fetchErr := s.opts.Accounts.Use(ctx, principal, ref, func(useCtx context.Context, tok accounts.Token) error {
		p, err := s.opts.Threads.GetPost(useCtx, tok.Value, postID, []string{"id", "text", "permalink", "timestamp"})
		if err != nil {
			return err
		}
		post = p
		return nil
	})
	if fetchErr != nil {
		return fmt.Sprintf("Permanently delete post %s on @%s.", postID, ref.Handle)
	}
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Permanently delete post %s on @%s", postID, ref.Handle)
	if post.Permalink != "" {
		_, _ = fmt.Fprintf(&b, " (%s)", post.Permalink)
	}
	if post.Text != "" {
		_, _ = fmt.Fprintf(&b, ": %s", wrapUntrustedText(post.Text))
	}
	return b.String()
}
