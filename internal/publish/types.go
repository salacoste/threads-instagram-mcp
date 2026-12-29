// Package publish implements the safe Threads publishing Executor and
// OUTCOME_UNKNOWN Reconciler covering single posts, replies, quotes, reposts,
// 2026 content types, sequential post chains, and moderation/delete actions
// (EPIC-07, EPIC-10).
package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/quota"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

const (
	// DefaultPollInitial is the initial container status polling backoff (STORY-07-03).
	DefaultPollInitial = 1 * time.Second
	// DefaultPollMax is the maximum container status polling backoff cap (STORY-07-03).
	DefaultPollMax = 30 * time.Second
	// DefaultPollBudget is the total virtual-time polling budget for one container (STORY-07-03).
	DefaultPollBudget = 5 * time.Minute

	// DefaultPublishTimeout is the timeout after which a PUBLISHING operation is considered stuck (STORY-07-04).
	DefaultPublishTimeout = 2 * time.Minute
	// DefaultReconcileInitial is the base backoff between OUTCOME_UNKNOWN reconcile attempts (STORY-07-04).
	DefaultReconcileInitial = 30 * time.Second
	// DefaultReconcileMaxAttempts is the maximum number of reconcile attempts before exhausting (STORY-07-04).
	DefaultReconcileMaxAttempts = 6
	// DefaultReconcileCallTimeout is the per-request timeout used by Reconciler Meta API calls.
	DefaultReconcileCallTimeout = 10 * time.Second
	// DefaultReconcileSweepInterval is the periodic sweep cadence for Reconciler.Run.
	DefaultReconcileSweepInterval = 30 * time.Second

	// OutcomeUnknownHint is the required user-facing hint when an operation enters OUTCOME_UNKNOWN (FR-042 AC3).
	OutcomeUnknownHint = "do not retry; wait for reconcile; check operation_get"

	// NotificationKindReconcileExhausted is emitted when an OUTCOME_UNKNOWN op exhausts reconcile attempts (FR-043 AC2).
	NotificationKindReconcileExhausted = "reconcile_exhausted"
	// NotificationKindResourceUpdated is emitted when an operation changes phase.
	NotificationKindResourceUpdated = ops.NotificationKindResourceUpdated

	sortableTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

// AccountTokenProvider resolves an account's metadata and invokes fn with a valid
// decrypted access token (satisfied by *accounts.Registry through registryTokenProvider).
type AccountTokenProvider interface {
	UseAccount(ctx context.Context, principalID, accountID string, fn func(ctx context.Context, acct domain.AccountRef, token string, scopes []string) error) error
}

// MediaResolver resolves staged_media_id references to public HTTPS URLs and marks
// staged media published after a post succeeds (satisfied by *media.Stager).
type MediaResolver interface {
	Get(ctx context.Context, principalID, id string) (media.StagedMedia, error)
	MarkPublished(ctx context.Context, id string, at time.Time) error
}

// QuotaApplier updates quota reservations on terminal operation phases (satisfied by *quota.Ledger).
type QuotaApplier interface {
	ApplyPhase(ctx context.Context, opID string, phase domain.Phase) error
}

// UpstreamObserver records upstream rate/publishing limit errors (satisfied by *quota.Guard).
type UpstreamObserver interface {
	ObserveUpstream(ctx context.Context, accountID string, bucket domain.Bucket, upstreamErr error) error
}

var (
	_ MediaResolver    = (*media.Stager)(nil)
	_ QuotaApplier     = (*quota.Ledger)(nil)
	_ UpstreamObserver = (*quota.Guard)(nil)
)

// ExecutorDeps configures an Executor constructed by NewExecutor.
type ExecutorDeps struct {
	DB             *store.DB
	API            threads.ThreadsAPI
	Accounts       *accounts.Registry
	TokenProvider  AccountTokenProvider
	Quota          QuotaApplier
	Guard          UpstreamObserver
	Media          MediaResolver
	Clock          clock.Clock
	Notifier       domain.Notifier
	AuditHook      ops.AuditHook
	PollInitial    time.Duration
	PollMax        time.Duration
	PollBudget      time.Duration
	PublishTimeout        time.Duration
	IGClientFactory       func(ctx context.Context, accountID string) (instagram.Client, error)
	IGDMHumanAgentEnabled bool
}

// ReconcilerDeps configures a Reconciler constructed by NewReconciler.
type ReconcilerDeps struct {
	DB               *store.DB
	API              threads.ThreadsAPI
	Accounts         *accounts.Registry
	TokenProvider    AccountTokenProvider
	Quota            QuotaApplier
	Guard            UpstreamObserver
	Media            MediaResolver
	Clock            clock.Clock
	Notifier         domain.Notifier
	AuditHook        ops.AuditHook
	PublishTimeout   time.Duration
	ReconcileInitial time.Duration
	MaxAttempts      int
	CallTimeout      time.Duration
	SweepInterval    time.Duration
	PollInitial      time.Duration
	PollMax         time.Duration
	PollBudget      time.Duration
	IGClientFactory func(ctx context.Context, accountID string) (instagram.Client, error)
}

// OpUpstreamError stores upstream Meta error metadata in operations.error_json using
// "error_code" instead of "code" so store-level secret redaction (which redacts OAuth
// "code" keys) preserves the numeric Meta error code.
type OpUpstreamError struct {
	ErrorCode int    `json:"error_code,omitempty"`
	Subcode   int    `json:"subcode,omitempty"`
	FBTraceID string `json:"fbtrace_id,omitempty"`
	Message   string `json:"message"`
}

// OpError is the structured error JSON stored in operations.error_json and chain link reports.
type OpError struct {
	Code      string           `json:"error_code"`
	Kind      string           `json:"kind,omitempty"`
	Message   string           `json:"message"`
	Hint      string           `json:"hint,omitempty"`
	Retryable bool             `json:"retryable"`
	Details   map[string]any   `json:"details,omitempty"`
	Upstream  *OpUpstreamError `json:"upstream,omitempty"`
}

// ContainerRecord is persisted in operations.container_ids_json for single-container operations
// (post, reply, quote) so Reconciler can inspect and idempotently publish the exact container (F23).
type ContainerRecord struct {
	ContainerID string   `json:"container_id"`
	ChildIDs    []string `json:"child_ids,omitempty"`
}

// ChainLinkState is one element of the JSON array stored in operations.container_ids_json
// for KindChain operations (STORY-07-07).
type ChainLinkState struct {
	Index       int          `json:"index"`
	ContainerID string       `json:"container_id,omitempty"`
	ChildIDs    []string     `json:"child_ids,omitempty"`
	Phase       domain.Phase `json:"phase"`
	MediaID     string       `json:"media_id,omitempty"`
	Permalink   string       `json:"permalink,omitempty"`
	Error       *OpError     `json:"error,omitempty"`
}

// ChainLinkQuotaOpID returns the per-link op_id key used when reserving individual quota
// entries for a chain operation.
func ChainLinkQuotaOpID(opID string, linkIndex int) string {
	return fmt.Sprintf("%s#%d", opID, linkIndex)
}

// ParseOpError decodes operations.error_json into an OpError when non-empty.
func ParseOpError(op domain.Operation) (OpError, bool) {
	if strings.TrimSpace(op.ErrorJSON) == "" {
		return OpError{}, false
	}
	var oe OpError
	if err := json.Unmarshal([]byte(op.ErrorJSON), &oe); err != nil {
		return OpError{}, false
	}
	return oe, true
}

// ParseChainLinks decodes operations.container_ids_json for a KindChain operation.
func ParseChainLinks(op domain.Operation) ([]ChainLinkState, error) {
	if strings.TrimSpace(op.ContainerIDsJSON) == "" {
		return nil, nil
	}
	var links []ChainLinkState
	if err := json.Unmarshal([]byte(op.ContainerIDsJSON), &links); err != nil {
		return nil, fmt.Errorf("publish: decode chain links for %s: %w", op.ID, err)
	}
	return links, nil
}

// ParseContainerRecord decodes operations.container_ids_json for a single-container operation.
func ParseContainerRecord(op domain.Operation) (ContainerRecord, error) {
	raw := strings.TrimSpace(op.ContainerIDsJSON)
	if raw == "" {
		return ContainerRecord{}, nil
	}
	var rec ContainerRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return ContainerRecord{}, fmt.Errorf("publish: decode container record for %s: %w", op.ID, err)
	}
	return rec, nil
}

