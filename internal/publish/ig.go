package publish

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultIGPollInitial is the initial Instagram image/carousel container poll interval (STORY-16-06).
	DefaultIGPollInitial = 2 * time.Second
	// DefaultIGPollMax is the maximum Instagram image/carousel container poll backoff (STORY-16-06).
	DefaultIGPollMax = 30 * time.Second
	// DefaultIGPollBudget is the virtual-time polling budget for Instagram images/carousels (STORY-16-06).
	DefaultIGPollBudget = 5 * time.Minute

	// DefaultIGVideoPollInitial is the initial Instagram video/reel/story poll interval (STORY-16-07).
	DefaultIGVideoPollInitial = 5 * time.Second
	// DefaultIGVideoPollMax is the maximum Instagram video/reel/story poll backoff (STORY-16-07).
	DefaultIGVideoPollMax = 60 * time.Second
	// DefaultIGVideoPollBudget is the virtual-time polling budget for Instagram video items (STORY-16-07).
	DefaultIGVideoPollBudget = 15 * time.Minute
)

type igExecutorConfig struct {
	remoteModeSet bool
	remoteMode    bool
	ruploadClient *instagram.RuploadClient
}

var (
	igExecConfigMu sync.RWMutex
	igExecConfigs  = map[*Executor]*igExecutorConfig{}
)

// WithRemoteMode configures whether the executor is running in remote mode (--mode=remote).
// When true, direct local video upload via rupload.facebook.com is strictly rejected with
// errs.InvalidArgument before any filesystem or Meta API call (NFR-29-2).
func (e *Executor) WithRemoteMode(remote bool) *Executor {
	if e == nil {
		return e
	}
	igExecConfigMu.Lock()
	defer igExecConfigMu.Unlock()
	cfg := igExecConfigs[e]
	if cfg == nil {
		cfg = &igExecutorConfig{}
		igExecConfigs[e] = cfg
	}
	cfg.remoteModeSet = true
	cfg.remoteMode = remote
	return e
}

// WithRuploadClient configures a custom instagram.RuploadClient (for example, pointing at
// an httptest.Server in tests) for direct local video uploads.
func (e *Executor) WithRuploadClient(rc *instagram.RuploadClient) *Executor {
	if e == nil {
		return e
	}
	igExecConfigMu.Lock()
	defer igExecConfigMu.Unlock()
	cfg := igExecConfigs[e]
	if cfg == nil {
		cfg = &igExecutorConfig{}
		igExecConfigs[e] = cfg
	}
	cfg.ruploadClient = rc
	return e
}

type localFilesPolicy interface {
	LocalFilesAllowed() bool
}

func (e *Executor) isRemoteMode() bool {
	if e == nil {
		return false
	}
	igExecConfigMu.RLock()
	cfg := igExecConfigs[e]
	if cfg != nil && cfg.remoteModeSet {
		remote := cfg.remoteMode
		igExecConfigMu.RUnlock()
		return remote
	}
	igExecConfigMu.RUnlock()
	if p, ok := e.media.(localFilesPolicy); ok {
		return !p.LocalFilesAllowed()
	}
	return false
}

func (e *Executor) ruploadClient() *instagram.RuploadClient {
	if e == nil {
		return nil
	}
	igExecConfigMu.RLock()
	defer igExecConfigMu.RUnlock()
	if cfg := igExecConfigs[e]; cfg != nil {
		return cfg.ruploadClient
	}
	return nil
}

type resolvedIGMedia struct {
	ref       domain.MediaRef
	localPath string
}

func isLocalMediaRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return false
	}
	return strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../")
}

func resolveIGMediaRefs(
	ctx context.Context,
	resolver MediaResolver,
	remoteMode bool,
	principalID string,
	refs []domain.MediaRef,
) ([]resolvedIGMedia, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	resolved := make([]resolvedIGMedia, len(refs))
	var stagedIDs []string
	for i, ref := range refs {
		cp := ref
		var localPath string
		if strings.TrimSpace(ref.StagedID) != "" {
			if resolver == nil {
				return nil, nil, errs.New(errs.CodeInternal, "staged media resolver is not configured")
			}
			sm, err := resolver.Get(ctx, principalID, strings.TrimSpace(ref.StagedID))
			if err != nil {
				return nil, nil, err
			}
			if sm.State == media.StateReleased {
				return nil, nil, errs.New(errs.CodeMediaUnreachable, "staged media has already been released")
			}
			if strings.TrimSpace(sm.URL) != "" {
				cp.URL = sm.URL
			} else if strings.TrimSpace(sm.LocalPath) != "" {
				if remoteMode {
					return nil, nil, errs.InvalidArgument("path", "local video upload is not allowed in remote mode")
				}
				localPath = strings.TrimSpace(sm.LocalPath)
			} else {
				return nil, nil, errs.New(errs.CodeMediaUnreachable, "staged media has already been released")
			}
			if cp.Kind == "" {
				cp.Kind = mediaKindFromContentType(sm.ContentType)
			}
			stagedIDs = append(stagedIDs, sm.ID)
		} else if isLocalMediaRef(ref.URL) {
			// CRITICAL (NFR-29-2): reject local file paths immediately in remote mode
			// before any filesystem access or Meta API call.
			if remoteMode {
				return nil, nil, errs.InvalidArgument("path", "local video upload is not allowed in remote mode")
			}
			localPath = strings.TrimSpace(ref.URL)
			cp.URL = ""
		}
		resolved[i] = resolvedIGMedia{ref: cp, localPath: localPath}
	}
	return resolved, stagedIDs, nil
}

// igContainerRecord is JSON-compatible with ContainerRecord while also tracking
// whether the reconciler has already used its single allowed re-publish on FINISHED,
// plus optional post-publish atomic first_comment metadata (STORY-30-03).
type igContainerRecord struct {
	ContainerID          string   `json:"container_id"`
	ChildIDs             []string `json:"child_ids,omitempty"`
	ReconcileRepublished bool     `json:"reconcile_republished,omitempty"`
	FirstCommentID       string   `json:"first_comment_id,omitempty"`
	FirstCommentError    string   `json:"first_comment_error,omitempty"`
}

