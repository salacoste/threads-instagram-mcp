package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
)

// ---- threads_get_quota ---------------------------------------------------------------

type threadsGetQuotaArgs struct {
	Account string `json:"account"`
}

type quotaBucketView struct {
	Used           int     `json:"used"`
	Limit          int     `json:"limit"`
	Remaining      int     `json:"remaining"`
	ResetsAt       *string `json:"resets_at"`
	ExhaustedUntil *string `json:"exhausted_until"`
}

type quotaSnapshotView struct {
	At         string `json:"at"`
	QuotaUsage int    `json:"quota_usage"`
	QuotaTotal int    `json:"quota_total,omitempty"`
	ConfigJSON string `json:"config_json,omitempty"`
}

type quotaBreakerView struct {
	State            string  `json:"state"`
	Open             bool    `json:"open"`
	Reason           string  `json:"reason,omitempty"`
	HourlyCount      int     `json:"hourly_count"`
	HourlyLimit      int     `json:"hourly_limit"`
	DailyCount       int     `json:"daily_count"`
	DailySoftLimit   int     `json:"daily_soft_limit"`
	DailySoftWarning bool    `json:"daily_soft_warning"`
	ResetsAt         *string `json:"resets_at"`
	LastResetAt      *string `json:"last_reset_at"`
}

type quotaSearchView struct {
	KeywordSearches24h int `json:"keyword_searches_24h"`
}

type quotaOutput struct {
	AccountID string                     `json:"account_id"`
	Handle    string                     `json:"handle"`
	Buckets   map[string]quotaBucketView `json:"buckets"`
	Snapshot  *quotaSnapshotView         `json:"snapshot"`
	Breaker   quotaBreakerView           `json:"breaker"`
	Search    quotaSearchView            `json:"search"`
}

func formatOptionalTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func (s *Server) buildQuotaOutput(ctx context.Context, principal, accountArg string) (quotaOutput, error) {
	if s.opts.Accounts == nil || (s.opts.Guard == nil && s.opts.Quota == nil) {
		return quotaOutput{}, errs.New(errs.CodeUnavailable, "quota services are not configured")
	}

	ref, err := s.opts.Accounts.Resolve(ctx, principal, accountArg)
	if err != nil {
		return quotaOutput{}, err
	}

	allBuckets := []domain.Bucket{
		domain.BucketPosts,
		domain.BucketReplies,
		domain.BucketDeletes,
		domain.BucketLocationSearch,
		domain.BucketKeywordSearch,
	}

	bucketsOut := make(map[string]quotaBucketView, len(allBuckets))
	var (
		latestSnap *quotaSnapshotView
		breakerSt  *quota.BreakerStatus
	)

	if s.opts.Guard != nil {
		st, err := s.opts.Guard.Status(ctx, ref.ID)
		if err != nil {
			return quotaOutput{}, err
		}
		for _, b := range allBuckets {
			bs, ok := st.Buckets[b]
			if !ok {
				bucketsOut[string(b)] = quotaBucketView{}
				continue
			}
			bucketsOut[string(b)] = quotaBucketView{
				Used:           bs.LocalUsed,
				Limit:          bs.Limit,
				Remaining:      bs.EffectiveRem,
				ResetsAt:       formatOptionalTime(bs.ResetsAt),
				ExhaustedUntil: formatOptionalTime(bs.ExhaustedUntil),
			}
			if bs.Snapshot != nil && (b == domain.BucketPosts || latestSnap == nil) {
				latestSnap = &quotaSnapshotView{
					At:         bs.Snapshot.At.UTC().Format(time.RFC3339),
					QuotaUsage: bs.Snapshot.QuotaUsage,
					QuotaTotal: bs.Snapshot.QuotaTotal,
					ConfigJSON: bs.Snapshot.ConfigJSON,
				}
			}
		}
		breakerSt = st.Breaker
	} else {
		for _, b := range allBuckets {
			usage, err := s.opts.Quota.Usage(ctx, ref.ID, b)
			if err != nil {
				return quotaOutput{}, err
			}
			bucketsOut[string(b)] = quotaBucketView{
				Used:      usage.Used,
				Limit:     usage.Limit,
				Remaining: usage.Remaining,
				ResetsAt:  formatOptionalTime(usage.ResetsAt),
			}
		}
	}

	if breakerSt == nil && s.opts.Breaker != nil {
		bs, err := s.opts.Breaker.Status(ctx, ref.ID, domain.BucketPosts)
		if err != nil {
			return quotaOutput{}, err
		}
		breakerSt = &bs
	}

	breakerOut := quotaBreakerView{
		State:       "closed",
		HourlyLimit: quota.DefaultMaxWritesPerHour,
	}
	if breakerSt != nil {
		breakerOut = quotaBreakerView{
			State:            "closed",
			Open:             breakerSt.Open,
			Reason:           breakerSt.Reason,
			HourlyCount:      breakerSt.HourlyCount,
			HourlyLimit:      breakerSt.HourlyLimit,
			DailyCount:       breakerSt.DailyCount,
			DailySoftLimit:   breakerSt.DailySoftLimit,
			DailySoftWarning: breakerSt.DailySoftWarning,
			ResetsAt:         formatOptionalTime(breakerSt.ResetsAt),
			LastResetAt:      formatOptionalTime(breakerSt.LastResetAt),
		}
		if breakerSt.Open {
			breakerOut.State = "open"
		}
	}

	return quotaOutput{
		AccountID: ref.ID,
		Handle:    ref.Handle,
		Buckets:   bucketsOut,
		Snapshot:  latestSnap,
		Breaker:   breakerOut,
		Search: quotaSearchView{
			KeywordSearches24h: bucketsOut[string(domain.BucketKeywordSearch)].Used,
		},
	}, nil
}

