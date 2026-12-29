package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram/dmwindow"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

type igDMWindowView struct {
	StandardOpen       bool   `json:"standard_open"`
	StandardClosesAt   string `json:"standard_closes_at,omitempty"`
	HumanAgentClosesAt string `json:"human_agent_closes_at,omitempty"`
}

func makeIGDMWindowView(w dmwindow.Window) igDMWindowView {
	v := igDMWindowView{
		StandardOpen: w.StandardOpen,
	}
	if w.HasUserMessage {
		v.StandardClosesAt = w.StandardClosesAt.UTC().Format(time.RFC3339)
		v.HumanAgentClosesAt = w.HumanAgentClosesAt.UTC().Format(time.RFC3339)
	}
	return v
}

func latestUserMessageAt(msgs []instagram.DMMessage, acctMetaUserID string) time.Time {
	var latest time.Time
	for _, m := range msgs {
		isCustomer := (m.FromID != "" && m.FromID != acctMetaUserID) ||
			(m.FromID == "" && m.ToID != "" && m.ToID == acctMetaUserID)
		if isCustomer && m.At.After(latest) {
			latest = m.At
		}
	}
	return latest
}

func (s *Server) hydrateIGDMConversation(ctx context.Context, acct accounts.Account, conv *instagram.Conversation) bool {
	if conv == nil {
		return false
	}
	needsSender := conv.SenderSource == instagram.DMSenderSourceUnavailable
	if !needsSender {
		for _, m := range conv.Messages {
			if m.FromID == "" {
				needsSender = true
				break
			}
		}
	}
	if !needsSender {
		return false
	}

	var senders map[string]webhook.IGDMMessageSender
	if s.opts.DB != nil {
		mids := make([]string, 0, len(conv.Messages))
		for _, m := range conv.Messages {
			if m.ID != "" {
				mids = append(mids, m.ID)
			}
		}
		if got, err := webhook.LookupIGDMSenders(ctx, s.opts.DB, acct.ID, acct.MetaUserID, mids); err == nil {
			senders = got
		}
	}

	hydratedFromWebhooks := false
	for i := range conv.Messages {
		m := &conv.Messages[i]
		if m.FromID != "" {
			continue
		}
		if len(senders) > 0 {
			if s, ok := senders[m.ID]; ok && s.SenderIGSID != "" {
				m.FromID = s.SenderIGSID
				if m.At.IsZero() && !s.At.IsZero() {
					m.At = s.At
				}
				hydratedFromWebhooks = true
				continue
			}
		}
		if m.ToID != "" && m.ToID != acct.MetaUserID {
			m.FromID = acct.MetaUserID
			continue
		}
		if len(senders) > 0 && !m.At.IsZero() {
			for _, s := range senders {
				if s.SenderIGSID != "" && !s.At.IsZero() && m.At.UTC().Equal(s.At.UTC()) {
					m.FromID = s.SenderIGSID
					hydratedFromWebhooks = true
					break
				}
			}
		}
	}

	if len(conv.Participants) == 0 {
		seen := make(map[string]struct{})
		for _, m := range conv.Messages {
			if m.FromID != "" && m.FromID != acct.MetaUserID {
				if _, ok := seen[m.FromID]; !ok {
					seen[m.FromID] = struct{}{}
					conv.Participants = append(conv.Participants, instagram.DMParticipant{
						IGSID:    m.FromID,
						Username: m.FromUser,
					})
				}
			} else if m.ToID != "" && m.ToID != acct.MetaUserID {
				if _, ok := seen[m.ToID]; !ok {
					seen[m.ToID] = struct{}{}
					conv.Participants = append(conv.Participants, instagram.DMParticipant{
						IGSID: m.ToID,
					})
				}
			}
		}
	}

	if hydratedFromWebhooks {
		conv.SenderSource = instagram.DMSenderSourceWebhooks
	} else {
		conv.SenderSource = instagram.DMSenderSourceUnavailable
	}
	return true
}

// ---- ig_dm_list_threads (STORY-20-03) ------------------------------------------------

type igDMParticipantView struct {
	IGSID    string                  `json:"igsid"`
	Username *igCommentTextUntrusted `json:"username,omitempty"`
}