// IGPublishResult holds optional post-publish metadata persisted inside
// op.ContainerIDsJSON for an ig_publish operation (STORY-30-03).
type IGPublishResult struct {
	ContainerID       string   `json:"container_id,omitempty"`
	ChildIDs          []string `json:"child_ids,omitempty"`
	FirstCommentID    string   `json:"first_comment_id,omitempty"`
	FirstCommentError string   `json:"first_comment_error,omitempty"`
}

// ParseIGPublishResult decodes IGPublishResult from op.ContainerIDsJSON.
func ParseIGPublishResult(op domain.Operation) (IGPublishResult, bool) {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return IGPublishResult{}, false
	}
	var res IGPublishResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return IGPublishResult{}, false
	}
	return res, true
}

type igCommentCreator interface {
	CreateComment(ctx context.Context, mediaID, text string) (string, error)
}

func parseIGContainerRecord(op domain.Operation) (igContainerRecord, error) {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return igContainerRecord{}, nil
	}
	var rec igContainerRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return igContainerRecord{}, fmt.Errorf("publish: decode ig container record for %s: %w", op.ID, err)
	}
	return rec, nil
}

func resolveIGPublisher(
	ctx context.Context,
	factory func(ctx context.Context, accountID string) (instagram.Client, error),
	accts *accounts.Registry,
	accountID string,
) (instagram.Publisher, instagram.Client, error) {
	var (
		client instagram.Client
		err    error
	)
	switch {
	case factory != nil:
		client, err = factory(ctx, accountID)
	case accts != nil:
		client, _, err = accts.IGClient(ctx, domain.AccountID(accountID))
	default:
		return nil, nil, errs.New(errs.CodeInternal, "instagram publisher is not configured")
	}
	if err != nil {
		return nil, nil, err
	}
	pub, ok := client.(instagram.Publisher)
	if !ok {
		return nil, nil, errs.New(errs.CodeInternal, "instagram client does not implement instagram.Publisher")
	}
	return pub, client, nil
}

func igPollPolicy(intent domain.IGPostIntent, overrideBudget time.Duration) (initial, maxBackoff, budget time.Duration) {
	hasVideo := intent.IGKind == domain.IGKindVideo || intent.IGKind == domain.IGKindReel
	if !hasVideo {
		for _, item := range intent.Items {
			if item.Kind == domain.MediaKindVideo {
				hasVideo = true
				break
			}
		}
	}
	if hasVideo {
		initial, maxBackoff, budget = DefaultIGVideoPollInitial, DefaultIGVideoPollMax, DefaultIGVideoPollBudget
	} else {
		initial, maxBackoff, budget = DefaultIGPollInitial, DefaultIGPollMax, DefaultIGPollBudget
	}
	if overrideBudget > 0 {
		budget = overrideBudget
	}
	return initial, maxBackoff, budget
}

func (e *Executor) checkIGPublishScope(ctx context.Context, op domain.Operation) error {
	if e.accounts == nil {
		return nil
	}
	acct, err := e.accounts.Get(ctx, op.PrincipalID, op.AccountID)
	if err != nil {
		return err
	}
	prof, ok := instagram.ProfileFor(domain.AuthProfile(acct.AuthProfile))
	if !ok {
		return nil
	}
	reqScopes := prof.ToolScopes["ig_publish"]
	if len(reqScopes) == 0 || len(acct.Scopes) == 0 {
		return nil
	}
	for _, req := range reqScopes {
		if !slices.Contains(acct.Scopes, req) {
			return missingScopeError(req)
		}
	}
	return nil
}

func (e *Executor) executeIGPublish(ctx context.Context, op domain.Operation, intent domain.IGPostIntent) (domain.Operation, error) {
	if err := e.checkIGPublishScope(ctx, op); err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	resolvedMedia, stagedIDs, resErr := resolveIGMediaRefs(ctx, e.media, e.isRemoteMode(), op.PrincipalID, intent.Items)
	if resErr != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(resErr), resErr, "")
	}
	var resolvedCover *domain.MediaRef
	if intent.Cover != nil {
		covers, coverStagedIDs, coverErr := resolveMediaRefs(ctx, e.media, op.PrincipalID, []domain.MediaRef{*intent.Cover})
		if coverErr != nil {
			return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(coverErr), coverErr, "")
		}
		if len(covers) > 0 {
			resolvedCover = &covers[0]
		}
		stagedIDs = append(stagedIDs, coverStagedIDs...)
	}

	pub, client, err := resolveIGPublisher(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.APPROVED, opErrorFromErr(err), err, "")
	}

	pollInitial, pollMax, pollBudget := igPollPolicy(intent, e.igPollBudgetOverride)

	parentID, childIDs, createOE, createErr := e.createIGParentContainer(
		ctx, pub, intent, resolvedMedia, resolvedCover, op.AccountID, pollInitial, pollMax, pollBudget,
	)
	if createErr != nil {
		recJSON := ""
		if len(childIDs) > 0 {
			recJSON = encodeJSON(igContainerRecord{ChildIDs: childIDs})
		}
		return e.failOp(ctx, op, domain.APPROVED, createOE, createErr, recJSON)
	}

	recJSON := encodeJSON(igContainerRecord{ContainerID: parentID, ChildIDs: childIDs})
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.APPROVED, domain.CONTAINER_CREATED,
		store.OpPatch{ContainerIDsJSON: recJSON},
		ops.EventDetail{ContainerID: parentID},
	); err != nil {
		return domain.Operation{}, err
	}

	if pollOE, pollErr := pollIGContainerUntilReady(
		ctx, pub, e.clk, parentID, nil, pollInitial, pollMax, pollBudget, e.guard, op.AccountID,
	); pollErr != nil {
		return e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, recJSON)
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.CONTAINER_CREATED, domain.CONTAINER_READY,
		store.OpPatch{},
		ops.EventDetail{ContainerID: parentID},
	); err != nil {
		return domain.Operation{}, err
	}

	return e.publishIGContainer(ctx, pub, client, op, parentID, stagedIDs, intent.FirstComment)
}

