package crm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

// HandoffSSEEvent is emitted to an optional Web Studio SSE listener when a session enters
// handoff_human (FR-319). It contains no raw DM text or PII.
type HandoffSSEEvent struct {
	PrincipalID string    `json:"principal_id"`
	AccountID   string    `json:"account_id"`
	FlowID      string    `json:"flow_id"`
	SessionID   string    `json:"session_id"`
	ContactID   string    `json:"contact_id"`
	Reason      string    `json:"reason,omitempty"`
	At          time.Time `json:"at"`
}

// EngineOptions configures the CRM DM flow FSM Engine.
type EngineOptions struct {
	Store        *Store
	Dispatcher   FlowDispatcher
	Policy       *PolicyGate
	Enqueuer     jobs.Enqueuer
	Clock        clock.Clock
	OnHandoffSSE func(ctx context.Context, ev HandoffSSEEvent)
}

// EngineResult summarizes the outcome of processing a comment, inbound DM, or resume job.
type EngineResult struct {
	SessionID     string
	Status        SessionStatus
	SentCount     int
	Deduped       bool
	Paced         bool
	Halted        bool
	Suppressed    bool
	WindowExpired bool
	CASRetries    int
}

// Engine drives multi-step Instagram DM lead-capture flows with optimistic-CAS sessions,
// immutable version pinning, 6-stage Meta policy gating, and transactional outbox emission.
type Engine struct {
	store        *Store
	dispatcher   FlowDispatcher
	policy       *PolicyGate
	enqueuer     jobs.Enqueuer
	clk          clock.Clock
	onHandoffSSE func(ctx context.Context, ev HandoffSSEEvent)
}

var _ webhook.CRMHandler = (*Engine)(nil)

// NewEngine constructs an Engine from opts.
func NewEngine(opts EngineOptions) *Engine {
	clk := opts.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return &Engine{
		store:        opts.Store,
		dispatcher:   opts.Dispatcher,
		policy:       opts.Policy,
		enqueuer:     opts.Enqueuer,
		clk:          clk,
		onHandoffSSE: opts.OnHandoffSSE,
	}
}

// HandleCommentEvent adapts webhook.CRMHandler to Engine.HandleComment.
func (e *Engine) HandleCommentEvent(ctx context.Context, webhookEventID, principalID, accountID string, comment webhook.IGCommentEvent) error {
	_, err := e.HandleComment(ctx, webhookEventID, principalID, accountID, comment)
	return err
}

// HandleInboundDMEvent adapts webhook.CRMHandler to Engine.HandleInboundDM.
func (e *Engine) HandleInboundDMEvent(ctx context.Context, webhookEventID, principalID, accountID string, msg webhook.IGMessage) error {
	_, err := e.HandleInboundDM(ctx, webhookEventID, principalID, accountID, msg)
	return err
}

