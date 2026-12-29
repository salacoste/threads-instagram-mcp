package publish

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

// Executor executes human-approved Threads write operations through container creation,
// status polling, PUBLISHING-before-call persistence (I3), and quota commit/release (I4).
type Executor struct {
	db                   *store.DB
	api                  threads.ThreadsAPI
	accounts             *accounts.Registry
	igFactory            func(ctx context.Context, accountID string) (instagram.Client, error)
	tokens               AccountTokenProvider
	quota                QuotaApplier
	guard                UpstreamObserver
	media                MediaResolver
	clk                  clock.Clock
	notifier             domain.Notifier
	auditHook            ops.AuditHook
	pollInitial          time.Duration
	pollMax              time.Duration
	pollBudget           time.Duration
	igPollBudgetOverride  time.Duration
	publishTimeout        time.Duration
	igDMHumanAgentEnabled bool
}

// WithIGDMHumanAgentEnabled configures whether HUMAN_AGENT sends are permitted.
func (e *Executor) WithIGDMHumanAgentEnabled(enabled bool) *Executor {
	e.igDMHumanAgentEnabled = enabled
	return e
}

// WithInstagramClientFactory sets an optional factory used to resolve Instagram
// clients/publishers for ig_publish operations.
func (e *Executor) WithInstagramClientFactory(fn func(ctx context.Context, accountID string) (instagram.Client, error)) *Executor {
	e.igFactory = fn
	return e
}

// NewExecutor constructs an Executor with explicit dependencies and defaults.
func NewExecutor(deps ExecutorDeps) *Executor {
	clk := deps.Clock
	if clk == nil {
		clk = clock.Real{}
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
	publishTimeout := deps.PublishTimeout
	if publishTimeout <= 0 {
		publishTimeout = DefaultPublishTimeout
	}
	return &Executor{
		db:                   deps.DB,
		api:                  deps.API,
		accounts:             deps.Accounts,
		igFactory:            deps.IGClientFactory,
		tokens:               resolveTokenProvider(deps.Accounts, deps.TokenProvider),
		quota:                deps.Quota,
		guard:                deps.Guard,
		media:                deps.Media,
		clk:                  clk,
		notifier:             deps.Notifier,
		auditHook:            deps.AuditHook,
		pollInitial:          pollInitial,
		pollMax:              pollMax,
		pollBudget:           pollBudget,
		igPollBudgetOverride:  deps.PollBudget,
		publishTimeout:        publishTimeout,
		igDMHumanAgentEnabled: deps.IGDMHumanAgentEnabled,
	}
}

// Execute validates approval (I2), transitions the approved operation through its lifecycle,
// persists PUBLISHING before any Meta publish/action call (I3), and commits or releases quota (I4).
func (e *Executor) Execute(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}

	// Invariant I2: verify unforgeable approval token before loading or calling Meta.
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval is invalid or empty")
	}

	op, err := e.db.Operations().Get(ctx, approval.OpID())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation not found for approval")
		}
		return domain.Operation{}, fmt.Errorf("publish: load operation %s: %w", approval.OpID(), err)
	}

	// Invariant I2: exact match on op_id, payload_digest, and principal_id with 0 Meta calls on mismatch.
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}

	if op.Phase != domain.APPROVED {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be executed", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}

	kind := domain.Kind(op.Kind)
	intent, err := decodeIntent(kind, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}

	// Re-verify canonical digest of decoded intent against op.PayloadDigest (I2).
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	switch in := intent.(type) {
	case domain.IGPostIntent:
		return e.executeIGPublish(ctx, op, in)
	case domain.IGCommentReply:
		return e.executeIGCommentReply(ctx, op, in)
	case domain.IGCommentHide:
		return e.executeIGCommentHide(ctx, op, in)
	case domain.IGCommentDelete:
		return e.executeIGCommentDelete(ctx, op, in)
	case domain.IGDMSend:
		return e.executeIGDMSend(ctx, op, in)
	case domain.IGPrivateReply:
		return e.executeIGPrivateReply(ctx, op, in)
	case domain.IGToggleComments:
		return e.executeIGToggleComments(ctx, op, in)
	case domain.IGDeleteMedia:
		return e.executeIGDeleteMedia(ctx, op, in)
	case domain.IGCollabRespond:
		return e.executeIGCollabRespond(ctx, op, in)
	case domain.PostIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeSingleContainer(ctx, op, in)
	case domain.ReplyIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeSingleContainer(ctx, op, replyToPostIntent(in))
	case domain.ChainIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeChain(ctx, op, in)
	case domain.RepostIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeDirect(ctx, op, kind, func(callCtx context.Context, acct domain.AccountRef, token string) (string, string, error) {
			id, err := e.api.Repost(callCtx, token, in.PostID)
			if err != nil {
				return "", "", err
			}
			permalink := fetchPermalinkBestEffort(ctx, e.api, token, id)
			return id, permalink, nil
		})
	case domain.HideReplyIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeDirect(ctx, op, kind, func(callCtx context.Context, _ domain.AccountRef, token string) (string, string, error) {
			if err := e.api.HideReply(callCtx, token, in.ReplyID); err != nil {
				return "", "", err
			}
			return in.ReplyID, "", nil
		})
	case domain.UnhideReplyIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeDirect(ctx, op, kind, func(callCtx context.Context, _ domain.AccountRef, token string) (string, string, error) {
			if err := e.api.UnhideReply(callCtx, token, in.ReplyID); err != nil {
				return "", "", err
			}
			return in.ReplyID, "", nil
		})
	case domain.DeletePostIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeDirect(ctx, op, kind, func(callCtx context.Context, _ domain.AccountRef, token string) (string, string, error) {
			res, err := e.api.Delete(callCtx, token, in.PostID)
			if err != nil {
				return "", "", err
			}
			deletedID := res.DeletedID
			if deletedID == "" {
				deletedID = in.PostID
			}
			return deletedID, "", nil
		})
	case domain.ReviewReplyIntent:
		if e.api == nil || e.tokens == nil {
			return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
		}
		return e.executeDirect(ctx, op, kind, func(callCtx context.Context, _ domain.AccountRef, token string) (string, string, error) {
			approve := strings.EqualFold(in.Action, "approve")
			if err := e.api.ManagePendingReply(callCtx, token, in.ReplyID, approve); err != nil {
				return "", "", err
			}
			return in.ReplyID, "", nil
		})
	case domain.DisconnectIntent:
		return domain.Operation{}, errs.InvalidArgument("kind", "disconnect operations are not executed by publish.Executor")
	default:
		return domain.Operation{}, errs.InvalidArgument("kind", fmt.Sprintf("unsupported operation kind %q", op.Kind))
	}
}