func (s *Server) handleThreadsGetQuota(ctx context.Context, call Call) (Reply, error) {
	var args threadsGetQuotaArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	out, err := s.buildQuotaOutput(ctx, principal, args.Account)
	if err != nil {
		return nil, err
	}
	return Result{Structured: out}, nil
}

// ---- audit_query ---------------------------------------------------------------------

type auditQueryArgs struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Account string `json:"account"`
	Action  string `json:"action"`
	OpID    string `json:"op_id"`
	Target  string `json:"target"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
}

type auditEntryView struct {
	Seq         int64          `json:"seq"`
	At          string         `json:"at"`
	PrincipalID string         `json:"principal_id,omitempty"`
	Actor       string         `json:"actor"`
	Action      string         `json:"action"`
	Target      string         `json:"target"`
	OpID        string         `json:"op_id,omitempty"`
	Detail      map[string]any `json:"detail"`
	PrevHash    string         `json:"prev_hash"`
	Hash        string         `json:"hash"`
}

type auditQueryOutput struct {
	Entries    []auditEntryView `json:"entries"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

func (s *Server) handleAuditQuery(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Audit == nil {
		return nil, errs.New(errs.CodeUnavailable, "audit log is not configured")
	}
	var args auditQueryArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	from, err := parseRFC3339Arg("from", args.From)
	if err != nil {
		return nil, err
	}
	to, err := parseRFC3339Arg("to", args.To)
	if err != nil {
		return nil, err
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return nil, errs.InvalidArgument("from", "from must not be after to")
	}

	limit := 0
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > audit.MaxQueryLimit {
			return nil, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", audit.MaxQueryLimit))
		}
		limit = *args.Limit
	}

	principal := callMetaFrom(ctx).principal

	target := strings.TrimSpace(args.Target)
	if target == "" && strings.TrimSpace(args.Account) != "" {
		acctArg := strings.TrimSpace(args.Account)
		if s.opts.Accounts != nil {
			if ref, rErr := s.opts.Accounts.Resolve(ctx, principal, acctArg); rErr == nil {
				target = ref.ID
			} else {
				target = acctArg
			}
		} else {
			target = acctArg
		}
	}

	filter := audit.QueryFilter{
		PrincipalID: principal,
		Action:      strings.TrimSpace(args.Action),
		OpID:        strings.TrimSpace(args.OpID),
		Target:      target,
		Limit:       limit,
		Cursor:      strings.TrimSpace(args.Cursor),
	}
	if !from.IsZero() {
		filter.Since = &from
	}
	if !to.IsZero() {
		filter.Until = &to
	}

	page, err := s.opts.Audit.Query(ctx, filter)
	if err != nil {
		return nil, err
	}

	entries := make([]auditEntryView, 0, len(page.Items))
	for _, it := range page.Items {
		detail := it.Detail
		if detail == nil {
			detail = map[string]any{}
		}
		entries = append(entries, auditEntryView{
			Seq:         it.Seq,
			At:          it.At.UTC().Format(time.RFC3339Nano),
			PrincipalID: it.PrincipalID,
			Actor:       it.Actor,
			Action:      it.Action,
			Target:      it.Target,
			OpID:        it.OpID,
			Detail:      detail,
			PrevHash:    it.PrevHash,
			Hash:        it.Hash,
		})
	}
	return Result{
		Structured: auditQueryOutput{
			Entries:    entries,
			NextCursor: page.NextCursor,
		},
	}, nil
}

// ---- threads_list_pending_replies ----------------------------------------------------

type threadsListPendingRepliesArgs struct {
	PostID  string `json:"post_id"`
	Status  string `json:"status"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
	Account string `json:"account"`
}

type pendingRepliesListOutput struct {
	Replies    []pendingReplyView `json:"replies"`
	NextCursor string             `json:"next_cursor,omitempty"`
}

func (s *Server) handleThreadsListPendingReplies(ctx context.Context, call Call) (Reply, error) {
	var args threadsListPendingRepliesArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	postID := strings.TrimSpace(args.PostID)
	if postID == "" {
		return nil, errs.InvalidArgument("post_id", "post_id is required")
	}

	status := strings.ToLower(strings.TrimSpace(args.Status))
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "ignored" {
		return nil, errs.InvalidArgument("status", "status must be pending or ignored")
	}

	limit, err := validateReadLimit(args.Limit)
	if err != nil {
		return nil, err
	}

	var page threads.PendingReplyPage
	if _, err := s.withThreadsAccount(ctx, args.Account, accounts.ScopeThreadsManageReplies, func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		p, err := api.PendingReplies(ctx, tok.Value, postID, threads.PageOptions{
			Limit:  limit,
			Cursor: args.Cursor,
			Status: status,
		})
		if err != nil {
			return err
		}
		page = p
		return nil
	}); err != nil {
		return nil, err
	}

	views := make([]pendingReplyView, 0, len(page.Replies))
	for _, r := range page.Replies {
		views = append(views, buildPendingReplyView(r))
	}
	out := pendingRepliesListOutput{
		Replies:    views,
		NextCursor: page.NextCursor,
	}
	return Result{
		Text:       formatPendingRepliesText(views, page.NextCursor),
		Structured: out,
	}, nil
}