// HandleComment evaluates verified Instagram comment webhooks against enabled comment_keyword
// DM flows, enforcing the 7d Private Reply window, shared cross-system dm_private_reply_claims,
// handoff suppression, and comment-trigger -> awaiting_first_reply boundary (FR-319, FR-320).
func (e *Engine) HandleComment(
	ctx context.Context,
	webhookEventID string,
	principalID string,
	accountID string,
	comment webhook.IGCommentEvent,
) (EngineResult, error) {
	if e == nil || e.store == nil || e.dispatcher == nil || e.policy == nil {
		return EngineResult{Halted: true}, nil
	}
	stage12, err := e.policy.CheckEnabledAndBreaker(ctx, accountID)
	if err != nil || !stage12.Allowed {
		return EngineResult{Halted: true}, err
	}

	flows, err := e.store.ListEnabledFlowsForAccount(ctx, principalID, accountID, TriggerCommentKeyword)
	if err != nil {
		return EngineResult{}, err
	}
	if len(flows) == 0 {
		return EngineResult{}, nil
	}

	now := e.clk.Now().UTC()
	for _, flow := range flows {
		if flow.TriggerConfig.MediaID != "" && flow.TriggerConfig.MediaID != "*" && flow.TriggerConfig.MediaID != comment.MediaID {
			continue
		}
		if !MatchTextTrigger(flow.TriggerConfig, comment.Text) {
			continue
		}

		// Ensure contact exists for this commenter.
		if strings.TrimSpace(comment.CommenterID) == "" {
			continue
		}
		contact, err := e.store.UpsertContact(ctx, ContactUpsert{
			PrincipalID: principalID,
			AccountID:   accountID,
			IGSID:       comment.CommenterID,
			Username:    comment.CommenterUsername,
		})
		if err != nil {
			return EngineResult{}, err
		}

		// Suppress automated bot triggers while an active human handoff is in effect.
		handedOff, err := e.store.HasActiveHandoff(ctx, accountID, contact.ID, now)
		if err != nil {
			return EngineResult{}, err
		}
		if handedOff {
			return EngineResult{Suppressed: true}, nil
		}

		// Respect idx_dm_sessions_one_active: skip if contact already has an active session.
		if _, hasActive, err := e.store.GetActiveSession(ctx, accountID, contact.ID); err != nil {
			return EngineResult{}, err
		} else if hasActive {
			return EngineResult{Deduped: true}, nil
		}

		_, dag, err := e.store.GetFlowVersion(ctx, principalID, flow.ID, flow.CurrentVersion)
		if err != nil {
			return EngineResult{}, err
		}
		nodes := dag.NodeMap()
		entryNode, ok := nodes[flow.EntryNodeID]
		if !ok || entryNode.Type != NodeSend {
			continue
		}

		// Run 6-stage PolicyGate including atomic dm_private_reply_claims.
		pDec, err := e.policy.CheckPrivateReply(ctx, principalID, accountID, flow.HourlyCap, comment.At, PrivateReplyClaim{
			AccountID:      accountID,
			CommentID:      comment.CommentID,
			PrincipalID:    principalID,
			WebhookEventID: webhookEventID,
			OwnerKind:      "dm_flow",
			OwnerID:        flow.ID,
		})
		if err != nil {
			return EngineResult{}, err
		}
		if !pDec.Allowed {
			return EngineResult{
				Halted:        pDec.Halted,
				Deduped:       pDec.Deduped,
				Paced:         pDec.Paced,
				WindowExpired: pDec.WindowExpired,
			}, nil
		}

		// Dispatch plain-text Private Reply (no Tag parameter structurally).
		if _, err := e.dispatcher.SendPrivateReply(ctx, accountID, comment.CommentID, entryNode.Text); err != nil {
			return EngineResult{}, fmt.Errorf("crm: send private reply: %w", err)
		}

		nextNodeID := strings.TrimSpace(entryNode.NextNodeID)
		nextStatus := SessionAwaitingFirstReply
		if nextNodeID == "" {
			nextStatus = SessionCompleted
		}

		sess, err := e.store.CreateSession(ctx, Session{
			PrincipalID:   principalID,
			AccountID:     accountID,
			FlowID:        flow.ID,
			FlowVersion:   flow.CurrentVersion,
			ContactID:     contact.ID,
			IGSID:         comment.CommenterID,
			Status:        nextStatus,
			CurrentNodeID: nextNodeID,
			Version:       1,
		})
		if err != nil {
			if errors.Is(err, ErrActiveSessionExists) {
				return EngineResult{SentCount: 1, Deduped: true}, nil
			}
			return EngineResult{}, err
		}

		return EngineResult{
			SessionID: sess.ID,
			Status:    sess.Status,
			SentCount: 1,
		}, nil
	}

	return EngineResult{}, nil
}

type plannedSend struct {
	text         string
	quickReplies []QuickReplyButton
}

type stepPlan struct {
	transition    SessionTransition
	sends         []plannedSend
	scheduleAt    time.Time
	scheduleNode  string
	handoffEvent  *HandoffSSEEvent
	enqueueOutbox bool
	windowExpired bool
	noop          bool
}

