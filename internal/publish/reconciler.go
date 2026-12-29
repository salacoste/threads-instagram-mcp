package publish

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Reconciler resolves stuck PUBLISHING and OUTCOME_UNKNOWN operations without ever
// creating a replacement container for an unknown publish (F23, FR-043).
type Reconciler struct {
	db               *store.DB
	api              threads.ThreadsAPI
	accounts         *accounts.Registry
	igFactory        func(ctx context.Context, accountID string) (instagram.Client, error)
	tokens           AccountTokenProvider
	quota            QuotaApplier
	guard            UpstreamObserver
	media            MediaResolver
	clk              clock.Clock
	notifier         domain.Notifier
	auditHook        ops.AuditHook
	publishTimeout   time.Duration
	reconcileInitial time.Duration
	maxAttempts      int
	callTimeout      time.Duration
	sweepInterval    time.Duration
	pollInitial      time.Duration
	pollMax          time.Duration
	pollBudget       time.Duration
}

// WithInstagramClientFactory sets an optional factory used to resolve Instagram
// clients/publishers during OUTCOME_UNKNOWN reconciliation.
func (r *Reconciler) WithInstagramClientFactory(fn func(ctx context.Context, accountID string) (instagram.Client, error)) *Reconciler {
	r.igFactory = fn
	return r
}

// NewReconciler constructs a Reconciler with explicit dependencies and defaults.
func NewReconciler(deps ReconcilerDeps) *Reconciler {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	publishTimeout := deps.PublishTimeout
	if publishTimeout <= 0 {
		publishTimeout = DefaultPublishTimeout
	}
	reconcileInitial := deps.ReconcileInitial
	if reconcileInitial <= 0 {
		reconcileInitial = DefaultReconcileInitial
	}
	maxAttempts := deps.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultReconcileMaxAttempts
	}
	callTimeout := deps.CallTimeout
	if callTimeout <= 0 {
		callTimeout = DefaultReconcileCallTimeout
	}
	sweepInterval := deps.SweepInterval
	if sweepInterval <= 0 {
		sweepInterval = DefaultReconcileSweepInterval
	}
	pollInitial := deps.PollInitial
	if pollInitial <= 0 {
		pollInitial = DefaultPollInitial
	}
	pollMax := deps.PollMax
	if pollMax <= 0 {
		pollMax = DefaultPollMax
	}
	pollBudget := deps.PollBudget
	if pollBudget <= 0 {
		pollBudget = DefaultPollBudget
	}
	return &Reconciler{
		db:               deps.DB,
		api:              deps.API,
		accounts:         deps.Accounts,
		igFactory:        deps.IGClientFactory,
		tokens:           resolveTokenProvider(deps.Accounts, deps.TokenProvider),
		quota:            deps.Quota,
		guard:            deps.Guard,
		media:            deps.Media,
		clk:              clk,
		notifier:         deps.Notifier,
		auditHook:        deps.AuditHook,
		publishTimeout:   publishTimeout,
		reconcileInitial: reconcileInitial,
		maxAttempts:      maxAttempts,
		callTimeout:      callTimeout,
		sweepInterval:    sweepInterval,
		pollInitial:      pollInitial,
		pollMax:          pollMax,
		pollBudget:       pollBudget,
	}
}

// Startup sweeps stuck PUBLISHING operations older than publish_timeout to OUTCOME_UNKNOWN
// and reconciles all due OUTCOME_UNKNOWN operations (FR-043 AC1).
func (r *Reconciler) Startup(ctx context.Context) (int, error) {
	if _, err := r.SweepStuck(ctx); err != nil {
		return 0, err
	}
	return r.ReconcileDue(ctx)
}