func (e *Executor) executeSingleContainer(ctx context.Context, op domain.Operation, intent domain.PostIntent) (domain.Operation, error) {
	kind := domain.Kind(op.Kind)
	var resultOp domain.Operation
	var finalErr error

	useErr := e.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, scopes []string) error {
		if reqScope := requiredScopeForPost(intent); reqScope != "" && !hasScope(scopes, reqScope) {
			msErr := missingScopeError(reqScope)
			resultOp, finalErr = e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(msErr), msErr, "")
			return nil
		}

		resolvedMedia, stagedIDs, resErr := resolveMediaRefs(ctx, e.media, op.PrincipalID, intent.Media)
		if resErr != nil {
			resultOp, finalErr = e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(resErr), resErr, "")
			return nil
		}

		parentID, childIDs, oe, createErr := e.createAndPrepareParentContainer(ctx, acct.MetaUserID, token, intent, resolvedMedia, kind, op.AccountID)
		if createErr != nil {
			resultOp, finalErr = e.failOp(ctx, op, domain.APPROVED, oe, createErr, "")
			return nil
		}

		recJSON := encodeJSON(ContainerRecord{ContainerID: parentID, ChildIDs: childIDs})
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.APPROVED, domain.CONTAINER_CREATED,
			store.OpPatch{ContainerIDsJSON: recJSON},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		if pollOE, pollErr := pollContainerUntilReady(ctx, e.api, e.clk, token, parentID, e.pollInitial, e.pollMax, e.pollBudget, e.guard, op.AccountID, kind); pollErr != nil {
			resultOp, finalErr = e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, recJSON)
			return nil
		}

		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_CREATED, domain.CONTAINER_READY,
			store.OpPatch{},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		// Invariant I3: persist PUBLISHING via CAS BEFORE calling ThreadsAPI.Publish.
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_READY, domain.PUBLISHING,
			store.OpPatch{},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		pubCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
		mediaID, pubErr := e.api.Publish(pubCtx, token, acct.MetaUserID, parentID)
		cancel()

		if pubErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, kind, pubErr)

			if isUnknownOutcome(pubErr, pubCtx) {
				oe := outcomeUnknownOpError(pubErr.Error())
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ContainerID: parentID, ErrorCode: oe.Code},
				); err != nil {
					return err
				}
				reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
				if getErr != nil {
					return getErr
				}
				resultOp = reloaded
				finalErr = nil
				return nil
			}

			resultOp, finalErr = e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(pubErr), pubErr, "")
			return nil
		}

		permalink, warnReason := fetchPermalinkWithWarning(ctx, e.api, token, mediaID)
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.PUBLISHING, domain.PUBLISHED,
			store.OpPatch{MediaID: mediaID, Permalink: permalink},
			ops.EventDetail{ContainerID: parentID, MediaID: mediaID, Reason: warnReason},
		); err != nil {
			return err
		}
		// Invariant I4: commit quota ONLY on PUBLISHED.
		applyQuotaPhase(ctx, e.quota, op.ID, domain.PUBLISHED)
		markStagedPublished(ctx, e.media, e.clk, stagedIDs)

		reloaded, getErr := e.db.Operations().Get(ctx, op.ID)
		if getErr != nil {
			return getErr
		}
		resultOp = reloaded
		finalErr = nil
		return nil
	})
	if useErr != nil {
		return e.failOp(context.WithoutCancel(ctx), op, domain.APPROVED, opErrorFromErr(useErr), useErr, "")
	}
	return resultOp, finalErr
}