// PrecreateIGContainer executes Phase 1 of 3-phase scheduled publishing (STORY-29-04):
// transitions SCHEDULED -> CONTAINER_CREATED, creates and polls container(s) until FINISHED,
// persists container_ids_json, and transitions CONTAINER_CREATED -> CONTAINER_READY without
// calling media_publish.
func (e *Executor) PrecreateIGContainer(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}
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
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}
	if op.Phase != domain.SCHEDULED {
		return domain.Operation{}, errs.New(
			errs.CodeConflict,
			fmt.Sprintf("operation %s is in phase %s and cannot be pre-created", op.ID, op.Phase),
			errs.WithDetails{"phase": string(op.Phase)},
		)
	}
	if domain.Kind(op.Kind) != domain.KindIGPublish {
		return domain.Operation{}, errs.InvalidArgument("kind", "container pre-creation is only supported for ig_publish")
	}

	rawIntent, err := decodeIntent(domain.KindIGPublish, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}
	intent, ok := rawIntent.(domain.IGPostIntent)
	if !ok {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish: unexpected intent type for ig_publish")
	}
	computedDigest, err := domain.PayloadDigest(intent)
	if err != nil || computedDigest != op.PayloadDigest {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "operation intent digest mismatch")
	}

	failBeforeContainer := func(oe OpError, cause error, recJSON string) (domain.Operation, error) {
		// FSM path for failure before CONTAINER_CREATED: SCHEDULED -> APPROVED -> FAILED.
		_ = transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.SCHEDULED, domain.APPROVED,
			store.OpPatch{},
			ops.EventDetail{Channel: string(confirm.ChannelScheduled)},
		)
		return e.failOp(ctx, op, domain.APPROVED, oe, cause, recJSON)
	}

	if err := e.checkIGPublishScope(ctx, op); err != nil {
		return failBeforeContainer(opErrorFromErr(err), err, "")
	}

	resolvedMedia, _, resErr := resolveIGMediaRefs(ctx, e.media, e.isRemoteMode(), op.PrincipalID, intent.Items)
	if resErr != nil {
		return failBeforeContainer(opErrorFromErr(resErr), resErr, "")
	}
	var resolvedCover *domain.MediaRef
	if intent.Cover != nil {
		covers, _, coverErr := resolveMediaRefs(ctx, e.media, op.PrincipalID, []domain.MediaRef{*intent.Cover})
		if coverErr != nil {
			return failBeforeContainer(opErrorFromErr(coverErr), coverErr, "")
		}
		if len(covers) > 0 {
			resolvedCover = &covers[0]
		}
	}

	pub, _, err := resolveIGPublisher(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return failBeforeContainer(opErrorFromErr(err), err, "")
	}

	pollInitial, pollMax, pollBudget := igPollPolicy(intent, e.igPollBudgetOverride)
	parentID, childIDs, createOE, createErr := e.createIGParentContainer(
		ctx, pub, intent, resolvedMedia, resolvedCover, op.AccountID, pollInitial, pollMax, pollBudget,
	)
	if createErr != nil {
		recJSON := ""
		if len(childIDs) > 0 {
			recJSON = encodeJSON(igContainerRecord{ChildIDs: childIDs})
		}
		return failBeforeContainer(createOE, createErr, recJSON)
	}

	recJSON := encodeJSON(igContainerRecord{ContainerID: parentID, ChildIDs: childIDs})
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.SCHEDULED, domain.CONTAINER_CREATED,
		store.OpPatch{ContainerIDsJSON: recJSON},
		ops.EventDetail{ContainerID: parentID, Channel: string(confirm.ChannelScheduled)},
	); err != nil {
		return domain.Operation{}, err
	}

	if pollOE, pollErr := pollIGContainerUntilReady(
		ctx, pub, e.clk, parentID, nil, pollInitial, pollMax, pollBudget, e.guard, op.AccountID,
	); pollErr != nil {
		return e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, recJSON)
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.CONTAINER_CREATED, domain.CONTAINER_READY,
		store.OpPatch{},
		ops.EventDetail{ContainerID: parentID},
	); err != nil {
		return domain.Operation{}, err
	}

	return e.db.Operations().Get(ctx, op.ID)
}

// FinishPrecreateIGContainer completes polling for a pre-created IG operation that
// crashed in CONTAINER_CREATED before its schedule_at, transitioning it to CONTAINER_READY
// without publishing early.
func (e *Executor) FinishPrecreateIGContainer(ctx context.Context, approval confirm.Approval) (domain.Operation, error) {
	if e == nil || e.db == nil || e.clk == nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish executor is not initialized")
	}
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
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return domain.Operation{}, errs.New(errs.CodeConfirmationMismatch, "approval does not match operation digest or principal")
	}
	if op.Phase != domain.CONTAINER_CREATED {
		return op, nil
	}

	rawIntent, err := decodeIntent(domain.KindIGPublish, op.IntentJSON)
	if err != nil {
		return domain.Operation{}, errs.New(errs.CodeInternal, fmt.Sprintf("publish: %v", err))
	}
	intent, ok := rawIntent.(domain.IGPostIntent)
	if !ok {
		return domain.Operation{}, errs.New(errs.CodeInternal, "publish: unexpected intent type for ig_publish")
	}

	rec, err := parseIGContainerRecord(op)
	if err != nil || strings.TrimSpace(rec.ContainerID) == "" {
		oe := OpError{
			Code:    string(errs.CodeInternal),
			Kind:    string(errs.CodeInternal),
			Message: "missing persisted container_id when finishing IG pre-creation",
		}
		return e.failOp(ctx, op, domain.CONTAINER_CREATED, oe, errs.New(errs.CodeInternal, oe.Message), op.ContainerIDsJSON)
	}

	pub, _, err := resolveIGPublisher(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, domain.CONTAINER_CREATED, opErrorFromErr(err), err, op.ContainerIDsJSON)
	}

	pollInitial, pollMax, pollBudget := igPollPolicy(intent, e.igPollBudgetOverride)
	if pollOE, pollErr := pollIGContainerUntilReady(
		ctx, pub, e.clk, rec.ContainerID, nil, pollInitial, pollMax, pollBudget, e.guard, op.AccountID,
	); pollErr != nil {
		return e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, op.ContainerIDsJSON)
	}

	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.CONTAINER_CREATED, domain.CONTAINER_READY,
		store.OpPatch{},
		ops.EventDetail{ContainerID: rec.ContainerID},
	); err != nil {
		return domain.Operation{}, err
	}

	return e.db.Operations().Get(ctx, op.ID)
}