// SweepStuck finds PUBLISHING operations older than publish_timeout and transitions
// them to OUTCOME_UNKNOWN via store.Operations.ListStuck (FR-043 AC1).
func (r *Reconciler) SweepStuck(ctx context.Context) (int, error) {
	if r == nil || r.db == nil || r.clk == nil {
		return 0, errs.New(errs.CodeInternal, "reconciler is not initialized")
	}

	olderThan := r.clk.Now().UTC().Add(-r.publishTimeout)
	stuck, err := r.db.Operations().ListStuck(ctx, []domain.Phase{domain.PUBLISHING}, olderThan)
	if err != nil {
		return 0, fmt.Errorf("publish: list stuck publishing operations: %w", err)
	}

	swept := 0
	for _, op := range stuck {
		oe := outcomeUnknownOpError("operation stuck in PUBLISHING past publish_timeout")
		patch := store.OpPatch{ErrorJSON: encodeOpError(oe)}
		if domain.Kind(op.Kind) == domain.KindChain {
			if links, decErr := ParseChainLinks(op); decErr == nil && len(links) > 0 {
				for i := range links {
					if links[i].Phase == domain.PUBLISHING {
						links[i].Phase = domain.OUTCOME_UNKNOWN
						links[i].Error = &oe
						break
					}
				}
				patch.ContainerIDsJSON = encodeJSON(links)
			}
		}

		err := transitionAndRecord(ctx, r.db, r.clk, r.notifier, r.auditHook, op,
			domain.PUBLISHING, domain.OUTCOME_UNKNOWN, patch,
			ops.EventDetail{Reason: "publish_timeout", ErrorCode: oe.Code},
		)
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			return swept, fmt.Errorf("publish: sweep stuck %s: %w", op.ID, err)
		}
		swept++
	}
	return swept, nil
}

// ReconcileDue reconciles every OUTCOME_UNKNOWN operation whose backoff window is due
// and whose attempts count is below maxAttempts.
func (r *Reconciler) ReconcileDue(ctx context.Context) (int, error) {
	if r == nil || r.db == nil || r.clk == nil {
		return 0, errs.New(errs.CodeInternal, "reconciler is not initialized")
	}

	now := r.clk.Now().UTC()
	candidates, err := r.listOutcomeUnknown(ctx, now)
	if err != nil {
		return 0, err
	}

	processed := 0
	for _, op := range candidates {
		if op.Attempts >= r.maxAttempts {
			continue
		}
		dueAt := r.nextAttemptAt(op)
		if now.Before(dueAt) {
			continue
		}
		if _, err := r.ReconcileOne(ctx, op.ID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

// Run executes the clock-driven reconcile loop until ctx is cancelled (STORY-07-04).
func (r *Reconciler) Run(ctx context.Context) error {
	if r == nil || r.db == nil || r.clk == nil {
		return errs.New(errs.CodeInternal, "reconciler is not initialized")
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := r.SweepStuck(ctx); err != nil && ctx.Err() == nil {
			return err
		}
		if _, err := r.ReconcileDue(ctx); err != nil && ctx.Err() == nil {
			return err
		}

		wait := r.nextWakeDelay(ctx)
		if err := r.clk.Sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// ReconcileOne reconciles a single OUTCOME_UNKNOWN operation according to its kind.
// It never creates a replacement container for an unknown container publish (F23).
func (r *Reconciler) ReconcileOne(ctx context.Context, opID string) (domain.Operation, error) {
	if r == nil || r.db == nil || r.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
	}

	op, err := r.db.Operations().Get(ctx, opID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeNotFound, fmt.Sprintf("operation %q not found", opID))
		}
		return domain.Operation{}, fmt.Errorf("publish: load operation %s: %w", opID, err)
	}
	if op.Phase != domain.OUTCOME_UNKNOWN {
		return op, nil
	}
	if op.Attempts >= r.maxAttempts {
		return op, nil
	}

	kind := domain.Kind(op.Kind)
	intent, err := decodeIntent(kind, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}

	switch in := intent.(type) {
	case domain.IGPostIntent:
		return r.reconcileIGPublishOp(ctx, op, in)
	case domain.IGCommentReply:
		return r.reconcileIGCommentReplyOp(ctx, op, in)
	case domain.IGCommentHide:
		return r.reconcileIGCommentHideOp(ctx, op, in)
	case domain.IGCommentDelete:
		return r.reconcileIGCommentDeleteOp(ctx, op, in)
	case domain.IGDMSend:
		return r.reconcileIGDMSendOp(ctx, op, in)
	case domain.IGDeleteMedia:
		return r.ReconcileIGDeleteMedia(ctx, op, in)
	case domain.IGPrivateReply, domain.IGToggleComments, domain.IGCollabRespond:
		// Non-idempotent / write-only engagement ops never blindly retry on OUTCOME_UNKNOWN;
		// self-loop until maxAttempts so human can verify on Instagram.
		if op.Attempts+1 >= r.maxAttempts {
			oe := OpError{
				Code:      string(errs.CodeUpstreamError),
				Kind:      string(errs.CodeUpstreamError),
				Message:   fmt.Sprintf("Instagram %s outcome remained unknown after %d reconcile attempts", op.Kind, r.maxAttempts),
				Hint:      "Check Instagram manually to verify whether the action completed before retrying.",
				Retryable: false,
			}
			return r.failReconcile(context.WithoutCancel(ctx), op, oe, "")
		}
		return r.selfLoopReconcile(context.WithoutCancel(ctx), op, "outcome unknown; awaiting manual verification", "", "")
	case domain.PostIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileContainerOp(ctx, op, kind, collectStagedIDs(in.Media))
	case domain.ReplyIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileContainerOp(ctx, op, kind, collectStagedIDs(in.Media))
	case domain.ChainIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileChainOp(ctx, op, in)
	case domain.RepostIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileRepostOp(ctx, op, in)
	case domain.HideReplyIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileHideReplyOp(ctx, op, in.ReplyID, true)
	case domain.UnhideReplyIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileHideReplyOp(ctx, op, in.ReplyID, false)
	case domain.DeletePostIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileDeletePostOp(ctx, op, in)
	case domain.ReviewReplyIntent:
		if r.api == nil || r.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "reconciler is not initialized")
		}
		return r.reconcileReviewReplyOp(ctx, op, in)
	case domain.DisconnectIntent:
		return op, nil
	default:
		return domain.Operation{}, errs.InvalidArgument("kind", fmt.Sprintf("unsupported operation kind %q", op.Kind))
	}
}