func (e *Executor) executeDirect(
	ctx context.Context,
	op domain.Operation,
	kind domain.Kind,
	action func(callCtx context.Context, acct domain.AccountRef, token string) (mediaID, permalink string, err error),
) (domain.Operation, error) {
	if !domain.CanTransitionFor(kind, domain.APPROVED, domain.PUBLISHING) {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation kind %s cannot transition directly from APPROVED to PUBLISHING", kind),
		)
	}

	var resultOp domain.Operation
	var finalErr error

	useErr := e.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, scopes []string) error {
		if reqScope := requiredScopeForKind(kind); reqScope != "" && !hasScope(scopes, reqScope) {
			msErr := missingScopeError(reqScope)
			resultOp, finalErr = e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(msErr), msErr, "")
			return nil
		}

		// Invariant I3: persist PUBLISHING via CAS BEFORE calling Meta direct action.
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.APPROVED, domain.PUBLISHING,
			store.OpPatch{},
			ops.EventDetail{},
		); err != nil {
			return err
		}

		callCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
		mediaID, permalink, callErr := action(callCtx, acct, token)
		cancel()

		if callErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, kind, callErr)

			if isUnknownOutcome(callErr, callCtx) {
				oe := outcomeUnknownOpError(callErr.Error())
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ErrorCode: oe.Code},
				); err != nil {
					return err
				}
				reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
				if getErr != nil {
					return getErr
				}
				resultOp = reloaded
				finalErr = nil
				return nil
			}

			resultOp, finalErr = e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(callErr), callErr, "")
			return nil
		}

		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.PUBLISHING, domain.PUBLISHED,
			store.OpPatch{MediaID: mediaID, Permalink: permalink},
			ops.EventDetail{MediaID: mediaID},
		); err != nil {
			return err
		}
		applyQuotaPhase(ctx, e.quota, op.ID, domain.PUBLISHED)

		reloaded, getErr := e.db.Operations().Get(ctx, op.ID)
		if getErr != nil {
			return getErr
		}
		resultOp = reloaded
		finalErr = nil
		return nil
	})
	if useErr != nil {
		return e.failOp(context.WithoutCancel(ctx), op, domain.APPROVED, opErrorFromErr(useErr), useErr, "")
	}
	return resultOp, finalErr
}

