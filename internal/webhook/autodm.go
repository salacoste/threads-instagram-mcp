package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
)

const (
	// DefaultAutoDMPacing enforces at least 5 seconds between AutoDM sends per account (STORY-30-02).
	DefaultAutoDMPacing = 5 * time.Second

	// ActWebhookAutoDMSent is the audit action recorded when an AutoDM rule sends a private reply.
	ActWebhookAutoDMSent = "webhook.autodm_sent"
	// ActWebhookAutoDMFailed is the audit action recorded when an AutoDM dispatch fails.
	ActWebhookAutoDMFailed = "webhook.autodm_failed"
)

// IGCommentEvent is one inbound Instagram comment parsed from an Instagram webhook
// changes[] payload (field == "comments"). Text is untrusted user content and must never be logged.
type IGCommentEvent struct {
	AccountIGID       string
	MediaID           string
	CommentID         string
	ParentID          string
	CommenterID       string
	CommenterUsername string
	Text              string
	At                time.Time
}

type igCommentEnvelope struct {
	Object string           `json:"object"`
	Entry  []igCommentEntry `json:"entry"`
}

type igCommentEntry struct {
	ID      string            `json:"id"`
	Time    int64             `json:"time"`
	Changes []igCommentChange `json:"changes"`
}

type igCommentChange struct {
	Field string          `json:"field"`
	Value json.RawMessage `json:"value"`
}

type igCommentValue struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	ParentID string `json:"parent_id"`
	From     *struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	} `json:"from"`
	Media *struct {
		ID string `json:"id"`
	} `json:"media"`
}

// ParseIGComments parses Meta's Instagram webhook payload for changes[] entries with
// field == "comments". Non-instagram objects, non-comment changes, empty comment IDs, and
// self-comments (commenter == account) are skipped without error.
func ParseIGComments(body []byte) ([]IGCommentEvent, error) {
	if len(body) == 0 {
		return nil, errors.New("webhook: empty ig comment payload")
	}

	var env igCommentEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("webhook: invalid ig comment json: %w", err)
	}
	if env.Object != "instagram" {
		return nil, nil
	}

	var out []IGCommentEvent
	for _, entry := range env.Entry {
		accountIGID := strings.TrimSpace(entry.ID)
		at := parseIGMessagingTime(0, entry.Time)
		for _, ch := range entry.Changes {
			if strings.TrimSpace(ch.Field) != "comments" || len(ch.Value) == 0 {
				continue
			}
			var v igCommentValue
			if err := json.Unmarshal(ch.Value, &v); err != nil {
				continue
			}
			commentID := strings.TrimSpace(v.ID)
			if commentID == "" {
				continue
			}
			var (
				commenterID       string
				commenterUsername string
				mediaID           string
			)
			if v.From != nil {
				commenterID = strings.TrimSpace(v.From.ID)
				commenterUsername = strings.TrimSpace(v.From.Username)
			}
			if v.Media != nil {
				mediaID = strings.TrimSpace(v.Media.ID)
			}
			// Never auto-reply to the business account's own comments.
			if accountIGID != "" && commenterID == accountIGID {
				continue
			}
			out = append(out, IGCommentEvent{
				AccountIGID:       accountIGID,
				MediaID:           mediaID,
				CommentID:         commentID,
				ParentID:          strings.TrimSpace(v.ParentID),
				CommenterID:       commenterID,
				CommenterUsername: commenterUsername,
				Text:              v.Text,
				At:                at,
			})
		}
	}
	return out, nil
}