func (r *Reconciler) reconcileContainerOp(
	ctx context.Context,
	op domain.Operation,
	kind domain.Kind,
	stagedIDs []string,
) (domain.Operation, error) {
	rec, err := ParseContainerRecord(op)
	if err != nil || strings.TrimSpace(rec.ContainerID) == "" {
		oe := OpError{
			Code:    string(errs.CodeInternal),
			Message: "missing container_id for OUTCOME_UNKNOWN container operation",
		}
		return r.failReconcile(ctx, op, oe, "")
	}

	var resultOp domain.Operation
	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		callCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		st, stErr := r.api.ContainerStatus(callCtx, token, rec.ContainerID)
		cancel()

		persistCtx := context.WithoutCancel(ctx)
		if stErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, kind, stErr)
			if isReconcileRetryable(stErr, callCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, stErr.Error(), "", rec.ContainerID)
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(stErr), "")
			return failErr
		}

		switch strings.ToUpper(strings.TrimSpace(st.Status)) {
		case "PUBLISHED", "FINISHED":
			// F23: idempotent Publish with the exact same creation_id.
			pubCtx, pubCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
			mediaID, pubErr := r.api.Publish(pubCtx, token, acct.MetaUserID, rec.ContainerID)
			pubCancel()

			if pubErr != nil {
				observeUpstreamError(persistCtx, r.guard, op.AccountID, kind, pubErr)
				if isReconcileRetryable(pubErr, pubCtx) {
					var loopErr error
					resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, pubErr.Error(), "", rec.ContainerID)
					return loopErr
				}
				var failErr error
				resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(pubErr), "")
				return failErr
			}

			permalink, warnReason := fetchPermalinkWithWarning(persistCtx, r.api, token, mediaID)
			var okErr error
			resultOp, okErr = r.publishReconcileWithReason(persistCtx, op, mediaID, permalink, "", rec.ContainerID, warnReason, stagedIDs)
			return okErr

		case "EXPIRED", "ERROR":
			oe, _ := containerFailedOpError(st.Status, st.ErrorMessage)
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, oe, "")
			return failErr

		default:
			var loopErr error
			resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, fmt.Sprintf("container still %s", st.Status), "", rec.ContainerID)
			return loopErr
		}
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), "", rec.ContainerID)
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(useErr), "")
	}
	return resultOp, nil
}