func (e *Executor) executeChain(ctx context.Context, op domain.Operation, intent domain.ChainIntent) (domain.Operation, error) {
	if len(intent.Links) == 0 {
		err := errs.InvalidArgument("links", "chain requires at least one link")
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	links := make([]ChainLinkState, len(intent.Links))
	for i := range intent.Links {
		links[i] = ChainLinkState{
			Index: i,
			Phase: domain.PREPARED,
		}
	}

	var resultOp domain.Operation
	var finalErr error

	useErr := e.tokens.UseAccount(ctx, op.PrincipalID, op.AccountID, func(ctx context.Context, acct domain.AccountRef, token string, scopes []string) error {
		// Pre-check scopes across all links before calling Meta.
		for _, linkIntent := range intent.Links {
			if reqScope := requiredScopeForPost(linkIntent); reqScope != "" && !hasScope(scopes, reqScope) {
				msErr := missingScopeError(reqScope)
				linksJSON := encodeJSON(links)
				resultOp, finalErr = e.failChainOp(ctx, op, domain.APPROVED, links, opErrorFromErr(msErr), msErr, linksJSON)
				return nil
			}
		}

		// Execute link 0 driving the op through APPROVED -> CONTAINER_CREATED -> CONTAINER_READY -> PUBLISHING.
		link0 := intent.Links[0]
		resolved0, _, resErr := resolveMediaRefs(ctx, e.media, op.PrincipalID, link0.Media)
		if resErr != nil {
			oe := opErrorFromErr(resErr)
			links[0].Phase = domain.FAILED
			links[0].Error = &oe
			resultOp, finalErr = e.failChainOp(ctx, op, domain.APPROVED, links, oe, resErr, encodeJSON(links))
			return nil
		}

		parentID, childIDs, createOE, createErr := e.createAndPrepareParentContainer(ctx, acct.MetaUserID, token, link0, resolved0, domain.KindChain, op.AccountID)
		if createErr != nil {
			links[0].Phase = domain.FAILED
			links[0].Error = &createOE
			resultOp, finalErr = e.failChainOp(ctx, op, domain.APPROVED, links, createOE, createErr, encodeJSON(links))
			return nil
		}

		links[0].ContainerID = parentID
		links[0].ChildIDs = childIDs
		links[0].Phase = domain.CONTAINER_CREATED
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.APPROVED, domain.CONTAINER_CREATED,
			store.OpPatch{ContainerIDsJSON: encodeJSON(links)},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		if pollOE, pollErr := pollContainerUntilReady(ctx, e.api, e.clk, token, parentID, e.pollInitial, e.pollMax, e.pollBudget, e.guard, op.AccountID, domain.KindChain); pollErr != nil {
			links[0].Phase = domain.FAILED
			links[0].Error = &pollOE
			resultOp, finalErr = e.failChainOp(ctx, op, domain.CONTAINER_CREATED, links, pollOE, pollErr, encodeJSON(links))
			return nil
		}

		links[0].Phase = domain.CONTAINER_READY
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_CREATED, domain.CONTAINER_READY,
			store.OpPatch{ContainerIDsJSON: encodeJSON(links)},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		// Invariant I3: persist PUBLISHING before calling Publish for link 0.
		links[0].Phase = domain.PUBLISHING
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_READY, domain.PUBLISHING,
			store.OpPatch{ContainerIDsJSON: encodeJSON(links)},
			ops.EventDetail{ContainerID: parentID},
		); err != nil {
			return err
		}

		pubCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
		mediaID, pubErr := e.api.Publish(pubCtx, token, acct.MetaUserID, parentID)
		cancel()

		if pubErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindChain, pubErr)
			if isUnknownOutcome(pubErr, pubCtx) {
				oe := outcomeUnknownOpError(pubErr.Error())
				links[0].Phase = domain.OUTCOME_UNKNOWN
				links[0].Error = &oe
				if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
					domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
					store.OpPatch{ContainerIDsJSON: encodeJSON(links), ErrorJSON: encodeOpError(oe)},
					ops.EventDetail{ContainerID: parentID, ErrorCode: oe.Code},
				); err != nil {
					return err
				}
				reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
				if getErr != nil {
					return getErr
				}
				resultOp = reloaded
				finalErr = nil
				return nil
			}
			oe := opErrorFromErr(pubErr)
			links[0].Phase = domain.FAILED
			links[0].Error = &oe
			resultOp, finalErr = e.failChainOp(persistCtx, op, domain.PUBLISHING, links, oe, pubErr, encodeJSON(links))
			return nil
		}

		links[0].MediaID = mediaID
		links[0].Permalink = fetchPermalinkBestEffort(ctx, e.api, token, mediaID)
		links[0].Phase = domain.PUBLISHED
		commitChainLinkQuota(ctx, e.db, e.quota, op.ID, 0)
		_ = updateContainerIDsInPlace(ctx, e.db, e.clk, op.ID, domain.PUBLISHING, encodeJSON(links))

		// Publish links 1..N-1 sequentially while op remains in PUBLISHING.
		endPhase, endOE, endErr := publishRemainingChainLinks(
			ctx, e.db, e.api, e.clk, e.media, e.quota, e.guard,
			op, domain.PUBLISHING, acct.MetaUserID, token, intent.Links, links, 1,
			e.pollInitial, e.pollMax, e.pollBudget, e.publishTimeout,
		)
		persistCtx := context.WithoutCancel(ctx)
		switch endPhase {
		case domain.PUBLISHED:
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.PUBLISHED,
				store.OpPatch{
					ContainerIDsJSON: encodeJSON(links),
					MediaID:          links[0].MediaID,
					Permalink:        links[0].Permalink,
				},
				ops.EventDetail{MediaID: links[0].MediaID},
			); err != nil {
				return err
			}
			applyQuotaPhase(persistCtx, e.quota, op.ID, domain.PUBLISHED)
			markStagedPublished(persistCtx, e.media, e.clk, collectChainStagedIDs(intent.Links))
			reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
			if getErr != nil {
				return getErr
			}
			resultOp = reloaded
			finalErr = nil
			return nil
		case domain.OUTCOME_UNKNOWN:
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
				store.OpPatch{
					ContainerIDsJSON: encodeJSON(links),
					MediaID:          links[0].MediaID,
					Permalink:        links[0].Permalink,
					ErrorJSON:        encodeOpError(endOE),
				},
				ops.EventDetail{ErrorCode: endOE.Code},
			); err != nil {
				return err
			}
			reloaded, getErr := e.db.Operations().Get(persistCtx, op.ID)
			if getErr != nil {
				return getErr
			}
			resultOp = reloaded
			finalErr = nil
			return nil
		case domain.FAILED:
			resultOp, finalErr = e.failChainOp(persistCtx, op, domain.PUBLISHING, links, endOE, endErr, encodeJSON(links))
			return nil
		case domain.PREPARED,
			domain.APPROVED,
			domain.SCHEDULED,
			domain.CONTAINER_CREATED,
			domain.CONTAINER_READY,
			domain.PUBLISHING,
			domain.CANCELLED,
			domain.EXPIRED,
			domain.MISSED:
			return errs.New(errs.CodeInternal, fmt.Sprintf("unexpected chain end phase %s", endPhase))
		default:
			return errs.New(errs.CodeInternal, fmt.Sprintf("unexpected chain end phase %s", endPhase))
		}
	})
	if useErr != nil {
		return e.failChainOp(context.WithoutCancel(ctx), op, domain.APPROVED, links, opErrorFromErr(useErr), useErr, encodeJSON(links))
	}
	return resultOp, finalErr
}