// BucketForKind returns the Meta quota bucket charged for kind, or ("", false) when
// the operation kind does not consume a Meta publishing/delete bucket.
func BucketForKind(kind domain.Kind) (domain.Bucket, bool) {
	switch kind {
	case domain.KindPost, domain.KindQuote, domain.KindRepost, domain.KindChain:
		return domain.BucketPosts, true
	case domain.KindReply:
		return domain.BucketReplies, true
	case domain.KindDeletePost:
		return domain.BucketDeletes, true
	case domain.KindIGPublish:
		return domain.BucketIGPosts, true
	case domain.KindHideReply, domain.KindUnhideReply, domain.KindReviewReply, domain.KindDisconnect,
		domain.KindIGCommentReply, domain.KindIGCommentHide, domain.KindIGCommentDelete, domain.KindIGDMSend,
		domain.KindIGPrivateReply, domain.KindIGToggleComments, domain.KindIGDeleteMedia, domain.KindIGCollabRespond,
		domain.KindIGDMSetProfile, domain.KindIGBatchCommentActions, domain.KindThreadsBatchReplyActions:
		return "", false
	default:
		return "", false
	}
}

// ReconcilerHandledPhases returns the exact set of operation phases handled by Reconciler.Startup
// (STORY-07-04 AC8).
func ReconcilerHandledPhases() []domain.Phase {
	return []domain.Phase{domain.PUBLISHING, domain.OUTCOME_UNKNOWN}
}