func (r *Reconciler) reconcileChainOp(ctx context.Context, op domain.Operation, intent domain.ChainIntent) (domain.Operation, error) {
	links, err := ParseChainLinks(op)
	if err != nil || len(links) == 0 {
		oe := OpError{Code: string(errs.CodeInternal), Message: "missing chain link state for reconcile"}
		return r.failChainReconcile(ctx, op, links, oe)
	}

	unknownIdx := -1
	for i := range links {
		if links[i].Phase == domain.OUTCOME_UNKNOWN || links[i].Phase == domain.PUBLISHING {
			unknownIdx = i
			break
		}
	}
	if unknownIdx < 0 {
		// All links might already be published; finalize if so.
		allPublished := true
		for _, l := range links {
			if l.Phase != domain.PUBLISHED {
				allPublished = false
				break
			}
		}
		if allPublished {
			return r.publishReconcile(ctx, op, links[0].MediaID, links[0].Permalink, encodeJSON(links), "", collectChainStagedIDs(intent.Links))
		}
		oe := OpError{Code: string(errs.CodeInternal), Message: "no unknown link found for chain reconcile"}
		return r.failChainReconcile(ctx, op, links, oe)
	}

	containerID := strings.TrimSpace(links[unknownIdx].ContainerID)
	if containerID == "" {
		oe := OpError{Code: string(errs.CodeInternal), Message: "unknown chain link has no container_id"}
		links[unknownIdx].Phase = domain.FAILED
		links[unknownIdx].Error = &oe
		return r.failChainReconcile(ctx, op, links, oe)
	}

	var resultOp domain.Operation
	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		callCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		st, stErr := r.api.ContainerStatus(callCtx, token, containerID)
		cancel()

		persistCtx := context.WithoutCancel(ctx)
		if stErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindChain, stErr)
			if isReconcileRetryable(stErr, callCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, stErr.Error(), encodeJSON(links), containerID)
				return loopErr
			}
			oe := opErrorFromErr(stErr)
			links[unknownIdx].Phase = domain.FAILED
			links[unknownIdx].Error = &oe
			var failErr error
			resultOp, failErr = r.failChainReconcile(persistCtx, op, links, oe)
			return failErr
		}

		switch strings.ToUpper(strings.TrimSpace(st.Status)) {
		case "PUBLISHED", "FINISHED":
			// F23: idempotent Publish with the exact same creation_id for the unknown link.
			pubCtx, pubCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
			mediaID, pubErr := r.api.Publish(pubCtx, token, acct.MetaUserID, containerID)
			pubCancel()

			if pubErr != nil {
				observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindChain, pubErr)
				if isReconcileRetryable(pubErr, pubCtx) {
					var loopErr error
					resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, pubErr.Error(), encodeJSON(links), containerID)
					return loopErr
				}
				oe := opErrorFromErr(pubErr)
				links[unknownIdx].Phase = domain.FAILED
				links[unknownIdx].Error = &oe
				var failErr error
				resultOp, failErr = r.failChainReconcile(persistCtx, op, links, oe)
				return failErr
			}

			links[unknownIdx].MediaID = mediaID
			links[unknownIdx].Permalink = fetchPermalinkBestEffort(persistCtx, r.api, token, mediaID)
			links[unknownIdx].Phase = domain.PUBLISHED
			links[unknownIdx].Error = nil
			commitChainLinkQuota(persistCtx, r.db, r.quota, op.ID, unknownIdx)
			_ = updateContainerIDsInPlace(persistCtx, r.db, r.clk, op.ID, domain.OUTCOME_UNKNOWN, encodeJSON(links))

			// Continue publishing remaining links under the same approval (STORY-07-07 AC4).
			endPhase, endOE, _ := publishRemainingChainLinks(
				ctx, r.db, r.api, r.clk, r.media, r.quota, r.guard,
				op, domain.OUTCOME_UNKNOWN, acct.MetaUserID, token, intent.Links, links, unknownIdx+1,
				r.pollInitial, r.pollMax, r.pollBudget, r.publishTimeout,
			)
			switch endPhase {
			case domain.PUBLISHED:
				var okErr error
				resultOp, okErr = r.publishReconcile(persistCtx, op, links[0].MediaID, links[0].Permalink, encodeJSON(links), "", collectChainStagedIDs(intent.Links))
				return okErr
			case domain.OUTCOME_UNKNOWN:
				// A later link entered OUTCOME_UNKNOWN; reset attempts to 1 for the new link.
				patch := store.OpPatch{
					ContainerIDsJSON: encodeJSON(links),
					MediaID:          links[0].MediaID,
					Permalink:        links[0].Permalink,
					ErrorJSON:        encodeOpError(endOE),
					Attempts:         1,
				}
				if err := transitionAndRecord(persistCtx, r.db, r.clk, r.notifier, r.auditHook, op,
					domain.OUTCOME_UNKNOWN, domain.OUTCOME_UNKNOWN, patch,
					ops.EventDetail{ErrorCode: endOE.Code, Attempt: 1},
				); err != nil {
					return err
				}
				reloaded, getErr := r.db.Operations().Get(persistCtx, op.ID)
				if getErr != nil {
					return getErr
				}
				resultOp = reloaded
				return nil
			case domain.FAILED:
				var failErr error
				resultOp, failErr = r.failChainReconcile(persistCtx, op, links, endOE)
				return failErr
			case domain.PREPARED,
				domain.APPROVED,
				domain.SCHEDULED,
				domain.CONTAINER_CREATED,
				domain.CONTAINER_READY,
				domain.PUBLISHING,
				domain.CANCELLED,
				domain.EXPIRED,
				domain.MISSED:
				return errs.New(errs.CodeInternal, fmt.Sprintf("unexpected chain reconcile end phase %s", endPhase))
			default:
				return errs.New(errs.CodeInternal, fmt.Sprintf("unexpected chain reconcile end phase %s", endPhase))
			}

		case "EXPIRED", "ERROR":
			// Never create a new container for an expired/errored unknown link (STORY-07-07 AC5).
			oe, _ := containerFailedOpError(st.Status, st.ErrorMessage)
			links[unknownIdx].Phase = domain.FAILED
			links[unknownIdx].Error = &oe
			var failErr error
			resultOp, failErr = r.failChainReconcile(persistCtx, op, links, oe)
			return failErr

		default:
			var loopErr error
			resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, fmt.Sprintf("container still %s", st.Status), encodeJSON(links), containerID)
			return loopErr
		}
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), encodeJSON(links), containerID)
		}
		oe := opErrorFromErr(useErr)
		links[unknownIdx].Phase = domain.FAILED
		links[unknownIdx].Error = &oe
		return r.failChainReconcile(persistCtx, op, links, oe)
	}
	return resultOp, nil
}