// publishRemainingChainLinks sequentially publishes intentLinks[startIdx..N-1], each replying
// to the previous link's published MediaID. It mutates links in place and persists container_ids_json
// before every Publish call (I3).
func publishRemainingChainLinks(
	ctx context.Context,
	db *store.DB,
	api threads.ThreadsAPI,
	clk clock.Clock,
	resolver MediaResolver,
	q QuotaApplier,
	guard UpstreamObserver,
	op domain.Operation,
	currentOpPhase domain.Phase,
	metaUserID, token string,
	intentLinks []domain.PostIntent,
	links []ChainLinkState,
	startIdx int,
	pollInitial, pollMax, pollBudget, publishTimeout time.Duration,
) (domain.Phase, OpError, error) {
	for i := startIdx; i < len(intentLinks); i++ {
		linkIntent := intentLinks[i]
		if i > 0 && links[i-1].MediaID != "" {
			linkIntent.ReplyTo = links[i-1].MediaID
		}

		resolvedMedia, _, resErr := resolveMediaRefs(ctx, resolver, op.PrincipalID, linkIntent.Media)
		if resErr != nil {
			oe := opErrorFromErr(resErr)
			links[i].Phase = domain.FAILED
			links[i].Error = &oe
			return domain.FAILED, oe, resErr
		}

		parentID, childIDs, createOE, createErr := createAndPrepareParentContainer(
			ctx, api, clk, guard, metaUserID, token, linkIntent, resolvedMedia,
			domain.KindChain, op.AccountID, pollInitial, pollMax, pollBudget,
		)
		if createErr != nil {
			links[i].Phase = domain.FAILED
			links[i].Error = &createOE
			return domain.FAILED, createOE, createErr
		}

		links[i].ContainerID = parentID
		links[i].ChildIDs = childIDs
		links[i].Phase = domain.CONTAINER_CREATED
		_ = updateContainerIDsInPlace(ctx, db, clk, op.ID, currentOpPhase, encodeJSON(links))

		if pollOE, pollErr := pollContainerUntilReady(ctx, api, clk, token, parentID, pollInitial, pollMax, pollBudget, guard, op.AccountID, domain.KindChain); pollErr != nil {
			links[i].Phase = domain.FAILED
			links[i].Error = &pollOE
			return domain.FAILED, pollOE, pollErr
		}

		links[i].Phase = domain.PUBLISHING
		_ = updateContainerIDsInPlace(ctx, db, clk, op.ID, currentOpPhase, encodeJSON(links))

		pubCtx, cancel := withClockTimeout(ctx, clk, publishTimeout)
		mediaID, pubErr := api.Publish(pubCtx, token, metaUserID, parentID)
		cancel()

		if pubErr != nil {
			persistCtx := context.WithoutCancel(ctx)
			observeUpstreamError(persistCtx, guard, op.AccountID, domain.KindChain, pubErr)
			if isUnknownOutcome(pubErr, pubCtx) {
				oe := outcomeUnknownOpError(pubErr.Error())
				links[i].Phase = domain.OUTCOME_UNKNOWN
				links[i].Error = &oe
				return domain.OUTCOME_UNKNOWN, oe, nil
			}
			oe := opErrorFromErr(pubErr)
			links[i].Phase = domain.FAILED
			links[i].Error = &oe
			return domain.FAILED, oe, pubErr
		}

		links[i].MediaID = mediaID
		links[i].Permalink = fetchPermalinkBestEffort(ctx, api, token, mediaID)
		links[i].Phase = domain.PUBLISHED
		commitChainLinkQuota(ctx, db, q, op.ID, i)
		_ = updateContainerIDsInPlace(ctx, db, clk, op.ID, currentOpPhase, encodeJSON(links))
	}
	return domain.PUBLISHED, OpError{}, nil
}