// HandleInboundDM advances an active session (or starts a dm_keyword / ice_breaker flow)
// using bounded optimistic-CAS retries (up to 3) so concurrent double-tap webhooks contend
// cleanly without double-sending (FR-320 AC2).
func (e *Engine) HandleInboundDM(
	ctx context.Context,
	webhookEventID string,
	principalID string,
	accountID string,
	msg webhook.IGMessage,
) (EngineResult, error) {
	if e == nil || e.store == nil || e.dispatcher == nil || e.policy == nil {
		return EngineResult{Halted: true}, nil
	}
	if msg.Echo || strings.TrimSpace(msg.SenderIGSID) == "" {
		return EngineResult{}, nil
	}

	stage12, err := e.policy.CheckEnabledAndBreaker(ctx, accountID)
	if err != nil || !stage12.Allowed {
		return EngineResult{Halted: true}, err
	}

	now := e.clk.Now().UTC()
	msgAt := msg.At.UTC()
	if msgAt.IsZero() {
		msgAt = now
	}

	contact, err := e.store.UpsertContact(ctx, ContactUpsert{
		PrincipalID: principalID,
		AccountID:   accountID,
		IGSID:       msg.SenderIGSID,
	})
	if err != nil {
		return EngineResult{}, err
	}

	// Suppress bot triggers while contact is handed off to a human.
	handedOff, err := e.store.HasActiveHandoff(ctx, accountID, contact.ID, now)
	if err != nil {
		return EngineResult{}, err
	}
	if handedOff {
		return EngineResult{Suppressed: true}, nil
	}

	var res EngineResult
	for attempt := 0; attempt < MaxCASRetries; attempt++ {
		if attempt > 0 {
			res.CASRetries++
		}

		sess, hasActive, err := e.store.GetActiveSession(ctx, accountID, contact.ID)
		if err != nil {
			return res, err
		}

		if !hasActive {
			flow, dag, matched, err := e.matchInboundTriggerFlow(ctx, principalID, accountID, msg)
			if err != nil {
				return res, err
			}
			if !matched {
				return res, nil
			}
			created, err := e.store.CreateSession(ctx, Session{
				PrincipalID:     principalID,
				AccountID:       accountID,
				FlowID:          flow.ID,
				FlowVersion:     flow.CurrentVersion,
				ContactID:       contact.ID,
				IGSID:           msg.SenderIGSID,
				Status:          SessionActive,
				CurrentNodeID:   flow.EntryNodeID,
				Version:         1,
				LastInboundAt:   msgAt,
				WindowExpiresAt: msgAt.Add(dmwindow.StandardDuration),
			})
			if err != nil {
				if errors.Is(err, ErrActiveSessionExists) {
					continue
				}
				return res, err
			}
			sess = created
			plan := e.buildInboundPlan(sess, flow, dag, contact, msg, msgAt, now, true)
			doneRes, retry, err := e.commitAndExecutePlan(ctx, flow, sess, plan, msgAt)
			if err != nil {
				return res, err
			}
			if retry {
				continue
			}
			doneRes.CASRetries = res.CASRetries
			return doneRes, nil
		}

		flow, _, err := e.store.GetFlow(ctx, principalID, sess.FlowID)
		if err != nil {
			return res, err
		}
		_, dag, err := e.store.GetFlowVersion(ctx, principalID, sess.FlowID, sess.FlowVersion)
		if err != nil {
			return res, err
		}

		plan := e.buildInboundPlan(sess, flow, dag, contact, msg, msgAt, now, false)
		if plan.noop {
			return EngineResult{
				SessionID:  sess.ID,
				Status:     sess.Status,
				Deduped:    true,
				CASRetries: res.CASRetries,
			}, nil
		}

		doneRes, retry, err := e.commitAndExecutePlan(ctx, flow, sess, plan, msgAt)
		if err != nil {
			return res, err
		}
		if retry {
			continue
		}
		doneRes.CASRetries = res.CASRetries
		return doneRes, nil
	}

	return res, store.ErrConflict
}

func (e *Engine) matchInboundTriggerFlow(
	ctx context.Context,
	principalID, accountID string,
	msg webhook.IGMessage,
) (Flow, DAG, bool, error) {
	if msg.IsPostback || strings.TrimSpace(msg.PostbackPayload) != "" {
		ibFlows, err := e.store.ListEnabledFlowsForAccount(ctx, principalID, accountID, TriggerIceBreaker)
		if err != nil {
			return Flow{}, DAG{}, false, err
		}
		for _, f := range ibFlows {
			want := strings.TrimSpace(f.TriggerConfig.IceBreakerPayload)
			if want == "" || want == strings.TrimSpace(msg.PostbackPayload) {
				_, dag, err := e.store.GetFlowVersion(ctx, principalID, f.ID, f.CurrentVersion)
				if err != nil {
					return Flow{}, DAG{}, false, err
				}
				return f, dag, true, nil
			}
		}
	}

	dmFlows, err := e.store.ListEnabledFlowsForAccount(ctx, principalID, accountID, TriggerDMKeyword)
	if err != nil {
		return Flow{}, DAG{}, false, err
	}
	for _, f := range dmFlows {
		if MatchTextTrigger(f.TriggerConfig, msg.Text) {
			_, dag, err := e.store.GetFlowVersion(ctx, principalID, f.ID, f.CurrentVersion)
			if err != nil {
				return Flow{}, DAG{}, false, err
			}
			return f, dag, true, nil
		}
	}
	return Flow{}, DAG{}, false, nil
}