func (r *Reconciler) reconcileRepostOp(ctx context.Context, op domain.Operation, intent domain.RepostIntent) (domain.Operation, error) {
	var resultOp domain.Operation
	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		persistCtx := context.WithoutCancel(ctx)

		// Check account's posts/reposts first before repeating repost (STORY-07-06).
		readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		page, listErr := r.api.ListPosts(readCtx, token, acct.MetaUserID, threads.ListPostsOptions{Limit: 100})
		cancel()

		if listErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindRepost, listErr)
			if isReconcileRetryable(listErr, readCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, listErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(listErr), "")
			return failErr
		}

		for _, p := range page.Posts {
			if p.RepostedPost != nil && p.RepostedPost.ID == intent.PostID {
				var okErr error
				resultOp, okErr = r.publishReconcile(persistCtx, op, p.ID, p.Permalink, "", "", nil)
				return okErr
			}
		}

		// Not confirmed in list; repeat repost(post_id) at most once (idempotent per account+post).
		retryCtx, retryCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		repostID, repErr := r.api.Repost(retryCtx, token, intent.PostID)
		retryCancel()

		if repErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindRepost, repErr)
			if isReconcileRetryable(repErr, retryCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, repErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(repErr), "")
			return failErr
		}

		permalink, warnReason := fetchPermalinkWithWarning(persistCtx, r.api, token, repostID)
		var okErr error
		resultOp, okErr = r.publishReconcileWithReason(persistCtx, op, repostID, permalink, "", "", warnReason, nil)
		return okErr
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(useErr), "")
	}
	return resultOp, nil
}

func (r *Reconciler) reconcileHideReplyOp(ctx context.Context, op domain.Operation, replyID string, wantHidden bool) (domain.Operation, error) {
	var resultOp domain.Operation
	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		persistCtx := context.WithoutCancel(ctx)

		// Check reply's hide_status first (STORY-10-01).
		readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		post, getErr := r.api.GetPost(readCtx, token, replyID, []string{"id", "hide_status", "replied_to", "root_post"})
		cancel()

		if getErr != nil {
			if isReconcileRetryable(getErr, readCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, getErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(getErr), "")
			return failErr
		}

		hideStatus := strings.ToUpper(strings.TrimSpace(post.HideStatus))
		if hideStatus == "" {
			// Fallback: inspect conversation under account's posts if thread_get omits hide_status.
			foundStatus, scanErr := r.findReplyHideStatus(ctx, token, acct.MetaUserID, replyID)
			if scanErr != nil && isReconcileRetryable(scanErr, ctx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, scanErr.Error(), "", "")
				return loopErr
			}
			hideStatus = foundStatus
		}

		if hideStatus != "" {
			isHidden := hideStatus == "HIDDEN"
			if isHidden == wantHidden {
				var okErr error
				resultOp, okErr = r.publishReconcile(persistCtx, op, replyID, "", "", "", nil)
				return okErr
			}
		}

		// State does not match intent yet; re-send idempotent manage_reply POST once.
		retryCtx, retryCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		var callErr error
		if wantHidden {
			callErr = r.api.HideReply(retryCtx, token, replyID)
		} else {
			callErr = r.api.UnhideReply(retryCtx, token, replyID)
		}
		retryCancel()

		if callErr != nil {
			if isReconcileRetryable(callErr, retryCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, callErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(callErr), "")
			return failErr
		}

		var okErr error
		resultOp, okErr = r.publishReconcile(persistCtx, op, replyID, "", "", "", nil)
		return okErr
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(useErr), "")
	}
	return resultOp, nil
}