func (e *Executor) createAndPrepareParentContainer(
	ctx context.Context,
	metaUserID, token string,
	intent domain.PostIntent,
	resolvedMedia []domain.MediaRef,
	kind domain.Kind,
	accountID string,
) (parentID string, childIDs []string, oe OpError, err error) {
	return createAndPrepareParentContainer(
		ctx, e.api, e.clk, e.guard, metaUserID, token, intent, resolvedMedia,
		kind, accountID, e.pollInitial, e.pollMax, e.pollBudget,
	)
}

func createAndPrepareParentContainer(
	ctx context.Context,
	api threads.ThreadsAPI,
	clk clock.Clock,
	guard UpstreamObserver,
	metaUserID, token string,
	intent domain.PostIntent,
	resolvedMedia []domain.MediaRef,
	kind domain.Kind,
	accountID string,
	pollInitial, pollMax, pollBudget time.Duration,
) (parentID string, childIDs []string, oe OpError, err error) {
	if len(resolvedMedia) >= 2 || intent.MediaKind == domain.MediaKindCarousel {
		// Carousel: create all children first, poll every child to FINISHED, then create parent (FR-041 AC1).
		childIDs = make([]string, 0, len(resolvedMedia))
		for _, m := range resolvedMedia {
			childReq := buildChildContainerRequest(m, intent.SpoilerMedia)
			cid, cErr := api.CreateContainer(ctx, token, metaUserID, childReq)
			if cErr != nil {
				observeUpstreamError(ctx, guard, accountID, kind, cErr)
				return "", childIDs, opErrorFromErr(cErr), cErr
			}
			childIDs = append(childIDs, cid)
		}
		for _, cid := range childIDs {
			if pollOE, pollErr := pollContainerUntilReady(ctx, api, clk, token, cid, pollInitial, pollMax, pollBudget, guard, accountID, kind); pollErr != nil {
				return "", childIDs, pollOE, pollErr
			}
		}
		parentReq := buildParentContainerRequest(intent, resolvedMedia, childIDs)
		parentID, err = api.CreateContainer(ctx, token, metaUserID, parentReq)
		if err != nil {
			observeUpstreamError(ctx, guard, accountID, kind, err)
			return "", childIDs, opErrorFromErr(err), err
		}
		return parentID, childIDs, OpError{}, nil
	}

	req := buildParentContainerRequest(intent, resolvedMedia, nil)
	parentID, err = api.CreateContainer(ctx, token, metaUserID, req)
	if err != nil {
		observeUpstreamError(ctx, guard, accountID, kind, err)
		return "", nil, opErrorFromErr(err), err
	}
	return parentID, nil, OpError{}, nil
}