func (e *Engine) buildInboundPlan(
	sess Session,
	flow Flow,
	dag DAG,
	contact Contact,
	msg webhook.IGMessage,
	msgAt time.Time,
	now time.Time,
	justCreated bool,
) stepPlan {
	vars := cloneStringMap(sess.Vars)
	if msg.MID != "" && vars["_last_mid"] == msg.MID {
		return stepPlan{noop: true}
	}
	if msg.MID != "" {
		vars["_last_mid"] = msg.MID
	}

	lastInboundAt := msgAt
	windowExpiresAt := msgAt.Add(dmwindow.StandardDuration)

	tr := SessionTransition{
		SessionID:       sess.ID,
		PrincipalID:     sess.PrincipalID,
		AccountID:       sess.AccountID,
		FlowID:          sess.FlowID,
		ContactID:       sess.ContactID,
		ExpectedVersion: sess.Version,
		NewStatus:       sess.Status,
		NewNodeID:       sess.CurrentNodeID,
		NewRetryCount:   sess.RetryCount,
		LastInboundAt:   lastInboundAt,
		WindowExpiresAt: windowExpiresAt,
		Vars:            vars,
	}

	// Enforce strict 24h window check BEFORE planning any outbound sends.
	if !dmwindow.Evaluate(lastInboundAt, now).StandardOpen {
		tr.NewStatus = SessionWindowExpired
		return stepPlan{
			transition:    tr,
			windowExpired: true,
		}
	}

	nodes := dag.NodeMap()
	plan := stepPlan{transition: tr}

	if justCreated {
		// Newly created dm_keyword / ice_breaker session: start running from entry node.
		e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
		return plan
	}

	switch sess.Status {
	case SessionAwaitingFirstReply:
		plan.transition.NewStatus = SessionActive
		e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
		return plan

	case SessionDelayed:
		// Refresh 24h window timestamps on inbound message while staying delayed.
		return plan

	case SessionActive:
		node, ok := nodes[sess.CurrentNodeID]
		if !ok {
			plan.transition.NewStatus = SessionCompleted
			plan.transition.NewNodeID = ""
			plan.transition.MarkCompleted = true
			return plan
		}

		switch node.Type {
		case NodeQuickReplyWait:
			// Guard against stale quick-reply payload targeting a different node.
			if isStaleQuickReplyPayload(msg.QuickReplyPayload, node.ID) {
				return stepPlan{noop: true}
			}
			matchedBtn, found := matchQuickReplyButton(node.Buttons, msg.QuickReplyPayload, msg.PostbackPayload, msg.Text)
			if found {
				plan.transition.NewRetryCount = 0
				nextID := strings.TrimSpace(matchedBtn.NextNodeID)
				if nextID == "" {
					nextID = strings.TrimSpace(node.NextNodeID)
				}
				if nextID == "" {
					plan.transition.NewStatus = SessionCompleted
					plan.transition.NewNodeID = ""
					plan.transition.MarkCompleted = true
					return plan
				}
				plan.transition.NewNodeID = nextID
				e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
				return plan
			}

			maxRetries := node.MaxRetries
			if maxRetries == 0 {
				maxRetries = MaxNodeRetries
			}
			if sess.RetryCount < maxRetries {
				plan.transition.NewRetryCount = sess.RetryCount + 1
				plan.sends = append(plan.sends, plannedSend{
					text:         node.Text,
					quickReplies: node.Buttons,
				})
				return plan
			}

			plan.transition.NewRetryCount = 0
			fb := strings.TrimSpace(node.FallbackNodeID)
			if fb == "" {
				plan.transition.NewStatus = SessionCompleted
				plan.transition.NewNodeID = ""
				plan.transition.MarkCompleted = true
				return plan
			}
			plan.transition.NewNodeID = fb
			e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
			return plan

		case NodeCaptureEmail:
			// Ignore stale quick-reply double-tap while waiting on email.
			if strings.HasPrefix(strings.TrimSpace(msg.QuickReplyPayload), QuickReplyPayloadPrefix) {
				return stepPlan{noop: true}
			}
			normEmail, valid := ValidateEmail(msg.Text)
			if valid {
				saveVar := strings.TrimSpace(node.SaveVar)
				if saveVar == "" {
					saveVar = "email"
				}
				plan.transition.Vars[saveVar] = normEmail
				plan.transition.EmailPatch = &EmailCapturePatch{
					Email:         normEmail,
					ConsentAt:     msgAt,
					ConsentSource: "dm_flow",
					ConsentFlowID: sess.FlowID,
				}
				contact.Email = normEmail
				contact.ConsentAt = formatTime(msgAt)
				contact.ConsentSource = "dm_flow"
				plan.transition.NewRetryCount = 0
				nextID := strings.TrimSpace(node.NextNodeID)
				if nextID == "" {
					plan.transition.NewStatus = SessionCompleted
					plan.transition.NewNodeID = ""
					plan.transition.MarkCompleted = true
					return plan
				}
				plan.transition.NewNodeID = nextID
				e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
				return plan
			}

			maxRetries := node.MaxRetries
			if maxRetries == 0 {
				maxRetries = MaxNodeRetries
			}
			if sess.RetryCount < maxRetries {
				plan.transition.NewRetryCount = sess.RetryCount + 1
				retryMsg := strings.TrimSpace(node.RetryPrompt)
				if retryMsg == "" {
					retryMsg = strings.TrimSpace(node.Prompt) + "\n" + strings.TrimSpace(node.ConsentNotice)
				}
				plan.sends = append(plan.sends, plannedSend{text: retryMsg})
				return plan
			}

			plan.transition.NewRetryCount = 0
			fb := strings.TrimSpace(node.FallbackNodeID)
			if fb == "" {
				plan.transition.NewStatus = SessionCompleted
				plan.transition.NewNodeID = ""
				plan.transition.MarkCompleted = true
				return plan
			}
			plan.transition.NewNodeID = fb
			e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
			return plan

		case NodeSend, NodeTag, NodeDelayInWindow, NodeWebhookEmit, NodeHandoffHuman:
			// Current node is non-waiting (e.g. recovered state): execute forward.
			e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
			return plan
		default:
			e.advanceAutoNodes(&plan, flow, sess, nodes, contact, lastInboundAt, windowExpiresAt, now)
			return plan
		}
	case SessionCompleted, SessionWindowExpired, SessionHandedOff, SessionCancelled:
		return stepPlan{noop: true}
	}

	return stepPlan{noop: true}
}