// MatchComment deterministically evaluates whether text satisfies rule.
// Modes:
//   - "any": matches any non-empty comment
//   - "contains": case-insensitive substring match against any keyword
//   - "word": case-insensitive whole-word boundary match against any keyword
//   - "exact": case-insensitive trimmed exact match against any keyword
//
// Any matching exclude term (case-insensitive substring) overrides a positive match.
func MatchComment(rule AutoDMRule, text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	lowerText := strings.ToLower(trimmed)

	// Exclude overrides match unconditionally.
	for _, rawExcl := range rule.Exclude {
		excl := strings.ToLower(strings.TrimSpace(rawExcl))
		if excl == "" {
			continue
		}
		if strings.Contains(lowerText, excl) {
			return false
		}
	}

	switch strings.ToLower(strings.TrimSpace(rule.MatchMode)) {
	case "any":
		return true
	case "contains":
		for _, rawKW := range rule.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw == "" {
				continue
			}
			if strings.Contains(lowerText, kw) {
				return true
			}
		}
		return false
	case "word":
		for _, rawKW := range rule.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw == "" {
				continue
			}
			if containsWholeWord(lowerText, kw) {
				return true
			}
		}
		return false
	case "exact":
		for _, rawKW := range rule.Keywords {
			kw := strings.ToLower(strings.TrimSpace(rawKW))
			if kw == "" {
				continue
			}
			if lowerText == kw {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func containsWholeWord(lowerText, lowerKeyword string) bool {
	if lowerKeyword == "" || len(lowerKeyword) > len(lowerText) {
		return false
	}
	offset := 0
	for offset <= len(lowerText)-len(lowerKeyword) {
		idx := strings.Index(lowerText[offset:], lowerKeyword)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerKeyword)

		leftOK := start == 0
		if !leftOK {
			prev, _ := utf8.DecodeLastRuneInString(lowerText[:start])
			leftOK = !isWordRune(prev)
		}

		rightOK := end == len(lowerText)
		if !rightOK {
			next, _ := utf8.DecodeRuneInString(lowerText[end:])
			rightOK = !isWordRune(next)
		}

		if leftOK && rightOK {
			return true
		}
		// Advance by one rune to continue scanning overlapping positions.
		_, size := utf8.DecodeRuneInString(lowerText[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// AutoDMDispatcher sends the private reply DM and optional public comment reply.
type AutoDMDispatcher interface {
	SendPrivateReply(ctx context.Context, accountID, commentID, text string) (messageID string, err error)
	ReplyComment(ctx context.Context, accountID, commentID, text string) (replyID string, err error)
}

// AutoDMBreaker checks whether the per-account write circuit breaker is open.
// Satisfied directly by *quota.Breaker.
type AutoDMBreaker interface {
	Check(ctx context.Context, accountID string, bucket domain.Bucket) error
}

// PrivateReplyClaimer claims (account_id, comment_id) in the shared dm_private_reply_claims
// ledger so legacy ig_autodm_rules and multi-step dm_flows never double-send a private reply
// for the same comment (FR-318, FR-320).
type PrivateReplyClaimer interface {
	ClaimPrivateReply(ctx context.Context, principalID, accountID, commentID, webhookEventID, ownerKind, ownerID string, claimedAt time.Time) (bool, error)
}

// AutoDMOptions configures AutoDMEvaluator.
type AutoDMOptions struct {
	Store               *AutoDMStore
	Dispatcher          AutoDMDispatcher
	Breaker             AutoDMBreaker
	PrivateReplyClaimer PrivateReplyClaimer
	Audit               *audit.Log
	Clock               clock.Clock
	IDs                 idgen.IDGen
	Enabled             bool
	ReadOnly            bool
	MinPacing           time.Duration
	SleepFunc           func(ctx context.Context, d time.Duration) error
}

// AutoDMEvalResult summarizes the outcome of evaluating one comment event.
type AutoDMEvalResult struct {
	Matched int
	Sent    int
	Deduped int
	Paced   int
	Failed  int
	Halted  bool
}

// AutoDMEvaluator evaluates verified Instagram comment webhooks against stored AutoDM rules,
// enforcing safety halts (NFR-30-1), anti-replay dedup, >=5s per-account pacing, and
// deterministic template rotation.
type AutoDMEvaluator struct {
	store       *AutoDMStore
	dispatcher  AutoDMDispatcher
	breaker     AutoDMBreaker
	claimLedger PrivateReplyClaimer
	auditLog    *audit.Log
	clk         clock.Clock
	ids         idgen.IDGen
	enabled     bool
	readOnly    bool
	minPacing   time.Duration
	sleepFn     func(ctx context.Context, d time.Duration) error

	mu       sync.Mutex
	lastSent map[string]time.Time
}

// NewAutoDMEvaluator constructs an AutoDMEvaluator from opts.
func NewAutoDMEvaluator(opts AutoDMOptions) *AutoDMEvaluator {
	clk := opts.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	ids := opts.IDs
	if ids == nil {
		ids = idgen.NewULID(clk, nil)
	}
	minPacing := opts.MinPacing
	if minPacing < DefaultAutoDMPacing {
		minPacing = DefaultAutoDMPacing
	}
	claimLedger := opts.PrivateReplyClaimer
	if claimLedger == nil && opts.Store != nil {
		claimLedger = opts.Store
	}
	return &AutoDMEvaluator{
		store:       opts.Store,
		dispatcher:  opts.Dispatcher,
		breaker:     opts.Breaker,
		claimLedger: claimLedger,
		auditLog:    opts.Audit,
		clk:         clk,
		ids:         ids,
		enabled:     opts.Enabled,
		readOnly:    opts.ReadOnly,
		minPacing:   minPacing,
		sleepFn:     opts.SleepFunc,
		lastSent:    make(map[string]time.Time),
	}
}

// EvaluateComment matches comment against enabled rules for (principalID, accountID),
// enforces safety halts, anti-spam pacing (>=5s/account), atomic delivery deduplication,
// deterministic template rotation, dispatch, and audit logging.
func (e *AutoDMEvaluator) EvaluateComment(
	ctx context.Context,
	webhookEventID string,
	principalID string,
	accountID string,
	comment IGCommentEvent,
) (AutoDMEvalResult, error) {
	// Immediate Safety Halts (NFR-30-1): disabled or read-only halts immediately with 0 DMs sent.
	if e == nil || !e.enabled || e.readOnly || e.store == nil || e.dispatcher == nil {
		return AutoDMEvalResult{Halted: true}, nil
	}

	if e.breaker != nil {
		if err := e.breaker.Check(ctx, accountID, domain.BucketIGPosts); err != nil {
			slog.WarnContext(ctx, "webhook_autodm_halted_breaker", "account_id", accountID, "event_id", webhookEventID)
			return AutoDMEvalResult{Halted: true}, nil
		}
	}

	rules, err := e.store.ListEnabledRules(ctx, principalID, accountID)
	if err != nil {
		return AutoDMEvalResult{}, err
	}

	var res AutoDMEvalResult
	for _, rule := range rules {
		if rule.MediaID != "*" && rule.MediaID != comment.MediaID {
			continue
		}
		if len(rule.DMTemplates) == 0 {
			continue
		}
		if !MatchComment(rule, comment.Text) {
			continue
		}
		res.Matched++

		now, pacingOK, sleepErr := e.waitOrCheckPacing(ctx, accountID)
		if sleepErr != nil {
			return res, sleepErr
		}
		if !pacingOK {
			res.Paced++
			continue
		}

		if e.claimLedger != nil {
			won, ledgerErr := e.claimLedger.ClaimPrivateReply(
				ctx,
				principalID,
				accountID,
				comment.CommentID,
				webhookEventID,
				"autodm_rule",
				rule.ID,
				now,
			)
			if ledgerErr != nil {
				return res, ledgerErr
			}
			if !won {
				res.Deduped++
				continue
			}
		}

		deliveryID := e.ids.New("admd")
		claimed, claimErr := e.store.ClaimDelivery(ctx, AutoDMDelivery{
			ID:             deliveryID,
			PrincipalID:    principalID,
			RuleID:         rule.ID,
			AccountID:      accountID,
			MediaID:        comment.MediaID,
			CommentID:      comment.CommentID,
			CommenterID:    comment.CommenterID,
			WebhookEventID: webhookEventID,
			Status:         "failed",
			CreatedAt:      formatTime(now),
		})
		if claimErr != nil {
			return res, claimErr
		}
		if !claimed {
			res.Deduped++
			continue
		}

		// Record pacing timestamp immediately after claiming the delivery slot.
		e.recordSentAt(accountID, now)

		dmText := selectAutoDMTemplate(rule.DMTemplates, rule.SentCount)
		dmMsgID, sendErr := e.dispatcher.SendPrivateReply(ctx, accountID, comment.CommentID, dmText)

		status := "sent"
		var replyCommentID string
		if sendErr != nil {
			status = "failed"
			res.Failed++
		} else {
			res.Sent++
			if len(rule.PublicReplyTemplates) > 0 {
				replyText := selectAutoDMTemplate(rule.PublicReplyTemplates, rule.SentCount)
				if rID, rErr := e.dispatcher.ReplyComment(ctx, accountID, comment.CommentID, replyText); rErr == nil {
					replyCommentID = rID
				}
			}
		}

		if finErr := e.store.FinalizeDelivery(ctx, deliveryID, rule.ID, status, dmMsgID, replyCommentID, now); finErr != nil {
			return res, finErr
		}

		if e.auditLog != nil {
			action := ActWebhookAutoDMSent
			if status != "sent" {
				action = ActWebhookAutoDMFailed
			}
			_, _ = e.auditLog.Append(ctx, audit.Entry{
				At:     now,
				Actor:  "webhook",
				Action: action,
				Target: accountID,
				Detail: map[string]any{
					"rule_id":          rule.ID,
					"media_id":         comment.MediaID,
					"comment_id":       comment.CommentID,
					"webhook_event_id": webhookEventID,
					"dm_message_id":    dmMsgID,
					"reply_comment_id": replyCommentID,
					"status":           status,
				},
			})
		}

		// One webhook_event_id can claim at most one delivery (UNIQUE(webhook_event_id)).
		break
	}

	return res, nil
}

func (e *AutoDMEvaluator) waitOrCheckPacing(ctx context.Context, accountID string) (time.Time, bool, error) {
	for {
		now := e.clk.Now().UTC()
		e.mu.Lock()
		last, hasLast := e.lastSent[accountID]
		e.mu.Unlock()

		if !hasLast {
			return now, true, nil
		}
		elapsed := now.Sub(last)
		if elapsed >= e.minPacing {
			return now, true, nil
		}
		wait := e.minPacing - elapsed
		if e.sleepFn == nil {
			return now, false, nil
		}
		if err := e.sleepFn(ctx, wait); err != nil {
			return now, false, err
		}
	}
}

func (e *AutoDMEvaluator) recordSentAt(accountID string, at time.Time) {
	e.mu.Lock()
	e.lastSent[accountID] = at.UTC()
	e.mu.Unlock()
}

func selectAutoDMTemplate(templates []string, sentCount int64) string {
	if len(templates) == 0 {
		return ""
	}
	idx := int(sentCount % int64(len(templates)))
	if idx < 0 {
		idx = 0
	}
	return templates[idx]
}