func pollContainerUntilReady(
	ctx context.Context,
	api threads.ThreadsAPI,
	clk clock.Clock,
	token, containerID string,
	pollInitial, pollMax, pollBudget time.Duration,
	guard UpstreamObserver,
	accountID string,
	kind domain.Kind,
) (OpError, error) {
	deadline := clk.Now().Add(pollBudget)
	backoff := pollInitial
	var step float64

	for {
		step++
		st, err := api.ContainerStatus(ctx, token, containerID)
		if err != nil {
			observeUpstreamError(ctx, guard, accountID, kind, err)
			if e, ok := errs.As(err); ok && e.Retryable {
				now := clk.Now()
				if !now.Before(deadline) {
					return containerTimeoutOpError(containerID)
				}
				ReportProgress(ctx, step, 0, fmt.Sprintf("threads container %s poll retry", containerID))
				wait := backoff
				if now.Add(wait).After(deadline) {
					wait = deadline.Sub(now)
				}
				if sleepErr := clk.Sleep(ctx, wait); sleepErr != nil {
					return opErrorFromErr(sleepErr), sleepErr
				}
				backoff = min(backoff*2, pollMax)
				continue
			}
			return opErrorFromErr(err), err
		}

		ReportProgress(ctx, step, 0, fmt.Sprintf("threads container %s status: %s", containerID, st.Status))
		switch strings.ToUpper(strings.TrimSpace(st.Status)) {
		case "FINISHED", "PUBLISHED":
			return OpError{}, nil
		case "ERROR", "EXPIRED":
			return containerFailedOpError(st.Status, st.ErrorMessage)
		default:
			// IN_PROGRESS or other non-terminal state.
			now := clk.Now()
			if !now.Before(deadline) {
				return containerTimeoutOpError(containerID)
			}
			wait := backoff
			if now.Add(wait).After(deadline) {
				wait = deadline.Sub(now)
			}
			if sleepErr := clk.Sleep(ctx, wait); sleepErr != nil {
				return opErrorFromErr(sleepErr), sleepErr
			}
			backoff = min(backoff*2, pollMax)
		}
	}
}

func (e *Executor) failOp(
	ctx context.Context,
	op domain.Operation,
	from domain.Phase,
	oe OpError,
	cause error,
	containerIDsJSON string,
) (domain.Operation, error) {
	patch := store.OpPatch{
		ContainerIDsJSON: containerIDsJSON,
		ErrorJSON:        encodeOpError(oe),
	}
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		from, domain.FAILED, patch,
		ops.EventDetail{ErrorCode: oe.Code},
	); err != nil {
		return domain.Operation{}, err
	}
	applyQuotaPhase(ctx, e.quota, op.ID, domain.FAILED)
	reloaded, err := e.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, err
	}
	return reloaded, cause
}

func (e *Executor) failChainOp(
	ctx context.Context,
	op domain.Operation,
	from domain.Phase,
	links []ChainLinkState,
	oe OpError,
	cause error,
	linksJSON string,
) (domain.Operation, error) {
	patch := store.OpPatch{
		ContainerIDsJSON: linksJSON,
		ErrorJSON:        encodeOpError(oe),
	}
	if len(links) > 0 && links[0].MediaID != "" {
		patch.MediaID = links[0].MediaID
		patch.Permalink = links[0].Permalink
	}
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		from, domain.FAILED, patch,
		ops.EventDetail{ErrorCode: oe.Code},
	); err != nil {
		return domain.Operation{}, err
	}
	releaseChainUnpublishedQuota(ctx, e.quota, op.ID, links)
	reloaded, err := e.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, err
	}
	return reloaded, cause
}

func resolveMediaRefs(ctx context.Context, resolver MediaResolver, principalID string, refs []domain.MediaRef) ([]domain.MediaRef, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	resolved := make([]domain.MediaRef, len(refs))
	var stagedIDs []string
	for i, ref := range refs {
		cp := ref
		if strings.TrimSpace(ref.StagedID) != "" {
			if resolver == nil {
				return nil, nil, errs.New(errs.CodeInternal, "staged media resolver is not configured")
			}
			sm, err := resolver.Get(ctx, principalID, strings.TrimSpace(ref.StagedID))
			if err != nil {
				return nil, nil, err
			}
			if sm.State == media.StateReleased || strings.TrimSpace(sm.URL) == "" {
				return nil, nil, errs.New(errs.CodeMediaUnreachable, "staged media has already been released")
			}
			cp.URL = sm.URL
			if cp.Kind == "" {
				cp.Kind = mediaKindFromContentType(sm.ContentType)
			}
			stagedIDs = append(stagedIDs, sm.ID)
		}
		resolved[i] = cp
	}
	return resolved, stagedIDs, nil
}

func mediaKindFromContentType(ct string) domain.MediaKind {
	lower := strings.ToLower(ct)
	if strings.HasPrefix(lower, "video/") {
		return domain.MediaKindVideo
	}
	return domain.MediaKindImage
}

func buildChildContainerRequest(ref domain.MediaRef, spoilerMedia bool) threads.CreateContainerRequest {
	req := threads.CreateContainerRequest{
		IsCarouselItem: true,
		AltText:        ref.AltText,
		SpoilerMedia:   spoilerMedia,
	}
	switch ref.Kind {
	case domain.MediaKindVideo:
		req.MediaType = "VIDEO"
		req.VideoURL = ref.URL
	case domain.MediaKindImage, domain.MediaKindText, domain.MediaKindCarousel:
		req.MediaType = "IMAGE"
		req.ImageURL = ref.URL
	default:
		req.MediaType = "IMAGE"
		req.ImageURL = ref.URL
	}
	return req
}