func (e *Engine) advanceAutoNodes(
	plan *stepPlan,
	flow Flow,
	sess Session,
	nodes map[string]Node,
	contact Contact,
	lastInboundAt time.Time,
	windowExpiresAt time.Time,
	now time.Time,
) {
	tagSet := make(map[string]struct{}, len(contact.Tags))
	for _, t := range contact.Tags {
		tagSet[t] = struct{}{}
	}

	for guard := 0; guard < MaxDAGNodes+5; guard++ {
		if plan.transition.NewStatus != SessionActive || plan.transition.NewNodeID == "" {
			return
		}
		node, ok := nodes[plan.transition.NewNodeID]
		if !ok {
			plan.transition.NewStatus = SessionCompleted
			plan.transition.NewNodeID = ""
			plan.transition.MarkCompleted = true
			return
		}

		switch node.Type {
		case NodeSend:
			if !dmwindow.Evaluate(lastInboundAt, now).StandardOpen {
				plan.transition.NewStatus = SessionWindowExpired
				plan.windowExpired = true
				plan.sends = nil
				return
			}
			plan.sends = append(plan.sends, plannedSend{
				text:         node.Text,
				quickReplies: node.QuickReplies,
			})
			nextID := strings.TrimSpace(node.NextNodeID)
			if nextID == "" {
				plan.transition.NewStatus = SessionCompleted
				plan.transition.NewNodeID = ""
				plan.transition.MarkCompleted = true
				return
			}
			plan.transition.NewNodeID = nextID

		case NodeQuickReplyWait:
			if !dmwindow.Evaluate(lastInboundAt, now).StandardOpen {
				plan.transition.NewStatus = SessionWindowExpired
				plan.windowExpired = true
				plan.sends = nil
				return
			}
			plan.sends = append(plan.sends, plannedSend{
				text:         node.Text,
				quickReplies: node.Buttons,
			})
			return // pause waiting for user quick reply

		case NodeCaptureEmail:
			if !dmwindow.Evaluate(lastInboundAt, now).StandardOpen {
				plan.transition.NewStatus = SessionWindowExpired
				plan.windowExpired = true
				plan.sends = nil
				return
			}
			promptText := strings.TrimSpace(node.Prompt) + "\n" + strings.TrimSpace(node.ConsentNotice)
			plan.sends = append(plan.sends, plannedSend{text: promptText})
			return // pause waiting for user email reply

		case NodeTag:
			act := strings.ToLower(strings.TrimSpace(node.Action))
			if act == "" {
				act = "add"
			}
			for _, rawTag := range node.Tags {
				tg := strings.TrimSpace(rawTag)
				if tg == "" {
					continue
				}
				if act == "remove" {
					plan.transition.RemoveTags = append(plan.transition.RemoveTags, tg)
					delete(tagSet, tg)
				} else {
					plan.transition.AddTags = append(plan.transition.AddTags, tg)
					tagSet[tg] = struct{}{}
				}
			}
			nextID := strings.TrimSpace(node.NextNodeID)
			if nextID == "" {
				plan.transition.NewStatus = SessionCompleted
				plan.transition.NewNodeID = ""
				plan.transition.MarkCompleted = true
				return
			}
			plan.transition.NewNodeID = nextID

		case NodeDelayInWindow:
			resumeAt := now.Add(time.Duration(node.DelaySeconds) * time.Second)
			if resumeAt.After(windowExpiresAt.Add(-ResumeWindowBuffer)) {
				plan.transition.NewStatus = SessionWindowExpired
				plan.windowExpired = true
				return
			}
			nextID := strings.TrimSpace(node.NextNodeID)
			plan.transition.NewStatus = SessionDelayed
			plan.transition.NewNodeID = nextID
			plan.scheduleAt = resumeAt
			plan.scheduleNode = nextID
			return

		case NodeWebhookEmit:
			var mergedTags []string
			for tg := range tagSet {
				mergedTags = append(mergedTags, tg)
			}
			idemKey := fmt.Sprintf("crm_obx:%s:%d:%s", sess.ID, sess.Version+1, node.ID)
			payloadBytes, err := RenderWebhookPayload(node.Preset, WebhookEventInput{
				EventID:       idemKey,
				OccurredAt:    now,
				AccountID:     sess.AccountID,
				FlowID:        flow.ID,
				FlowVersion:   sess.FlowVersion,
				SessionID:     sess.ID,
				NodeID:        node.ID,
				ContactID:     contact.ID,
				IGSID:         contact.IGSID,
				Username:      contact.Username,
				Email:         contact.Email,
				Tags:          mergedTags,
				ConsentAt:     contact.ConsentAt,
				ConsentSource: contact.ConsentSource,
				CustomFields:  node.CustomFields,
			})
			if err == nil {
				plan.transition.OutboxItems = append(plan.transition.OutboxItems, OutboxEnqueueInput{
					IdempotencyKey: idemKey,
					URL:            node.URL,
					Preset:         node.Preset,
					SecretVaultKey: node.SecretVaultKey,
					PayloadPlain:   payloadBytes,
					MaxAttempts:    DefaultOutboxMaxAttempts,
				})
				plan.enqueueOutbox = true
			}
			nextID := strings.TrimSpace(node.NextNodeID)
			if nextID == "" {
				plan.transition.NewStatus = SessionCompleted
				plan.transition.NewNodeID = ""
				plan.transition.MarkCompleted = true
				return
			}
			plan.transition.NewNodeID = nextID

		case NodeHandoffHuman:
			if msgText := strings.TrimSpace(node.Message); msgText != "" && dmwindow.Evaluate(lastInboundAt, now).StandardOpen {
				plan.sends = append(plan.sends, plannedSend{text: msgText})
			}
			plan.transition.NewStatus = SessionHandedOff
			plan.transition.NewNodeID = ""
			plan.transition.HandoffUntil = now.Add(HandoffSuppressionWindow)
			plan.transition.HandoffInbox = &HandoffInboxPatch{
				Reason:   node.Reason,
				Username: contact.Username,
			}
			plan.handoffEvent = &HandoffSSEEvent{
				PrincipalID: sess.PrincipalID,
				AccountID:   sess.AccountID,
				FlowID:      flow.ID,
				SessionID:   sess.ID,
				ContactID:   contact.ID,
				Reason:      node.Reason,
				At:          now,
			}
			return
		}
	}
}