type registryTokenProvider struct {
	reg *accounts.Registry
}

func (p registryTokenProvider) UseAccount(
	ctx context.Context,
	principalID, accountID string,
	fn func(ctx context.Context, acct domain.AccountRef, token string, scopes []string) error,
) error {
	if p.reg == nil {
		return errs.New(errs.CodeInternal, "accounts registry is not configured")
	}
	acct, err := p.reg.Get(ctx, principalID, accountID)
	if err != nil {
		return err
	}
	return p.reg.Use(ctx, principalID, acct.Ref(), func(ctx context.Context, tok accounts.Token) error {
		scopes := tok.Scopes
		if len(scopes) == 0 {
			scopes = acct.Scopes
		}
		return fn(ctx, acct.Ref(), tok.Value, scopes)
	})
}

func resolveTokenProvider(reg *accounts.Registry, tp AccountTokenProvider) AccountTokenProvider {
	if tp != nil {
		return tp
	}
	if reg != nil {
		return registryTokenProvider{reg: reg}
	}
	return nil
}

func hasScope(scopes []string, required string) bool {
	if len(scopes) == 0 {
		return true
	}
	return slices.Contains(scopes, required)
}

func decodeIntent(kind domain.Kind, raw string) (domain.Intent, error) {
	switch kind {
	case domain.KindPost, domain.KindQuote:
		var intent domain.PostIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode %s intent: %w", kind, err)
		}
		return intent, nil
	case domain.KindReply:
		var intent domain.ReplyIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode reply intent: %w", err)
		}
		return intent, nil
	case domain.KindRepost:
		var intent domain.RepostIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode repost intent: %w", err)
		}
		return intent, nil
	case domain.KindChain:
		var intent domain.ChainIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode chain intent: %w", err)
		}
		return intent, nil
	case domain.KindHideReply:
		var intent domain.HideReplyIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode hide_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindUnhideReply:
		var intent domain.UnhideReplyIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode unhide_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindDeletePost:
		var intent domain.DeletePostIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode delete_post intent: %w", err)
		}
		return intent, nil
	case domain.KindReviewReply:
		var intent domain.ReviewReplyIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode review_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindDisconnect:
		var intent domain.DisconnectIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode disconnect intent: %w", err)
		}
		return intent, nil
	case domain.KindIGPublish:
		var intent domain.IGPostIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_publish intent: %w", err)
		}
		return intent, nil
	case domain.KindIGCommentReply:
		var intent domain.IGCommentReply
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_comment_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindIGCommentHide:
		var intent domain.IGCommentHide
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_comment_hide intent: %w", err)
		}
		return intent, nil
	case domain.KindIGCommentDelete:
		var intent domain.IGCommentDelete
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_comment_delete intent: %w", err)
		}
		return intent, nil
	case domain.KindIGDMSend:
		var intent domain.IGDMSend
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_dm_send intent: %w", err)
		}
		return intent, nil
	case domain.KindIGPrivateReply:
		var intent domain.IGPrivateReply
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_private_reply intent: %w", err)
		}
		return intent, nil
	case domain.KindIGToggleComments:
		var intent domain.IGToggleComments
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_toggle_comments intent: %w", err)
		}
		return intent, nil
	case domain.KindIGDeleteMedia:
		var intent domain.IGDeleteMedia
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_delete_media intent: %w", err)
		}
		return intent, nil
	case domain.KindIGCollabRespond:
		var intent domain.IGCollabRespond
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_collab_respond intent: %w", err)
		}
		return intent, nil
	case domain.KindIGDMSetProfile:
		var intent domain.IGDMSetProfileIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_dm_set_profile intent: %w", err)
		}
		return intent, nil
	case domain.KindIGBatchCommentActions:
		var intent domain.IGBatchCommentActionsIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode ig_batch_comment_actions intent: %w", err)
		}
		return intent, nil
	case domain.KindThreadsBatchReplyActions:
		var intent domain.ThreadsBatchReplyActionsIntent
		if err := json.Unmarshal([]byte(raw), &intent); err != nil {
			return nil, fmt.Errorf("decode threads_batch_reply_actions intent: %w", err)
		}
		return intent, nil
	default:
		return nil, fmt.Errorf("unsupported operation kind %q", kind)
	}
}

func withClockTimeout(ctx context.Context, clk clock.Clock, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return ctx, func() {}
	}
	child, cancel := context.WithCancelCause(ctx)
	timer := clk.NewTimer(d)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-timer.C():
			cancel(context.DeadlineExceeded)
		case <-child.Done():
			timer.Stop()
		}
	}()
	return child, func() {
		cancel(nil)
		timer.Stop()
		<-done
	}
}