type igDMThreadSummary struct {
	ThreadID          string              `json:"thread_id"`
	Participant       igDMParticipantView `json:"participant"`
	UpdatedAt         string              `json:"updated_at"`
	LastUserMessageAt string              `json:"last_user_message_at,omitempty"`
	Window            igDMWindowView      `json:"window"`
	SenderSource      string              `json:"sender_source,omitempty"`
}

type igDMListThreadsOutput struct {
	Threads      []igDMThreadSummary `json:"threads"`
	NextCursor   string              `json:"next_cursor,omitempty"`
	SenderSource string              `json:"sender_source,omitempty"`
}

func pickDMParticipant(participants []instagram.DMParticipant, acctMetaUserID string) instagram.DMParticipant {
	for _, p := range participants {
		if p.IGSID != "" && p.IGSID != acctMetaUserID {
			return p
		}
	}
	if len(participants) > 0 {
		return participants[0]
	}
	return instagram.DMParticipant{}
}

func (s *Server) handleIGDMListThreads(ctx context.Context, call Call) (Reply, error) {
	// Validate limit & cursor syntax BEFORE any Meta call (FR-123 AC2 / AC5).
	prelim, err := tools.ParseIGDMListThreadsArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_dm_list_threads", prelim.Account)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGDMListThreadsArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := client.ListConversations(ctx, acct.MetaUserID, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	now := s.now()
	threads := make([]igDMThreadSummary, 0, len(page.Items))
	anyFallback := false
	anyWebhooks := false
	anyUnavailable := false
	for _, conv := range page.Items {
		// Fetch messages internally only to compute last_user_message_at and window;
		// message text is NEVER returned by ig_dm_list_threads.
		detail, dErr := client.GetConversation(ctx, conv.ID, 50)
		if dErr != nil {
			return nil, s.handleIGCallError(ctx, acct, dErr)
		}

		listFallback := conv.SenderSource == instagram.DMSenderSourceUnavailable
		detailFallback := detail.SenderSource == instagram.DMSenderSourceUnavailable
		if detailFallback {
			s.hydrateIGDMConversation(ctx, acct, &detail)
		}
		if len(conv.Participants) == 0 {
			if len(detail.Participants) > 0 {
				conv.Participants = detail.Participants
			} else {
				for _, m := range detail.Messages {
					if m.FromID != "" && m.FromID != acct.MetaUserID {
						conv.Participants = append(conv.Participants, instagram.DMParticipant{IGSID: m.FromID, Username: m.FromUser})
						break
					}
					if m.ToID != "" && m.ToID != acct.MetaUserID {
						conv.Participants = append(conv.Participants, instagram.DMParticipant{IGSID: m.ToID})
						break
					}
				}
			}
		}

		part := pickDMParticipant(conv.Participants, acct.MetaUserID)
		pv := igDMParticipantView{
			IGSID: part.IGSID,
		}
		if part.Username != "" {
			u := makeIGUntrustedText(part.Username)
			pv.Username = &u
		}

		lastUserAt := latestUserMessageAt(detail.Messages, acct.MetaUserID)
		w := dmwindow.Evaluate(lastUserAt, now)

		threadSenderSource := ""
		if listFallback || detailFallback {
			anyFallback = true
			if detail.SenderSource == instagram.DMSenderSourceWebhooks {
				threadSenderSource = instagram.DMSenderSourceWebhooks
				anyWebhooks = true
			} else if detail.SenderSource == instagram.DMSenderSourceAPI && part.IGSID != "" {
				threadSenderSource = instagram.DMSenderSourceAPI
			} else {
				threadSenderSource = instagram.DMSenderSourceUnavailable
				anyUnavailable = true
			}
		}

		summary := igDMThreadSummary{
			ThreadID:     conv.ID,
			Participant:  pv,
			UpdatedAt:    conv.UpdatedAt.UTC().Format(time.RFC3339),
			Window:       makeIGDMWindowView(w),
			SenderSource: threadSenderSource,
		}
		if w.HasUserMessage {
			summary.LastUserMessageAt = lastUserAt.UTC().Format(time.RFC3339)
		}
		threads = append(threads, summary)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	outSenderSource := ""
	if anyFallback {
		switch {
		case anyWebhooks && !anyUnavailable:
			outSenderSource = instagram.DMSenderSourceWebhooks
		case anyUnavailable:
			if anyWebhooks {
				outSenderSource = instagram.DMSenderSourceWebhooks
			} else {
				outSenderSource = instagram.DMSenderSourceUnavailable
			}
		default:
			outSenderSource = instagram.DMSenderSourceAPI
		}
	}

	out := igDMListThreadsOutput{
		Threads:      threads,
		NextCursor:   nextCursor,
		SenderSource: outSenderSource,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram DM threads (%d):", len(threads))
	for _, th := range threads {
		_, _ = fmt.Fprintf(&b, "\n- thread_id=%s igsid=%s updated_at=%s standard_open=%t",
			th.ThreadID, th.Participant.IGSID, th.UpdatedAt, th.Window.StandardOpen)
		if th.Participant.Username != nil && th.Participant.Username.Text != "" {
			_, _ = fmt.Fprintf(&b, " username=%s", wrapUntrustedText(th.Participant.Username.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}
	if outSenderSource != "" {
		_, _ = fmt.Fprintf(&b, "\nsender_source=%s", outSenderSource)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_dm_get_thread (STORY-20-03) --------------------------------------------------

type igDMMessageView struct {
	ID   string                 `json:"id"`
	From string                 `json:"from"` // "user" | "business"
	Text igCommentTextUntrusted `json:"text"`
	At   string                 `json:"at"`
}

type igDMGetThreadOutput struct {
	ThreadID     string            `json:"thread_id"`
	Messages     []igDMMessageView `json:"messages"`
	Window       igDMWindowView    `json:"window"`
	SenderSource string            `json:"sender_source,omitempty"`
}

func (s *Server) handleIGDMGetThread(ctx context.Context, call Call) (Reply, error) {
	// Validate thread_id and limit BEFORE any Meta call (FR-123 AC2 / AC5).
	parsed, err := tools.ParseIGDMGetThreadArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_dm_get_thread", parsed.Account)
	if err != nil {
		return nil, err
	}

	conv, err := client.GetConversation(ctx, parsed.ThreadID, parsed.Limit)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	var outSenderSource string
	if conv.SenderSource == instagram.DMSenderSourceUnavailable {
		s.hydrateIGDMConversation(ctx, acct, &conv)
		outSenderSource = conv.SenderSource
	}

	rawMsgs := append([]instagram.DMMessage(nil), conv.Messages...)
	sort.SliceStable(rawMsgs, func(i, j int) bool {
		return rawMsgs[i].At.After(rawMsgs[j].At)
	})

	msgs := make([]igDMMessageView, 0, len(rawMsgs))
	for _, m := range rawMsgs {
		from := "user"
		if m.FromID == acct.MetaUserID || (m.FromID == "" && m.ToID != "" && m.ToID != acct.MetaUserID) {
			from = "business"
		}
		msgs = append(msgs, igDMMessageView{
			ID:   m.ID,
			From: from,
			Text: makeIGUntrustedText(m.Text),
			At:   m.At.UTC().Format(time.RFC3339),
		})
	}

	lastUserAt := latestUserMessageAt(rawMsgs, acct.MetaUserID)
	w := dmwindow.Evaluate(lastUserAt, s.now())

	out := igDMGetThreadOutput{
		ThreadID:     conv.ID,
		Messages:     msgs,
		Window:       makeIGDMWindowView(w),
		SenderSource: outSenderSource,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram DM thread %s (%d messages, standard_open=%t):", conv.ID, len(msgs), w.StandardOpen)
	for _, m := range msgs {
		_, _ = fmt.Fprintf(&b, "\n- id=%s from=%s at=%s text=%s", m.ID, m.From, m.At, wrapUntrustedText(m.Text.Text))
	}
	if outSenderSource != "" {
		_, _ = fmt.Fprintf(&b, "\nsender_source=%s", outSenderSource)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_dm_send (STORY-20-05) --------------------------------------------------------

type igDMSendPreview struct {
	Platform        string                      `json:"platform"`
	Action          string                      `json:"action"`
	Account         string                      `json:"account"`
	ThreadID        string                      `json:"thread_id,omitempty"`
	RecipientIGSID  string                      `json:"recipient_igsid"`
	LastUserMessage *igCommentTextUntrusted     `json:"last_user_message,omitempty"`
	ReplyText       string                      `json:"reply_text,omitempty"`
	QuickReplies    []domain.IGDMQuickReply     `json:"quick_replies,omitempty"`
	ReplyToMID      string                      `json:"reply_to_mid,omitempty"`
	Reaction        *domain.IGDMReaction        `json:"reaction,omitempty"`
	MediaAttachment *domain.IGDMMediaAttachment `json:"media_attachment,omitempty"`
	Window          igDMWindowView              `json:"window"`
	Tag             string                      `json:"tag,omitempty"`
}

type igDMSendOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	ThreadID       string `json:"thread_id,omitempty"`
	RecipientIGSID string `json:"recipient_igsid,omitempty"`
	Tag            string `json:"tag,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func latestUserMessage(msgs []instagram.DMMessage, acctMetaUserID string) (instagram.DMMessage, bool) {
	var (
		latest instagram.DMMessage
		found  bool
	)
	for _, m := range msgs {
		isCustomer := (m.FromID != "" && m.FromID != acctMetaUserID) ||
			(m.FromID == "" && m.ToID != "" && m.ToID == acctMetaUserID)
		if isCustomer {
			if !found || m.At.After(latest.At) {
				latest = m
				found = true
			}
		}
	}
	return latest, found
}

func (s *Server) resolveDMThreadForSend(
	ctx context.Context,
	client instagram.Client,
	acct accounts.Account,
	threadID, recipientIGSID string,
) (conv instagram.Conversation, found bool, err error) {
	if tid := strings.TrimSpace(threadID); tid != "" {
		c, gErr := client.GetConversation(ctx, tid, 50)
		if gErr != nil {
			return instagram.Conversation{}, false, gErr
		}
		if c.SenderSource == instagram.DMSenderSourceUnavailable {
			s.hydrateIGDMConversation(ctx, acct, &c)
		}
		return c, true, nil
	}
	recip := strings.TrimSpace(recipientIGSID)
	if recip == "" {
		return instagram.Conversation{}, false, nil
	}
	after := ""
	for pageNum := 0; pageNum < 20; pageNum++ {
		page, lErr := client.ListConversations(ctx, acct.MetaUserID, 25, after)
		if lErr != nil {
			return instagram.Conversation{}, false, lErr
		}
		for _, item := range page.Items {
			matchedParticipant := false
			for _, p := range item.Participants {
				if strings.TrimSpace(p.IGSID) == recip {
					matchedParticipant = true
					break
				}
			}
			if matchedParticipant || (len(item.Participants) == 0 && item.SenderSource == instagram.DMSenderSourceUnavailable) {
				detail, gErr := client.GetConversation(ctx, item.ID, 50)
				if gErr != nil {
					return instagram.Conversation{}, false, gErr
				}
				if detail.SenderSource == instagram.DMSenderSourceUnavailable {
					s.hydrateIGDMConversation(ctx, acct, &detail)
				}
				if len(detail.Participants) == 0 {
					detail.Participants = item.Participants
				}
				if matchedParticipant {
					return detail, true, nil
				}
				for _, p := range detail.Participants {
					if strings.TrimSpace(p.IGSID) == recip {
						return detail, true, nil
					}
				}
			}
		}
		if page.After == "" {
			break
		}
		after = page.After
	}
	return instagram.Conversation{}, false, nil
}

func deriveRecipientIGSID(parsed tools.IGDMSendArgs, conv instagram.Conversation, acctMetaUserID string) string {
	if parsed.RecipientIGSID != "" {
		return parsed.RecipientIGSID
	}
	part := pickDMParticipant(conv.Participants, acctMetaUserID)
	if part.IGSID != "" && part.IGSID != acctMetaUserID {
		return part.IGSID
	}
	if lastMsg, ok := latestUserMessage(conv.Messages, acctMetaUserID); ok {
		return lastMsg.FromID
	}
	return ""
}

func (s *Server) handleIGDMSend(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGDMSendArgs(call.Args)
	if err != nil {
		return nil, err
	}

	// Validate media_attachment.url through netguard SSRF guard BEFORE confirmation or any Meta call (STORY-30-01).
	if parsed.MediaAttachment != nil {
		if ssrfErr := publish.ValidateIGDMMediaURL(ctx, parsed.MediaAttachment.URL); ssrfErr != nil {
			return nil, ssrfErr
		}
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_dm_send", parsed.Account)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           confirm.ClassWrite,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	buildResult := func(op domain.Operation, threadID, recipientIGSID, tag, approvalURL, expiresAt string) igDMSendOutput {
		return igDMSendOutput{
			OpID:           op.ID,
			Kind:           string(domain.KindIGDMSend),
			Account:        acct.Handle,
			Phase:          string(op.Phase),
			ConfirmChannel: op.ConfirmChannel,
			MessageID:      op.MediaID,
			ThreadID:       threadID,
			RecipientIGSID: recipientIGSID,
			Tag:            tag,
			ApprovalURL:    approvalURL,
			ExpiresAt:      expiresAt,
		}
	}

	if !isRoundTwo {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}

		// Fetch thread BEFORE creating an operation to evaluate the messaging window (STORY-20-05).
		conv, found, fetchErr := s.resolveDMThreadForSend(ctx, client, acct, parsed.ThreadID, parsed.RecipientIGSID)
		if fetchErr != nil {
			return nil, s.handleIGCallError(ctx, acct, fetchErr)
		}

		var (
			lastMsg    instagram.DMMessage
			hasLastMsg bool
			lastUserAt time.Time
		)
		if found {
			lastMsg, hasLastMsg = latestUserMessage(conv.Messages, acct.MetaUserID)
			if hasLastMsg {
				lastUserAt = lastMsg.At
			}
		}

		w := dmwindow.Evaluate(lastUserAt, now)
		hasRichBody := parsed.MediaAttachment != nil || parsed.Reaction != nil
		dec, decErr := tools.DecideIGDMRichSend(w, parsed.HumanAgent, s.opts.Config.IGDM.HumanAgentEnabled, parsed.Text, hasRichBody)
		if decErr != nil {
			// Policy violation -> return immediately with ZERO Operation created (T-20-05-9).
			return nil, decErr
		}

		resolvedThreadID := parsed.ThreadID
		if resolvedThreadID == "" && found {
			resolvedThreadID = conv.ID
		}
		resolvedRecipient := deriveRecipientIGSID(parsed, conv, acct.MetaUserID)
		if resolvedRecipient == "" {
			return nil, errs.InvalidArgument("recipient_igsid", "unable to resolve recipient_igsid for thread")
		}

		var intent domain.Intent
		if parsed.HasRichFields() {
			intent = domain.IGDMRichSendIntent{
				AccountID:       domain.AccountID(acct.ID),
				ThreadID:        resolvedThreadID,
				RecipientIGSID:  resolvedRecipient,
				Text:            parsed.Text,
				HumanAgent:      parsed.HumanAgent,
				QuickReplies:    parsed.QuickReplies,
				ReplyToMID:      parsed.ReplyToMID,
				Reaction:        parsed.Reaction,
				MediaAttachment: parsed.MediaAttachment,
			}
		} else {
			intent = domain.IGDMSend{
				AccountID:      domain.AccountID(acct.ID),
				ThreadID:       resolvedThreadID,
				RecipientIGSID: resolvedRecipient,
				Text:           parsed.Text,
				HumanAgent:     parsed.HumanAgent,
			}
		}

		prevObj := igDMSendPreview{
			Platform:        "instagram",
			Action:          "dm_send",
			Account:         acct.Handle,
			ThreadID:        resolvedThreadID,
			RecipientIGSID:  resolvedRecipient,
			ReplyText:       parsed.Text,
			QuickReplies:    parsed.QuickReplies,
			ReplyToMID:      parsed.ReplyToMID,
			Reaction:        parsed.Reaction,
			MediaAttachment: parsed.MediaAttachment,
			Window:          makeIGDMWindowView(w),
			Tag:             dec.Tag,
		}
		if hasLastMsg {
			u := makeIGUntrustedText(lastMsg.Text)
			prevObj.LastUserMessage = &u
		}
		previewBytes, mErr := json.Marshal(prevObj)
		preview := string(previewBytes)
		if mErr != nil {
			preview = fmt.Sprintf("Send Instagram DM to %s as @%s", resolvedRecipient, acct.Handle)
		}

		if parsed.DryRun || s.isDryRun() {
			digest, dErr := domain.PayloadDigest(intent)
			if dErr != nil {
				return nil, errs.InvalidArgument("arguments", dErr.Error())
			}
			return Result{
				Text: fmt.Sprintf("DRY_RUN (ig_dm_send): %s", preview),
				Structured: igDryRunOutput{
					Kind:          string(domain.KindIGDMSend),
					Account:       acct.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  []string{fmt.Sprintf("POST /%s/messages", acct.MetaUserID)},
				},
			}, nil
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: acct.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		gateDec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, confirm.ClassWrite, gateDec)

		switch d := gateDec.(type) {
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
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				op.ConfirmChannel = string(confirm.ChannelApprovalLink)
				return Result{
					Text:       fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: buildResult(op, resolvedThreadID, resolvedRecipient, dec.Tag, approvalURL, expStr),
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					return nil, codeErr
				}
				op.ConfirmChannel = reqRes.Channel
				return Result{
					Text:       reqRes.Instruction,
					Structured: buildResult(op, resolvedThreadID, resolvedRecipient, dec.Tag, "", ""),
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGDMSend(ctx, acct, d.Approval, resolvedThreadID, resolvedRecipient, dec.Tag, parsed.HasRichFields())
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state and confirm.Gate cryptographic state.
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

	// Re-resolve thread/recipient from call.Args to recompute canonical digest (Invariant I2).
	conv, found, fetchErr := s.resolveDMThreadForSend(ctx, client, acct, parsed.ThreadID, parsed.RecipientIGSID)
	if fetchErr != nil {
		return nil, s.handleIGCallError(ctx, acct, fetchErr)
	}
	resolvedThreadID := parsed.ThreadID
	if resolvedThreadID == "" && found {
		resolvedThreadID = conv.ID
	}
	resolvedRecipient := deriveRecipientIGSID(parsed, conv, acct.MetaUserID)

	var intent domain.Intent
	if parsed.HasRichFields() {
		intent = domain.IGDMRichSendIntent{
			AccountID:       domain.AccountID(acct.ID),
			ThreadID:        resolvedThreadID,
			RecipientIGSID:  resolvedRecipient,
			Text:            parsed.Text,
			HumanAgent:      parsed.HumanAgent,
			QuickReplies:    parsed.QuickReplies,
			ReplyToMID:      parsed.ReplyToMID,
			Reaction:        parsed.Reaction,
			MediaAttachment: parsed.MediaAttachment,
		}
	} else {
		intent = domain.IGDMSend{
			AccountID:      domain.AccountID(acct.ID),
			ThreadID:       resolvedThreadID,
			RecipientIGSID: resolvedRecipient,
			Text:           parsed.Text,
			HumanAgent:     parsed.HumanAgent,
		}
	}
	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	tag := ""
	if parsed.HumanAgent {
		tag = "HUMAN_AGENT"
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

	gateDec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, confirm.ClassWrite, gateDec)

	switch d := gateDec.(type) {
	case confirm.Proceed:
		return s.finishIGDMSend(ctx, acct, d.Approval, resolvedThreadID, resolvedRecipient, tag, parsed.HasRichFields())
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: buildResult(rejOp, resolvedThreadID, resolvedRecipient, tag, "", ""),
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGDMSend(ctx context.Context, acct accounts.Account, approval confirm.Approval, threadID, recipientIGSID, tag string, isRich bool) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	var (
		finalOp domain.Operation
		execErr error
	)
	if isRich {
		finalOp, execErr = s.opts.Executor.ExecuteIGDMRichSend(ctx, approval)
	} else {
		finalOp, execErr = s.opts.Executor.Execute(ctx, approval)
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	return Result{
		Structured: igDMSendOutput{
			OpID:           finalOp.ID,
			Kind:           string(domain.KindIGDMSend),
			Account:        acct.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
			MessageID:      finalOp.MediaID,
			ThreadID:       threadID,
			RecipientIGSID: recipientIGSID,
			Tag:            tag,
		},
	}, nil
}

// ---- ig_private_reply (STORY-23-01) --------------------------------------------------

type igPrivateReplyPreview struct {
	Platform      string                  `json:"platform"`
	Action        string                  `json:"action"`
	Account       string                  `json:"account"`
	CommentID     string                  `json:"comment_id"`
	TargetComment *igCommentPreviewTarget `json:"target_comment,omitempty"`
	DMText        string                  `json:"dm_text"`
}

type igPrivateReplyOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	CommentID      string `json:"comment_id,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGPrivateReply(ctx context.Context, call Call) (Reply, error) {
	if !s.opts.Config.IGDM.Enabled {
		return nil, errs.New(
			errs.CodeToolDisabled,
			"ig_private_reply is disabled; start the server with --enable-ig-dm",
			errs.WithHint("Enable Instagram DM tools with --enable-ig-dm or ig_dm.enabled: true."),
		)
	}

	parsed, err := tools.ParseIGPrivateReplyArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_private_reply", parsed.Account)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	intent := domain.IGPrivateReply{
		AccountID: domain.AccountID(acct.ID),
		CommentID: parsed.CommentID,
		Text:      parsed.Text,
	}
	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           confirm.ClassWrite,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	buildResult := func(op domain.Operation, approvalURL, expiresAt string) igPrivateReplyOutput {
		return igPrivateReplyOutput{
			OpID:           op.ID,
			Kind:           string(domain.KindIGPrivateReply),
			Account:        acct.Handle,
			Phase:          string(op.Phase),
			ConfirmChannel: op.ConfirmChannel,
			MessageID:      op.MediaID,
			CommentID:      parsed.CommentID,
			ApprovalURL:    approvalURL,
			ExpiresAt:      expiresAt,
		}
	}

	if !isRoundTwo {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}

		// Pre-flight GET /{v}/{comment_id} to verify existence, preview comment, and enforce 7-day window.
		target, getErr := client.GetComment(ctx, parsed.CommentID)
		if getErr != nil {
			return nil, s.handleIGCallError(ctx, acct, getErr)
		}
		if winErr := publish.CheckPrivateReplyWindow(target.Timestamp, now); winErr != nil {
			return nil, winErr
		}

		prevBytes, mErr := json.Marshal(igPrivateReplyPreview{
			Platform:  "instagram",
			Action:    "private_reply",
			Account:   acct.Handle,
			CommentID: parsed.CommentID,
			TargetComment: &igCommentPreviewTarget{
				ID:       target.ID,
				Username: makeIGUntrustedText(target.Username),
				Text:     makeIGUntrustedText(target.Text),
				Hidden:   target.Hidden,
			},
			DMText: parsed.Text,
		})
		preview := string(prevBytes)
		if mErr != nil {
			preview = fmt.Sprintf("Send private reply DM to comment %s as @%s", parsed.CommentID, acct.Handle)
		}

		if parsed.DryRun || s.isDryRun() {
			return Result{
				Text: fmt.Sprintf("DRY_RUN (ig_private_reply): %s", preview),
				Structured: igDryRunOutput{
					Kind:          string(domain.KindIGPrivateReply),
					Account:       acct.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  []string{fmt.Sprintf("POST /%s/messages", acct.MetaUserID)},
				},
			}, nil
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: acct.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		gateDec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, confirm.ClassWrite, gateDec)

		switch d := gateDec.(type) {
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
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				op.ConfirmChannel = string(confirm.ChannelApprovalLink)
				return Result{
					Text:       fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: buildResult(op, approvalURL, expStr),
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					return nil, codeErr
				}
				op.ConfirmChannel = reqRes.Channel
				return Result{
					Text:       reqRes.Instruction,
					Structured: buildResult(op, "", ""),
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGPrivateReply(ctx, acct, d.Approval, parsed.CommentID)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state and confirm.Gate cryptographic state.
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

	gateDec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, confirm.ClassWrite, gateDec)

	switch d := gateDec.(type) {
	case confirm.Proceed:
		return s.finishIGPrivateReply(ctx, acct, d.Approval, parsed.CommentID)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: buildResult(rejOp, "", ""),
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGPrivateReply(ctx context.Context, acct accounts.Account, approval confirm.Approval, commentID string) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.ExecuteIGEngagement(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	return Result{
		Structured: igPrivateReplyOutput{
			OpID:           finalOp.ID,
			Kind:           string(domain.KindIGPrivateReply),
			Account:        acct.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
			MessageID:      finalOp.MediaID,
			CommentID:      commentID,
		},
	}, nil
}

// ---- ig_dm_set_profile (STORY-30-01) -------------------------------------------------

type igDMSetProfilePreview struct {
	Platform       string                          `json:"platform"`
	Action         string                          `json:"action"`
	Account        string                          `json:"account"`
	IceBreakers    []domain.IGDMIceBreaker         `json:"ice_breakers,omitempty"`
	PersistentMenu []domain.IGDMPersistentMenuItem `json:"persistent_menu,omitempty"`
	Clear          []string                        `json:"clear,omitempty"`
}

type igDMSetProfileOutput struct {
	OpID           string `json:"op_id"`
	Kind           string `json:"kind,omitempty"`
	Account        string `json:"account,omitempty"`
	Phase          string `json:"phase"`
	ConfirmChannel string `json:"confirm_channel,omitempty"`
	ApprovalURL    string `json:"approval_url,omitempty"`
	ExpiresAt      string `json:"expires_at,omitempty"`
}

func (s *Server) handleIGDMSetProfile(ctx context.Context, call Call) (Reply, error) {
	if !s.opts.Config.IGDM.Enabled {
		return nil, errs.New(
			errs.CodeToolDisabled,
			"ig_dm_set_profile is disabled; start the server with --enable-ig-dm",
			errs.WithHint("Enable Instagram DM tools with --enable-ig-dm or ig_dm.enabled: true."),
		)
	}

	parsed, err := tools.ParseIGDMSetProfileArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, _, _, err := s.resolveIGClient(ctx, "ig_dm_set_profile", parsed.Account)
	if err != nil {
		return nil, err
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation services are not configured")
	}

	intent := parsed
	intent.AccountID = domain.AccountID(acct.ID)
	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""
	now := s.now()
	gateIn := confirm.GateInput{
		Class:           confirm.ClassWrite,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	buildResult := func(op domain.Operation, approvalURL, expiresAt string) igDMSetProfileOutput {
		return igDMSetProfileOutput{
			OpID:           op.ID,
			Kind:           string(domain.KindIGDMSetProfile),
			Account:        acct.Handle,
			Phase:          string(op.Phase),
			ConfirmChannel: op.ConfirmChannel,
			ApprovalURL:    approvalURL,
			ExpiresAt:      expiresAt,
		}
	}

	if !isRoundTwo {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}

		prevBytes, mErr := json.Marshal(igDMSetProfilePreview{
			Platform:       "instagram",
			Action:         "dm_set_profile",
			Account:        acct.Handle,
			IceBreakers:    intent.IceBreakers,
			PersistentMenu: intent.PersistentMenu,
			Clear:          intent.Clear,
		})
		preview := string(prevBytes)
		if mErr != nil {
			preview = fmt.Sprintf("Update Instagram DM messenger profile for @%s", acct.Handle)
		}

		if parsed.DryRun || s.isDryRun() {
			var planned []string
			if len(intent.IceBreakers) > 0 || len(intent.PersistentMenu) > 0 {
				planned = append(planned, fmt.Sprintf("POST /%s/messenger_profile?platform=instagram", acct.MetaUserID))
			}
			if len(intent.Clear) > 0 {
				planned = append(planned, fmt.Sprintf("DELETE /%s/messenger_profile?platform=instagram", acct.MetaUserID))
			}
			return Result{
				Text: fmt.Sprintf("DRY_RUN (ig_dm_set_profile): %s", preview),
				Structured: igDryRunOutput{
					Kind:          string(domain.KindIGDMSetProfile),
					Account:       acct.Handle,
					Phase:         "DRY_RUN",
					PreviewText:   preview,
					PayloadDigest: digest,
					PlannedCalls:  planned,
				},
			}, nil
		}

		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: acct.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		gateDec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, op.ID, confirm.ClassWrite, gateDec)

		switch d := gateDec.(type) {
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
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				op.ConfirmChannel = string(confirm.ChannelApprovalLink)
				return Result{
					Text:       fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s", op.ID, expStr, approvalURL),
					Structured: buildResult(op, approvalURL, expStr),
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					return nil, codeErr
				}
				op.ConfirmChannel = reqRes.Channel
				return Result{
					Text:       reqRes.Instruction,
					Structured: buildResult(op, "", ""),
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGDMSetProfile(ctx, acct, d.Approval)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state and confirm.Gate cryptographic state.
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

	gateDec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, confirm.ClassWrite, gateDec)

	switch d := gateDec.(type) {
	case confirm.Proceed:
		return s.finishIGDMSetProfile(ctx, acct, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: buildResult(rejOp, "", ""),
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGDMSetProfile(ctx context.Context, acct accounts.Account, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.ExecuteIGDMSetProfile(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	return Result{
		Structured: igDMSetProfileOutput{
			OpID:           finalOp.ID,
			Kind:           string(domain.KindIGDMSetProfile),
			Account:        acct.Handle,
			Phase:          string(finalOp.Phase),
			ConfirmChannel: finalOp.ConfirmChannel,
		},
	}, nil
}