func (e *Engine) commitAndExecutePlan(
	ctx context.Context,
	flow Flow,
	sess Session,
	plan stepPlan,
	lastInboundAt time.Time,
) (EngineResult, bool, error) {
	// Commit optimistic-CAS transition FIRST so only one concurrent worker wins the right
	// to send outbound DMs for this version bump (eliminating double-send races).
	updated, err := e.store.TransitionSessionCAS(ctx, plan.transition)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return EngineResult{}, true, nil
		}
		return EngineResult{}, false, err
	}

	res := EngineResult{
		SessionID:     updated.ID,
		Status:        updated.Status,
		WindowExpired: plan.windowExpired || updated.Status == SessionWindowExpired,
	}

	// Dispatch planned outbound DMs through the 6-stage PolicyGate and Tag-less FlowDispatcher.
	for _, send := range plan.sends {
		pDec, pErr := e.policy.CheckFollowUpSend(ctx, sess.PrincipalID, sess.AccountID, flow.HourlyCap, lastInboundAt)
		if pErr != nil {
			return res, false, pErr
		}
		if !pDec.Allowed {
			if pDec.WindowExpired {
				res.WindowExpired = true
				_, _ = e.store.TransitionSessionCAS(ctx, SessionTransition{
					SessionID:       updated.ID,
					PrincipalID:     updated.PrincipalID,
					AccountID:       updated.AccountID,
					FlowID:          updated.FlowID,
					ContactID:       updated.ContactID,
					ExpectedVersion: updated.Version,
					NewStatus:       SessionWindowExpired,
					NewNodeID:       updated.CurrentNodeID,
					NewRetryCount:   updated.RetryCount,
					LastInboundAt:   updated.LastInboundAt,
					WindowExpiresAt: updated.WindowExpiresAt,
					Vars:            updated.Vars,
				})
				res.Status = SessionWindowExpired
			}
			if pDec.Paced {
				res.Paced = true
			}
			if pDec.Halted {
				res.Halted = true
			}
			break
		}
		if _, sErr := e.dispatcher.SendFlowDM(ctx, sess.AccountID, FlowDMRequest{
			RecipientIGSID: sess.IGSID,
			Text:           send.text,
			QuickReplies:   send.quickReplies,
		}); sErr != nil {
			return res, false, fmt.Errorf("crm: send flow dm: %w", sErr)
		}
		res.SentCount++
	}

	// Enqueue delayed resume job if delay_in_window paused the session.
	if !plan.scheduleAt.IsZero() && e.enqueuer != nil {
		payload, _ := json.Marshal(ResumeJobPayload{
			SessionID:      updated.ID,
			ExpectedNodeID: plan.scheduleNode,
		})
		_, enqErr := e.enqueuer.Enqueue(ctx, jobs.Job{
			Kind:        JobKindCRMResume,
			PayloadJSON: payload,
			DedupeKey:   fmt.Sprintf("crm_resume:%s:%d:%s", updated.ID, updated.Version, plan.scheduleNode),
		}, plan.scheduleAt)
		if enqErr != nil {
			slog.WarnContext(ctx, "crm_enqueue_resume_failed", "session_id", updated.ID, "err", enqErr)
		}
	}

	// Wake outbox worker promptly when transactional outbox rows were enqueued.
	if plan.enqueueOutbox && e.enqueuer != nil {
		_, _ = e.enqueuer.Enqueue(ctx, jobs.Job{
			Kind:        JobKindCRMOutbox,
			PayloadJSON: json.RawMessage(`{}`),
			DedupeKey:   fmt.Sprintf("crm_outbox_wake:%s:%d", updated.ID, updated.Version),
		}, e.clk.Now().UTC())
	}

	// Notify Web Studio SSE listener on human handoff.
	if plan.handoffEvent != nil && e.onHandoffSSE != nil {
		e.onHandoffSSE(ctx, *plan.handoffEvent)
	}

	return res, false, nil
}