func buildParentContainerRequest(intent domain.PostIntent, resolvedMedia []domain.MediaRef, childIDs []string) threads.CreateContainerRequest {
	req := threads.CreateContainerRequest{
		Text:                     intent.Text,
		AltText:                  intent.AltText,
		ReplyToID:                intent.ReplyTo,
		QuotePostID:              intent.QuotePostID,
		LinkAttachment:           intent.LinkAttachment,
		ReplyControl:             string(intent.ReplyControl),
		TopicTag:                 intent.TopicTag,
		Ghost:                    intent.Ghost,
		SpoilerMedia:             intent.SpoilerMedia,
		TextSpoilers:             intent.TextSpoilers,
		TextAttachment:           intent.TextAttachment,
		IsMadeWithAI:             intent.IsMadeWithAI,
		LocationID:               intent.LocationID,
		EnableReplyApprovals:     intent.EnableReplyApprovals,
		CrossreshareToIG:         intent.CrossreshareToIG,
		CrossreshareToIGDarkMode: intent.CrossreshareToIGDarkMode,
		AllowlistedCountryCodes:  intent.AllowlistedCountryCodes,
	}
	if intent.Poll != nil && len(intent.Poll.Options) >= 2 {
		pa := &threads.PollAttachment{
			OptionA: intent.Poll.Options[0],
			OptionB: intent.Poll.Options[1],
		}
		if len(intent.Poll.Options) > 2 {
			pa.OptionC = intent.Poll.Options[2]
		}
		if len(intent.Poll.Options) > 3 {
			pa.OptionD = intent.Poll.Options[3]
		}
		req.PollAttachment = pa
	} else {
		req.Poll = intent.Poll
	}
	if intent.GIF != nil {
		req.GIFAttachment = &threads.GIFAttachment{
			GIFID:    intent.GIF.ID,
			Provider: intent.GIF.Provider,
		}
	}

	switch {
	case len(childIDs) > 0:
		req.MediaType = "CAROUSEL"
		req.Children = childIDs
	case len(resolvedMedia) == 1:
		m := resolvedMedia[0]
		if m.AltText != "" {
			req.AltText = m.AltText
		}
		kind := m.Kind
		if kind == "" {
			kind = intent.MediaKind
		}
		switch kind {
		case domain.MediaKindVideo:
			req.MediaType = "VIDEO"
			req.VideoURL = m.URL
		case domain.MediaKindImage, domain.MediaKindText, domain.MediaKindCarousel:
			req.MediaType = "IMAGE"
			req.ImageURL = m.URL
		default:
			req.MediaType = "IMAGE"
			req.ImageURL = m.URL
		}
	default:
		req.MediaType = "TEXT"
	}
	return req
}

func replyToPostIntent(r domain.ReplyIntent) domain.PostIntent {
	return domain.PostIntent{
		Text:                 r.Text,
		Media:                r.Media,
		MediaKind:            r.MediaKind,
		LinkAttachment:       r.LinkAttachment,
		ReplyTo:              r.ReplyTo,
		AltText:              r.AltText,
		ReplyControl:         r.ReplyControl,
		TopicTag:             r.TopicTag,
		Poll:                 r.Poll,
		GIF:                  r.GIF,
		SpoilerMedia:         r.SpoilerMedia,
		TextSpoilers:         r.TextSpoilers,
		TextAttachment:       r.TextAttachment,
		IsMadeWithAI:         r.IsMadeWithAI,
		LocationID:           r.LocationID,
		EnableReplyApprovals: r.EnableReplyApprovals,
		Account:              r.Account,
		DryRun:               r.DryRun,
	}
}

func fetchPermalinkBestEffort(ctx context.Context, api threads.ThreadsAPI, token, mediaID string) string {
	p, _ := fetchPermalinkWithWarning(ctx, api, token, mediaID)
	return p
}

func fetchPermalinkWithWarning(ctx context.Context, api threads.ThreadsAPI, token, mediaID string) (string, string) {
	if mediaID == "" {
		return "", ""
	}
	post, err := api.GetPost(ctx, token, mediaID, []string{"id", "permalink"})
	if err != nil {
		slog.WarnContext(ctx, "post-publish permalink lookup failed; continuing as PUBLISHED",
			slog.String("media_id", mediaID),
			slog.String("warning", "permalink_fetch_failed"),
		)
		return "", "permalink_fetch_failed"
	}
	return post.Permalink, ""
}