func (r *Reconciler) findReplyHideStatus(ctx context.Context, token, metaUserID, replyID string) (string, error) {
	listCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	page, err := r.api.ListPosts(listCtx, token, metaUserID, threads.ListPostsOptions{Limit: 100})
	cancel()
	if err != nil {
		return "", err
	}
	for _, p := range page.Posts {
		convCtx, convCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		conv, cErr := r.api.Conversation(convCtx, token, p.ID, threads.PageOptions{Limit: 100})
		convCancel()
		if cErr != nil {
			if isReconcileRetryable(cErr, convCtx) {
				return "", cErr
			}
			continue
		}
		for _, rep := range conv.Replies {
			if rep.ID == replyID {
				return strings.ToUpper(strings.TrimSpace(rep.HideStatus)), nil
			}
		}
	}
	return "", nil
}

func (r *Reconciler) reconcileDeletePostOp(ctx context.Context, op domain.Operation, intent domain.DeletePostIntent) (domain.Operation, error) {
	var resultOp domain.Operation
	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, _ domain.AccountRef, token string, _ []string) error {
		persistCtx := context.WithoutCancel(ctx)

		// GET the post first: 404 / not_found means it was already deleted -> PUBLISHED (STORY-10-02).
		readCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		_, getErr := r.api.GetPost(readCtx, token, intent.PostID, []string{"id"})
		cancel()

		if getErr != nil {
			if e, ok := errs.As(getErr); ok && e.Code == errs.CodeNotFound {
				var okErr error
				resultOp, okErr = r.publishReconcile(persistCtx, op, intent.PostID, "", "", "", nil)
				return okErr
			}
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindDeletePost, getErr)
			if isReconcileRetryable(getErr, readCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, getErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(getErr), "")
			return failErr
		}

		// Post still exists: re-send DELETE once.
		delCtx, delCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		res, delErr := r.api.Delete(delCtx, token, intent.PostID)
		delCancel()

		if delErr != nil {
			if e, ok := errs.As(delErr); ok && e.Code == errs.CodeNotFound {
				var okErr error
				resultOp, okErr = r.publishReconcile(persistCtx, op, intent.PostID, "", "", "", nil)
				return okErr
			}
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindDeletePost, delErr)
			if isReconcileRetryable(delErr, delCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, delErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(delErr), "")
			return failErr
		}

		deletedID := res.DeletedID
		if deletedID == "" {
			deletedID = intent.PostID
		}
		var okErr error
		resultOp, okErr = r.publishReconcile(persistCtx, op, deletedID, "", "", "", nil)
		return okErr
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(useErr), "")
	}
	return resultOp, nil
}

func (r *Reconciler) reconcileReviewReplyOp(ctx context.Context, op domain.Operation, intent domain.ReviewReplyIntent) (domain.Operation, error) {
	wantApprove := strings.EqualFold(intent.Action, "approve")
	var resultOp domain.Operation

	useErr := r.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, _ []string) error {
		persistCtx := context.WithoutCancel(ctx)

		// Inspect current pending/approved/ignored state across the account's posts before retrying.
		alreadyDone, scanErr := r.inspectPendingReplyState(ctx, token, acct.MetaUserID, intent.ReplyID, wantApprove)
		if scanErr != nil {
			if isReconcileRetryable(scanErr, ctx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, scanErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(scanErr), "")
			return failErr
		}

		if alreadyDone {
			var okErr error
			resultOp, okErr = r.publishReconcile(persistCtx, op, intent.ReplyID, "", "", "", nil)
			return okErr
		}

		// Still pending (or not located in recent posts): retry ManagePendingReply at most once.
		retryCtx, retryCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		callErr := r.api.ManagePendingReply(retryCtx, token, intent.ReplyID, wantApprove)
		retryCancel()

		if callErr != nil {
			if isReconcileRetryable(callErr, retryCtx) {
				var loopErr error
				resultOp, loopErr = r.selfLoopReconcile(persistCtx, op, callErr.Error(), "", "")
				return loopErr
			}
			var failErr error
			resultOp, failErr = r.failReconcile(persistCtx, op, opErrorFromErr(callErr), "")
			return failErr
		}

		var okErr error
		resultOp, okErr = r.publishReconcile(persistCtx, op, intent.ReplyID, "", "", "", nil)
		return okErr
	})
	if useErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		if isReconcileRetryable(useErr, ctx) {
			return r.selfLoopReconcile(persistCtx, op, useErr.Error(), "", "")
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(useErr), "")
	}
	return resultOp, nil
}