// ResumeJobPayload is the JSON payload persisted on jobs.Kind("crm.resume") rows.
type ResumeJobPayload struct {
	SessionID      string `json:"session_id"`
	ExpectedNodeID string `json:"expected_node_id"`
}

// ResumeJobHandler returns a jobs.Handler for JobKindCRMResume ("crm.resume").
func (e *Engine) ResumeJobHandler() jobs.Handler {
	return e.HandleResumeJob
}

// HandleResumeJob resumes a delayed session when its delay_in_window timer fires.
// If now > window_expires_at - 5m (or 24h window is closed), transitions the session to
// window_expired with 0 Meta sends (FR-319, FR-320).
func (e *Engine) HandleResumeJob(ctx context.Context, rec jobs.Record) jobs.Result {
	if e == nil || e.store == nil || e.dispatcher == nil || e.policy == nil {
		return jobs.Done()
	}
	var payload ResumeJobPayload
	if err := json.Unmarshal(rec.PayloadJSON, &payload); err != nil || strings.TrimSpace(payload.SessionID) == "" {
		return jobs.Fail(errs.InvalidArgument("payload", "invalid crm.resume job payload"))
	}

	now := e.clk.Now().UTC()
	for attempt := 0; attempt < MaxCASRetries; attempt++ {
		sess, err := e.store.GetSessionByID(ctx, payload.SessionID)
		if err != nil {
			if de, ok := errs.As(err); ok && de.Code == errs.CodeNotFound {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}
		if sess.Status != SessionDelayed {
			return jobs.Done()
		}
		if payload.ExpectedNodeID != "" && sess.CurrentNodeID != payload.ExpectedNodeID {
			return jobs.Done()
		}

		stage12, err := e.policy.CheckEnabledAndBreaker(ctx, sess.AccountID)
		if err != nil {
			return jobs.Retry(err)
		}
		if !stage12.Allowed {
			return jobs.Done()
		}

		// Strict 24h window & 5-minute safety buffer check before any send.
		if !dmwindow.Evaluate(sess.LastInboundAt, now).StandardOpen ||
			(!sess.WindowExpiresAt.IsZero() && now.After(sess.WindowExpiresAt.Add(-ResumeWindowBuffer))) {
			_, casErr := e.store.TransitionSessionCAS(ctx, SessionTransition{
				SessionID:       sess.ID,
				PrincipalID:     sess.PrincipalID,
				AccountID:       sess.AccountID,
				FlowID:          sess.FlowID,
				ContactID:       sess.ContactID,
				ExpectedVersion: sess.Version,
				NewStatus:       SessionWindowExpired,
				NewNodeID:       sess.CurrentNodeID,
				NewRetryCount:   sess.RetryCount,
				LastInboundAt:   sess.LastInboundAt,
				WindowExpiresAt: sess.WindowExpiresAt,
				Vars:            sess.Vars,
			})
			if errors.Is(casErr, store.ErrConflict) {
				continue
			}
			if casErr != nil {
				return jobs.Retry(casErr)
			}
			return jobs.Done()
		}

		flow, _, err := e.store.GetFlow(ctx, sess.PrincipalID, sess.FlowID)
		if err != nil {
			if de, ok := errs.As(err); ok && de.Code == errs.CodeNotFound {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}
		_, dag, err := e.store.GetFlowVersion(ctx, sess.PrincipalID, sess.FlowID, sess.FlowVersion)
		if err != nil {
			return jobs.Retry(err)
		}
		contact, err := e.store.loadContactInternal(ctx, sess.PrincipalID, sess.ContactID)
		if err != nil {
			if de, ok := errs.As(err); ok && de.Code == errs.CodeNotFound {
				return jobs.Done()
			}
			return jobs.Retry(err)
		}

		plan := stepPlan{
			transition: SessionTransition{
				SessionID:       sess.ID,
				PrincipalID:     sess.PrincipalID,
				AccountID:       sess.AccountID,
				FlowID:          sess.FlowID,
				ContactID:       sess.ContactID,
				ExpectedVersion: sess.Version,
				NewStatus:       SessionActive,
				NewNodeID:       sess.CurrentNodeID,
				NewRetryCount:   sess.RetryCount,
				LastInboundAt:   sess.LastInboundAt,
				WindowExpiresAt: sess.WindowExpiresAt,
				Vars:            cloneStringMap(sess.Vars),
			},
		}
		e.advanceAutoNodes(&plan, flow, sess, dag.NodeMap(), contact, sess.LastInboundAt, sess.WindowExpiresAt, now)

		_, retry, err := e.commitAndExecutePlan(ctx, flow, sess, plan, sess.LastInboundAt)
		if err != nil {
			return jobs.Retry(err)
		}
		if retry {
			continue
		}
		return jobs.Done()
	}

	return jobs.Retry(store.ErrConflict)
}

func isStaleQuickReplyPayload(payload, currentNodeID string) bool {
	p := strings.TrimSpace(payload)
	if !strings.HasPrefix(p, QuickReplyPayloadPrefix) {
		return false
	}
	// Format: tim_qr:<flow>:<node>:<branch>
	parts := strings.Split(p, ":")
	if len(parts) >= 4 && parts[2] != "" && parts[2] != currentNodeID {
		return true
	}
	return false
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