func (e *Executor) resumeIGFromContainer(
	ctx context.Context,
	op domain.Operation,
	intent domain.IGPostIntent,
	alreadyReady bool,
) (domain.Operation, error) {
	rec, err := parseIGContainerRecord(op)
	if err != nil || strings.TrimSpace(rec.ContainerID) == "" {
		oe := OpError{
			Code:    string(errs.CodeInternal),
			Kind:    string(errs.CodeInternal),
			Message: "missing persisted container_id when resuming IG operation",
		}
		return e.failOp(ctx, op, op.Phase, oe, errs.New(errs.CodeInternal, oe.Message), op.ContainerIDsJSON)
	}

	pub, client, err := resolveIGPublisher(ctx, e.igFactory, e.accounts, op.AccountID)
	if err != nil {
		return e.failOp(ctx, op, op.Phase, opErrorFromErr(err), err, op.ContainerIDsJSON)
	}

	pollInitial, pollMax, pollBudget := igPollPolicy(intent, e.igPollBudgetOverride)
	if !alreadyReady {
		if pollOE, pollErr := pollIGContainerUntilReady(
			ctx, pub, e.clk, rec.ContainerID, nil, pollInitial, pollMax, pollBudget, e.guard, op.AccountID,
		); pollErr != nil {
			return e.failOp(ctx, op, domain.CONTAINER_CREATED, pollOE, pollErr, op.ContainerIDsJSON)
		}
		if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
			domain.CONTAINER_CREATED, domain.CONTAINER_READY,
			store.OpPatch{},
			ops.EventDetail{ContainerID: rec.ContainerID},
		); err != nil {
			return domain.Operation{}, err
		}
	}

	return e.publishIGContainer(ctx, pub, client, op, rec.ContainerID, collectIGStagedIDs(intent), intent.FirstComment)
}

func (e *Executor) publishIGContainer(
	ctx context.Context,
	pub instagram.Publisher,
	client instagram.Client,
	op domain.Operation,
	parentID string,
	stagedIDs []string,
	firstComment string,
) (domain.Operation, error) {
	// Invariant I3: persist PUBLISHING via CAS BEFORE calling instagram.Publisher.Publish.
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.CONTAINER_READY, domain.PUBLISHING,
		store.OpPatch{},
		ops.EventDetail{ContainerID: parentID},
	); err != nil {
		return domain.Operation{}, err
	}

	pubCtx, cancel := withClockTimeout(ctx, e.clk, e.publishTimeout)
	mediaID, pubErr := pub.Publish(pubCtx, parentID)
	cancel()

	if pubErr != nil {
		persistCtx := context.WithoutCancel(ctx)
		observeUpstreamError(persistCtx, e.guard, op.AccountID, domain.KindIGPublish, pubErr)

		if isUnknownOutcome(pubErr, pubCtx) {
			oe := outcomeUnknownOpError(pubErr.Error())
			if err := transitionAndRecord(persistCtx, e.db, e.clk, e.notifier, e.auditHook, op,
				domain.PUBLISHING, domain.OUTCOME_UNKNOWN,
				store.OpPatch{ErrorJSON: encodeOpError(oe)},
				ops.EventDetail{ContainerID: parentID, ErrorCode: oe.Code},
			); err != nil {
				return domain.Operation{}, err
			}
			return e.db.Operations().Get(persistCtx, op.ID)
		}

		return e.failOp(persistCtx, op, domain.PUBLISHING, opErrorFromErr(pubErr), pubErr, "")
	}

	permalink := fetchIGPermalinkBestEffort(ctx, pub, mediaID)
	if err := transitionAndRecord(ctx, e.db, e.clk, e.notifier, e.auditHook, op,
		domain.PUBLISHING, domain.PUBLISHED,
		store.OpPatch{MediaID: mediaID, Permalink: permalink},
		ops.EventDetail{ContainerID: parentID, MediaID: mediaID},
	); err != nil {
		return domain.Operation{}, err
	}
	// Invariant I4: commit quota ONLY on PUBLISHED.
	applyQuotaPhase(ctx, e.quota, op.ID, domain.PUBLISHED)
	markStagedPublished(ctx, e.media, e.clk, stagedIDs)

	publishedOp, err := e.db.Operations().Get(ctx, op.ID)
	if err != nil {
		return domain.Operation{}, err
	}

	// STORY-30-03 / FR-243 AC2: Atomic first_comment chaining immediately after PUBLISHED.
	// If comment creation fails (e.g., Meta error 1772107), MUST keep Phase=PUBLISHED,
	// preserve MediaID, record FirstCommentError, and NEVER retry media_publish.
	if strings.TrimSpace(firstComment) != "" {
		rec, _ := parseIGContainerRecord(publishedOp)
		if strings.TrimSpace(rec.ContainerID) == "" {
			rec.ContainerID = parentID
		}
		if cc, ok := client.(igCommentCreator); ok {
			commentID, commentErr := cc.CreateComment(ctx, mediaID, firstComment)
			if commentErr != nil {
				rec.FirstCommentError = commentErr.Error()
			} else {
				rec.FirstCommentID = commentID
			}
		} else {
			rec.FirstCommentError = "instagram client does not support creating comments"
		}
		persistCtx := context.WithoutCancel(ctx)
		_ = updateContainerIDsInPlace(persistCtx, e.db, e.clk, op.ID, domain.PUBLISHED, encodeJSON(rec))
		if updated, gErr := e.db.Operations().Get(persistCtx, op.ID); gErr == nil {
			return updated, nil
		}
	}

	return publishedOp, nil
}