func (r *Reconciler) inspectPendingReplyState(ctx context.Context, token, metaUserID, replyID string, wantApprove bool) (alreadyDone bool, err error) {
	listCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	page, err := r.api.ListPosts(listCtx, token, metaUserID, threads.ListPostsOptions{Limit: 100})
	cancel()
	if err != nil {
		return false, err
	}

	for _, p := range page.Posts {
		if wantApprove {
			repCtx, repCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
			replies, rErr := r.api.Replies(repCtx, token, p.ID, threads.PageOptions{Limit: 100})
			repCancel()
			if rErr != nil {
				if isReconcileRetryable(rErr, repCtx) {
					return false, rErr
				}
			} else {
				for _, rep := range replies.Replies {
					if rep.ID == replyID {
						return true, nil
					}
				}
			}
		} else {
			ignCtx, ignCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
			ignored, iErr := r.api.PendingReplies(ignCtx, token, p.ID, threads.PageOptions{Limit: 100, Status: "ignored"})
			ignCancel()
			if iErr != nil {
				if isReconcileRetryable(iErr, ignCtx) {
					return false, iErr
				}
			} else {
				for _, pr := range ignored.Replies {
					if pr.ID == replyID {
						return true, nil
					}
				}
			}
		}

		pendCtx, pendCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		pending, pErr := r.api.PendingReplies(pendCtx, token, p.ID, threads.PageOptions{Limit: 100, Status: "pending"})
		pendCancel()
		if pErr != nil {
			if isReconcileRetryable(pErr, pendCtx) {
				return false, pErr
			}
			continue
		}
		for _, pr := range pending.Replies {
			if pr.ID == replyID {
				return false, nil
			}
		}
	}
	return false, nil
}

func (r *Reconciler) publishReconcile(
	ctx context.Context,
	op domain.Operation,
	mediaID, permalink, containerIDsJSON, containerID string,
	stagedIDs []string,
) (domain.Operation, error) {
	reason := ""
	if domain.Kind(op.Kind) == domain.KindIGPublish && strings.TrimSpace(mediaID) != "" && strings.TrimSpace(permalink) == "" {
		reason = "permalink_fetch_failed"
	}
	return r.publishReconcileWithReason(ctx, op, mediaID, permalink, containerIDsJSON, containerID, reason, stagedIDs)
}

func (r *Reconciler) publishReconcileWithReason(
	ctx context.Context,
	op domain.Operation,
	mediaID, permalink, containerIDsJSON, containerID, reason string,
	stagedIDs []string,
) (domain.Operation, error) {
	patch := store.OpPatch{
		ContainerIDsJSON: containerIDsJSON,
		MediaID:          mediaID,
		Permalink:        permalink,
	}
	if err := transitionAndRecord(ctx, r.db, r.clk, r.notifier, r.auditHook, op,
		domain.OUTCOME_UNKNOWN, domain.PUBLISHED, patch,
		ops.EventDetail{ContainerID: containerID, MediaID: mediaID, Reason: reason},
	); err != nil {
		return domain.Operation{}, err
	}
	// Invariant I4: commit quota ONLY on PUBLISHED.
	applyQuotaPhase(ctx, r.quota, op.ID, domain.PUBLISHED)
	markStagedPublished(ctx, r.media, r.clk, stagedIDs)
	return r.db.Operations().Get(ctx, op.ID)
}