func toIGUserTags(tags []domain.IGUserTag) []instagram.UserTag {
	if len(tags) == 0 {
		return nil
	}
	out := make([]instagram.UserTag, len(tags))
	for i, t := range tags {
		out[i] = instagram.UserTag{
			Username: t.Username,
			X:        t.X,
			Y:        t.Y,
		}
	}
	return out
}

func (e *Executor) createAndUploadIGVideoContainer(
	ctx context.Context,
	pub instagram.Publisher,
	spec instagram.ContainerSpec,
	audio *instagram.AudioConfig,
	localPath string,
	accountID string,
) (string, error) {
	if strings.TrimSpace(localPath) == "" {
		var (
			id  string
			err error
		)
		if audio != nil {
			acp, ok := pub.(instagram.AudioContainerPublisher)
			if !ok {
				return "", errs.New(errs.CodeInternal, "instagram publisher does not support audio_configuration")
			}
			id, err = acp.CreateContainerWithAudio(ctx, spec, audio)
		} else {
			id, err = pub.CreateContainer(ctx, spec)
		}
		if err != nil {
			observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
			return "", err
		}
		return id, nil
	}

	// CRITICAL (NFR-29-2): enforce remote-mode hard block before any filesystem open or Meta call.
	info, err := media.InspectLocalVideoFile(localPath, e.isRemoteMode(), media.MaxVideoBytes)
	if err != nil {
		return "", err
	}

	rp, ok := pub.(instagram.ResumablePublisher)
	if !ok {
		return "", errs.New(errs.CodeInternal, "instagram publisher does not support resumable video upload")
	}

	spec.VideoURL = ""
	var containerID string
	if audio != nil {
		acp, ok := pub.(instagram.AudioContainerPublisher)
		if !ok {
			return "", errs.New(errs.CodeInternal, "instagram publisher does not support audio_configuration")
		}
		containerID, err = acp.CreateResumableContainerWithAudio(ctx, spec, audio)
	} else {
		containerID, err = rp.CreateResumableContainer(ctx, spec)
	}
	if err != nil {
		observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
		return "", err
	}

	// #nosec G304 -- info.Path was validated by media.InspectLocalVideoFile in local/daemon mode.
	f, err := os.Open(info.Path)
	if err != nil {
		return "", fmt.Errorf("publish: open local video file: %w", err)
	}
	defer func() { _ = f.Close() }()

	if err := rp.UploadResumableVideoWithClient(ctx, e.ruploadClient(), containerID, f, info.Size); err != nil {
		observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
		return "", err
	}
	return containerID, nil
}

func (e *Executor) createIGParentContainer(
	ctx context.Context,
	pub instagram.Publisher,
	intent domain.IGPostIntent,
	resolvedMedia []resolvedIGMedia,
	resolvedCover *domain.MediaRef,
	accountID string,
	pollInitial, pollMax, pollBudget time.Duration,
) (parentID string, childIDs []string, oe OpError, err error) {
	switch intent.IGKind {
	case domain.IGKindImage:
		if len(resolvedMedia) != 1 {
			bad := errs.InvalidArgument("media", "image publish requires exactly 1 media item")
			return "", nil, opErrorFromErr(bad), bad
		}
		altText := intent.AltText
		if altText == "" {
			altText = resolvedMedia[0].ref.AltText
		}
		spec := instagram.ContainerSpec{
			MediaType:                "IMAGE",
			ImageURL:                 resolvedMedia[0].ref.URL,
			Caption:                  intent.Caption,
			AltText:                  altText,
			Collaborators:            intent.Collaborators,
			UserTags:                 toIGUserTags(intent.UserTags),
			LocationID:               intent.LocationID,
			IsAIGenerated:            intent.IsAIGenerated,
			IsPaidPartnership:        intent.IsPaidPartnership,
			BrandedContentSponsorIDs: intent.BrandedContentSponsorIDs,
		}
		parentID, err = pub.CreateContainer(ctx, spec)
		if err != nil {
			observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
			return "", nil, opErrorFromErr(err), err
		}
		return parentID, nil, OpError{}, nil

	case domain.IGKindVideo, domain.IGKindReel:
		if len(resolvedMedia) != 1 {
			bad := errs.InvalidArgument("media", fmt.Sprintf("%s publish requires exactly 1 media item", intent.IGKind))
			return "", nil, opErrorFromErr(bad), bad
		}
		shareToFeed := true
		if intent.IGKind == domain.IGKindReel && intent.ShareToFeed != nil {
			shareToFeed = *intent.ShareToFeed
		}
		spec := instagram.ContainerSpec{
			MediaType:                "REELS",
			VideoURL:                 resolvedMedia[0].ref.URL,
			Caption:                  intent.Caption,
			ShareToFeed:              &shareToFeed,
			Collaborators:            intent.Collaborators,
			LocationID:               intent.LocationID,
			IsAIGenerated:            intent.IsAIGenerated,
			IsPaidPartnership:        intent.IsPaidPartnership,
			BrandedContentSponsorIDs: intent.BrandedContentSponsorIDs,
		}
		if intent.IGKind == domain.IGKindReel && intent.TrialParams != nil {
			spec.TrialParams = &instagram.TrialParams{
				GraduationStrategy: intent.TrialParams.GraduationStrategy,
			}
		}
		if resolvedCover != nil {
			spec.CoverURL = resolvedCover.URL
		} else if intent.ThumbOffset != nil {
			spec.ThumbOffset = intent.ThumbOffset
		}
		var audioCfg *instagram.AudioConfig
		if intent.IGKind == domain.IGKindReel && intent.AudioConfiguration != nil {
			audioCfg = &instagram.AudioConfig{
				AudioID:     intent.AudioConfiguration.AudioID,
				AudioVolume: intent.AudioConfiguration.AudioVolume,
				VideoVolume: intent.AudioConfiguration.VideoVolume,
			}
		}
		parentID, err = e.createAndUploadIGVideoContainer(ctx, pub, spec, audioCfg, resolvedMedia[0].localPath, accountID)
		if err != nil {
			return "", nil, opErrorFromErr(err), err
		}
		return parentID, nil, OpError{}, nil

	case domain.IGKindStory:
		if len(resolvedMedia) != 1 {
			bad := errs.InvalidArgument("media", "story publish requires exactly 1 media item")
			return "", nil, opErrorFromErr(bad), bad
		}
		if intent.Caption != "" {
			bad := errs.InvalidArgument("caption", "Instagram stories do not support captions")
			return "", nil, opErrorFromErr(bad), bad
		}
		spec := instagram.ContainerSpec{
			MediaType:                "STORIES",
			LocationID:               intent.LocationID,
			IsAIGenerated:            intent.IsAIGenerated,
			IsPaidPartnership:        intent.IsPaidPartnership,
			BrandedContentSponsorIDs: intent.BrandedContentSponsorIDs,
		}
		if resolvedMedia[0].ref.Kind == domain.MediaKindVideo {
			spec.VideoURL = resolvedMedia[0].ref.URL
			parentID, err = e.createAndUploadIGVideoContainer(ctx, pub, spec, nil, resolvedMedia[0].localPath, accountID)
		} else {
			spec.ImageURL = resolvedMedia[0].ref.URL
			parentID, err = pub.CreateContainer(ctx, spec)
			if err != nil {
				observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
			}
		}
		if err != nil {
			return "", nil, opErrorFromErr(err), err
		}
		return parentID, nil, OpError{}, nil

	case domain.IGKindCarousel:
		if len(resolvedMedia) < 2 || len(resolvedMedia) > 20 {
			bad := errs.InvalidArgument("media", "carousel requires 2 to 20 media items")
			return "", nil, opErrorFromErr(bad), bad
		}
		childIDs = make([]string, 0, len(resolvedMedia))
		for idx, item := range resolvedMedia {
			// Carousel child containers carry ONLY per-slide image metadata (alt_text, user_tags),
			// never parent-level flags (collaborators, location_id, is_ai_generated, is_paid_partnership, branded_content_sponsor_ids).
			childSpec := instagram.ContainerSpec{
				MediaType:      "IMAGE",
				ImageURL:       item.ref.URL,
				IsCarouselItem: true,
			}
			var (
				cid  string
				cErr error
			)
			if item.ref.Kind == domain.MediaKindVideo {
				childSpec.MediaType = "VIDEO"
				childSpec.ImageURL = ""
				childSpec.VideoURL = item.ref.URL
				cid, cErr = e.createAndUploadIGVideoContainer(ctx, pub, childSpec, nil, item.localPath, accountID)
			} else {
				alt := item.ref.AltText
				if alt == "" && intent.ItemAltTexts != nil {
					alt = intent.ItemAltTexts[idx]
				}
				childSpec.AltText = alt
				if intent.ItemUserTags != nil {
					childSpec.UserTags = toIGUserTags(intent.ItemUserTags[idx])
				}
				cid, cErr = pub.CreateContainer(ctx, childSpec)
				if cErr != nil {
					observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, cErr)
				}
			}
			if cErr != nil {
				childOE := opErrorFromErr(cErr)
				if childOE.Details == nil {
					childOE.Details = map[string]any{}
				}
				childOE.Details["item_index"] = idx
				return "", childIDs, childOE, cErr
			}
			childIDs = append(childIDs, cid)
		}

		for idx, cid := range childIDs {
			i := idx
			if pollOE, pollErr := pollIGContainerUntilReady(
				ctx, pub, e.clk, cid, &i, pollInitial, pollMax, pollBudget, e.guard, accountID,
			); pollErr != nil {
				return "", childIDs, pollOE, pollErr
			}
		}

		// Parent carousel container carries parent-only fields (collaborators, location_id,
		// is_ai_generated, is_paid_partnership, branded_content_sponsor_ids).
		parentSpec := instagram.ContainerSpec{
			MediaType:                "CAROUSEL",
			Children:                 childIDs,
			Caption:                  intent.Caption,
			Collaborators:            intent.Collaborators,
			LocationID:               intent.LocationID,
			IsAIGenerated:            intent.IsAIGenerated,
			IsPaidPartnership:        intent.IsPaidPartnership,
			BrandedContentSponsorIDs: intent.BrandedContentSponsorIDs,
		}
		parentID, err = pub.CreateContainer(ctx, parentSpec)
		if err != nil {
			observeUpstreamError(ctx, e.guard, accountID, domain.KindIGPublish, err)
			return "", childIDs, opErrorFromErr(err), err
		}
		return parentID, childIDs, OpError{}, nil

	default:
		bad := errs.InvalidArgument("kind", fmt.Sprintf("unsupported ig_publish kind %q", intent.IGKind))
		return "", nil, opErrorFromErr(bad), bad
	}
}

func collectIGStagedIDs(intent domain.IGPostIntent) []string {
	ids := collectStagedIDs(intent.Items)
	if intent.Cover != nil && strings.TrimSpace(intent.Cover.StagedID) != "" {
		ids = append(ids, strings.TrimSpace(intent.Cover.StagedID))
	}
	return ids
}