func (r *Reconciler) failReconcile(
	ctx context.Context,
	op domain.Operation,
	oe OpError,
	containerIDsJSON string,
) (domain.Operation, error) {
	patch := store.OpPatch{
		ContainerIDsJSON: containerIDsJSON,
		ErrorJSON:        encodeOpError(oe),
	}
	if err := transitionAndRecord(ctx, r.db, r.clk, r.notifier, r.auditHook, op,
		domain.OUTCOME_UNKNOWN, domain.FAILED, patch,
		ops.EventDetail{ErrorCode: oe.Code},
	); err != nil {
		return domain.Operation{}, err
	}
	// Invariant I4: release quota on FAILED.
	applyQuotaPhase(ctx, r.quota, op.ID, domain.FAILED)
	return r.db.Operations().Get(ctx, op.ID)
}

func (r *Reconciler) failChainReconcile(
	ctx context.Context,
	op domain.Operation,
	links []ChainLinkState,
	oe OpError,
) (domain.Operation, error) {
	patch := store.OpPatch{
		ContainerIDsJSON: encodeJSON(links),
		ErrorJSON:        encodeOpError(oe),
	}
	if len(links) > 0 && links[0].MediaID != "" {
		patch.MediaID = links[0].MediaID
		patch.Permalink = links[0].Permalink
	}
	if err := transitionAndRecord(ctx, r.db, r.clk, r.notifier, r.auditHook, op,
		domain.OUTCOME_UNKNOWN, domain.FAILED, patch,
		ops.EventDetail{ErrorCode: oe.Code},
	); err != nil {
		return domain.Operation{}, err
	}
	releaseChainUnpublishedQuota(ctx, r.quota, op.ID, links)
	return r.db.Operations().Get(ctx, op.ID)
}

func (r *Reconciler) selfLoopReconcile(
	ctx context.Context,
	op domain.Operation,
	cause, containerIDsJSON, containerID string,
) (domain.Operation, error) {
	nextAttempt := op.Attempts + 1
	oe := outcomeUnknownOpError(cause)
	if nextAttempt >= r.maxAttempts {
		oe = reconcileExhaustedOpError(nextAttempt, cause)
	}
	patch := store.OpPatch{
		ContainerIDsJSON: containerIDsJSON,
		ErrorJSON:        encodeOpError(oe),
		Attempts:         nextAttempt,
	}
	if err := transitionAndRecord(ctx, r.db, r.clk, r.notifier, r.auditHook, op,
		domain.OUTCOME_UNKNOWN, domain.OUTCOME_UNKNOWN, patch,
		ops.EventDetail{ContainerID: containerID, ErrorCode: oe.Code, Attempt: nextAttempt},
	); err != nil {
		return domain.Operation{}, err
	}

	if nextAttempt >= r.maxAttempts && r.notifier != nil {
		_ = r.notifier.Notify(ctx, domain.Notification{
			Kind:    NotificationKindReconcileExhausted,
			OpID:    op.ID,
			Message: fmt.Sprintf("reconciliation exhausted after %d attempts for operation %s; inspect manually before retrying", nextAttempt, op.ID),
		})
	}
	return r.db.Operations().Get(ctx, op.ID)
}

func (r *Reconciler) listOutcomeUnknown(ctx context.Context, now time.Time) ([]domain.Operation, error) {
	return r.db.Operations().ListStuck(ctx, []domain.Phase{domain.OUTCOME_UNKNOWN}, now.Add(24*365*time.Hour))
}

func (r *Reconciler) backoffForAttempt(attempt int) time.Duration {
	if attempt <= 0 {
		return 0
	}
	d := r.reconcileInitial
	for i := 1; i < attempt; i++ {
		d *= 2
	}
	return d
}

func (r *Reconciler) nextAttemptAt(op domain.Operation) time.Time {
	if op.Attempts <= 0 {
		return op.UpdatedAt.UTC()
	}
	return op.UpdatedAt.UTC().Add(r.backoffForAttempt(op.Attempts))
}

func (r *Reconciler) nextWakeDelay(ctx context.Context) time.Duration {
	now := r.clk.Now().UTC()
	wait := r.sweepInterval
	candidates, err := r.listOutcomeUnknown(ctx, now)
	if err != nil {
		return wait
	}
	for _, op := range candidates {
		if op.Attempts >= r.maxAttempts {
			continue
		}
		dueAt := r.nextAttemptAt(op)
		rem := dueAt.Sub(now)
		if rem <= 0 {
			return 0
		}
		if rem < wait {
			wait = rem
		}
	}
	return wait
}