func pollIGContainerUntilReady(
	ctx context.Context,
	pub instagram.Publisher,
	clk clock.Clock,
	containerID string,
	itemIndex *int,
	pollInitial, pollMax, pollBudget time.Duration,
	guard UpstreamObserver,
	accountID string,
) (OpError, error) {
	deadline := clk.Now().Add(pollBudget)
	backoff := pollInitial
	var step float64

	for {
		step++
		st, statusMsg, err := pub.ContainerStatus(ctx, containerID)
		if err != nil {
			observeUpstreamError(ctx, guard, accountID, domain.KindIGPublish, err)
			if e, ok := errs.As(err); ok && e.Retryable {
				now := clk.Now()
				if !now.Before(deadline) {
					return igContainerTimeoutOpError(containerID, itemIndex)
				}
				ReportProgress(ctx, step, 0, fmt.Sprintf("instagram container %s poll retry", containerID))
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

		ReportProgress(ctx, step, 0, fmt.Sprintf("instagram container %s status: %s", containerID, st))
		switch st {
		case instagram.ContainerStatusFinished, instagram.ContainerStatusPublished:
			return OpError{}, nil
		case instagram.ContainerStatusError:
			return igContainerErrorOpError(statusMsg, itemIndex)
		case instagram.ContainerStatusExpired:
			return igContainerExpiredOpError(containerID, string(st), itemIndex)
		case instagram.ContainerStatusInProgress:
			now := clk.Now()
			if !now.Before(deadline) {
				return igContainerTimeoutOpError(containerID, itemIndex)
			}
			wait := backoff
			if now.Add(wait).After(deadline) {
				wait = deadline.Sub(now)
			}
			if sleepErr := clk.Sleep(ctx, wait); sleepErr != nil {
				return opErrorFromErr(sleepErr), sleepErr
			}
			backoff = min(backoff*2, pollMax)
		default:
			now := clk.Now()
			if !now.Before(deadline) {
				return igContainerTimeoutOpError(containerID, itemIndex)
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

func igContainerErrorOpError(rawMsg string, itemIndex *int) (OpError, *errs.Error) {
	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		msg = "container processing failed"
	}
	normMsg := truncateUntrusted(msg)
	details := map[string]any{
		"upstream": normMsg,
	}
	if itemIndex != nil {
		details["item_index"] = *itemIndex
	}
	domErr := errs.New(
		errs.CodeMediaInvalid,
		"Instagram container processing failed",
		errs.WithDetails(details),
		errs.WithUpstream(errs.UpstreamError{Message: normMsg}),
	)
	oe := OpError{
		Code:      string(errs.CodeMediaInvalid),
		Kind:      string(errs.CodeMediaInvalid),
		Message:   domErr.Error(),
		Retryable: false,
		Details:   details,
		Upstream:  &OpUpstreamError{Message: normMsg},
	}
	return oe, domErr
}

func igContainerTimeoutOpError(containerID string, itemIndex *int) (OpError, *errs.Error) {
	details := map[string]any{
		"reason":       errCodeContainerTimeout,
		"container_id": containerID,
	}
	if itemIndex != nil {
		details["item_index"] = *itemIndex
	}
	hint := "Instagram did not finish processing the media container within the polling budget; retry with a new operation."
	domErr := errs.New(
		errs.CodeUpstreamError,
		"Instagram container processing timed out",
		errs.WithDetails(details),
		errs.WithHint(hint),
	)
	oe := OpError{
		Code:      string(errs.CodeUpstreamError),
		Kind:      string(errs.CodeUpstreamError),
		Message:   domErr.Error(),
		Hint:      hint,
		Retryable: false,
		Details:   details,
	}
	return oe, domErr
}

func igContainerExpiredOpError(containerID, status string, itemIndex *int) (OpError, *errs.Error) {
	details := map[string]any{
		"reason":       "container_expired",
		"container_id": containerID,
		"status":       status,
	}
	if itemIndex != nil {
		details["item_index"] = *itemIndex
	}
	domErr := errs.New(
		errs.CodeUpstreamError,
		fmt.Sprintf("Instagram container %s is %s", containerID, strings.ToLower(status)),
		errs.WithDetails(details),
	)
	oe := OpError{
		Code:      string(errs.CodeUpstreamError),
		Kind:      string(errs.CodeUpstreamError),
		Message:   domErr.Error(),
		Retryable: false,
		Details:   details,
	}
	return oe, domErr
}

func fetchIGPermalinkBestEffort(ctx context.Context, pub instagram.Publisher, mediaID string) string {
	if strings.TrimSpace(mediaID) == "" {
		return ""
	}
	p, err := pub.Permalink(ctx, mediaID)
	if err != nil {
		return ""
	}
	return p
}

// ---- IG Reconciler -------------------------------------------------------------------

func (r *Reconciler) reconcileIGPublishOp(ctx context.Context, op domain.Operation, intent domain.IGPostIntent) (domain.Operation, error) {
	rec, err := parseIGContainerRecord(op)
	if err != nil || strings.TrimSpace(rec.ContainerID) == "" {
		oe := OpError{
			Code:    string(errs.CodeInternal),
			Kind:    string(errs.CodeInternal),
			Message: "missing container_id for OUTCOME_UNKNOWN Instagram operation",
		}
		return r.failReconcile(ctx, op, oe, "")
	}

	persistCtx := context.WithoutCancel(ctx)
	pub, client, err := resolveIGPublisher(ctx, r.igFactory, r.accounts, op.AccountID)
	if err != nil {
		if isReconcileRetryable(err, ctx) {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", rec.ContainerID)
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(err), "")
	}

	callCtx, cancel := withClockTimeout(ctx, r.clk, r.callTimeout)
	st, statusMsg, stErr := pub.ContainerStatus(callCtx, rec.ContainerID)
	cancel()

	if stErr != nil {
		observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGPublish, stErr)
		// Never call media_publish while container status is unknown (FR-112 AC2).
		if isReconcileRetryable(stErr, callCtx) {
			return r.selfLoopReconcile(persistCtx, op, stErr.Error(), "", rec.ContainerID)
		}
		return r.failReconcile(persistCtx, op, opErrorFromErr(stErr), "")
	}

	stagedIDs := collectIGStagedIDs(intent)

	switch st {
	case instagram.ContainerStatusPublished:
		// Container was already published by the ambiguous call; NEVER call media_publish again.
		// Resolve the committed media ID by listing recent IG media created at/after PUBLISHING.
		publishingAt := r.lookupPublishingTimestamp(persistCtx, op)
		listCtx, listCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		page, listErr := client.ListMedia(listCtx, 25, "")
		listCancel()

		if listErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGPublish, listErr)
			if isReconcileRetryable(listErr, listCtx) {
				return r.selfLoopReconcile(persistCtx, op, listErr.Error(), "", rec.ContainerID)
			}
			return r.failReconcile(persistCtx, op, opErrorFromErr(listErr), "")
		}

		matched, found := matchCommittedIGMedia(page.Items, intent, publishingAt)
		if !found {
			return r.selfLoopReconcile(persistCtx, op, "container is PUBLISHED but committed media not yet visible in ListMedia", "", rec.ContainerID)
		}

		permalink := strings.TrimSpace(matched.Permalink)
		if permalink == "" {
			permalink = fetchIGPermalinkBestEffort(persistCtx, pub, matched.ID)
		}
		return r.publishReconcile(persistCtx, op, matched.ID, permalink, "", rec.ContainerID, stagedIDs)

	case instagram.ContainerStatusFinished:
		// Container was NOT published yet: allow at most ONE re-publish under the same approval.
		if rec.ReconcileRepublished {
			oe := OpError{
				Code:    string(errs.CodeUpstreamError),
				Kind:    string(errs.CodeUpstreamError),
				Message: "Instagram container remained FINISHED after single reconcile re-publish attempt",
				Details: map[string]any{"container_id": rec.ContainerID},
			}
			return r.failReconcile(persistCtx, op, oe, "")
		}

		rec.ReconcileRepublished = true
		recJSON := encodeJSON(rec)
		if err := updateContainerIDsInPlace(persistCtx, r.db, r.clk, op.ID, domain.OUTCOME_UNKNOWN, recJSON); err != nil {
			return r.selfLoopReconcile(persistCtx, op, err.Error(), "", rec.ContainerID)
		}

		pubCtx, pubCancel := withClockTimeout(ctx, r.clk, r.callTimeout)
		mediaID, pubErr := pub.Publish(pubCtx, rec.ContainerID)
		pubCancel()

		if pubErr != nil {
			observeUpstreamError(persistCtx, r.guard, op.AccountID, domain.KindIGPublish, pubErr)
			if isReconcileRetryable(pubErr, pubCtx) {
				return r.selfLoopReconcile(persistCtx, op, pubErr.Error(), recJSON, rec.ContainerID)
			}
			return r.failReconcile(persistCtx, op, opErrorFromErr(pubErr), recJSON)
		}

		permalink := fetchIGPermalinkBestEffort(persistCtx, pub, mediaID)
		return r.publishReconcile(persistCtx, op, mediaID, permalink, recJSON, rec.ContainerID, stagedIDs)

	case instagram.ContainerStatusInProgress:
		return r.selfLoopReconcile(persistCtx, op, "Instagram container still IN_PROGRESS", "", rec.ContainerID)

	case instagram.ContainerStatusError:
		oe, _ := igContainerErrorOpError(statusMsg, nil)
		return r.failReconcile(persistCtx, op, oe, "")

	case instagram.ContainerStatusExpired:
		oe, _ := igContainerExpiredOpError(rec.ContainerID, string(st), nil)
		return r.failReconcile(persistCtx, op, oe, "")

	default:
		oe, _ := igContainerExpiredOpError(rec.ContainerID, string(st), nil)
		return r.failReconcile(persistCtx, op, oe, "")
	}
}

func (r *Reconciler) lookupPublishingTimestamp(ctx context.Context, op domain.Operation) time.Time {
	if r.db != nil {
		var rawAt string
		err := r.db.SQL().QueryRowContext(ctx, `
			SELECT at FROM operation_events
			WHERE op_id = ? AND to_phase = ?
			ORDER BY id DESC
			LIMIT 1
		`, op.ID, string(domain.PUBLISHING)).Scan(&rawAt)
		if err == nil && rawAt != "" {
			for _, layout := range []string{sortableTimeLayout, time.RFC3339Nano, time.RFC3339} {
				if t, pErr := time.Parse(layout, rawAt); pErr == nil {
					return t.UTC()
				}
			}
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return op.CreatedAt.UTC()
		}
	}
	return op.CreatedAt.UTC()
}

func matchCommittedIGMedia(items []instagram.Media, intent domain.IGPostIntent, publishingAt time.Time) (instagram.Media, bool) {
	if len(items) == 0 {
		return instagram.Media{}, false
	}

	// Meta media timestamps have 1-second precision (no nanoseconds); truncate publishingAt
	// to whole seconds with a 1s tolerance so a media committed in the same second is included.
	cutoff := time.Time{}
	if !publishingAt.IsZero() {
		cutoff = publishingAt.UTC().Truncate(time.Second).Add(-1 * time.Second)
	}

	wantDigest := sha256.Sum256([]byte(intent.Caption))
	wantType := expectedIGMediaType(intent.IGKind)

	var candidates []instagram.Media
	for _, m := range items {
		if !cutoff.IsZero() && !m.Timestamp.IsZero() && m.Timestamp.UTC().Before(cutoff) {
			continue
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		return instagram.Media{}, false
	}

	// Pass 1: exact caption digest + expected media_type.
	for _, m := range candidates {
		if sha256.Sum256([]byte(m.Caption)) == wantDigest && (wantType == "" || strings.EqualFold(m.MediaType, wantType)) {
			return m, true
		}
	}
	// Pass 2: exact caption digest regardless of media_type.
	for _, m := range candidates {
		if sha256.Sum256([]byte(m.Caption)) == wantDigest {
			return m, true
		}
	}
	// Pass 3: newest committed media at/after cutoff.
	return candidates[0], true
}

func expectedIGMediaType(kind domain.IGKind) string {
	switch kind {
	case domain.IGKindImage:
		return "IMAGE"
	case domain.IGKindCarousel:
		return "CAROUSEL_ALBUM"
	case domain.IGKindVideo, domain.IGKindReel:
		return "VIDEO"
	case domain.IGKindStory:
		return ""
	default:
		return ""
	}
}
