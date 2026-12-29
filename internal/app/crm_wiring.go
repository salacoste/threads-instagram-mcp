package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/adlibrary"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/graph"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func newAdLibraryClient(metaBaseURL string, clk clock.Clock) adlibrary.Client {
	hc := &http.Client{Timeout: 20 * time.Second}
	if strings.TrimSpace(metaBaseURL) == "" {
		return adlibrary.NewFromDoer(hc, clk)
	}
	return adlibrary.New(&graph.Client{
		BaseURL: metaBaseURL,
		Version: adlibrary.DefaultVersion,
		Doer:    hc,
		Clock:   clk,
	}, clk)
}

// appCRMPrivateReplyClaimer adapts *crm.Store.ClaimPrivateReply to webhook.PrivateReplyClaimer
// so legacy ig_autodm_rules and multi-step dm_flows share the same dm_private_reply_claims ledger.
type appCRMPrivateReplyClaimer struct {
	store *crm.Store
}

func (c appCRMPrivateReplyClaimer) ClaimPrivateReply(
	ctx context.Context,
	principalID, accountID, commentID, webhookEventID, ownerKind, ownerID string,
	claimedAt time.Time,
) (bool, error) {
	if c.store == nil {
		return false, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if strings.TrimSpace(ownerKind) == "" {
		ownerKind = "autodm_rule"
	}
	return c.store.ClaimPrivateReply(ctx, crm.PrivateReplyClaim{
		AccountID:      accountID,
		CommentID:      commentID,
		PrincipalID:    principalID,
		WebhookEventID: webhookEventID,
		OwnerKind:      ownerKind,
		OwnerID:        ownerID,
		ClaimedAt:      claimedAt,
	})
}

// appCRMFlowDispatcher implements crm.FlowDispatcher against Instagram EngagementClient / DMRichClient.
//
// SECURITY INVARIANT (FR-320 AC2, NFR-34-1):
// RichDMRequest.Tag is HARDCODED to "" so automated DM flows can NEVER send Meta's HUMAN_AGENT tag.
type appCRMFlowDispatcher struct {
	accounts *accounts.Registry
	db       *store.DB
}

var _ crm.FlowDispatcher = appCRMFlowDispatcher{}

func (d appCRMFlowDispatcher) resolveDMBase(ctx context.Context, accountID string) string {
	dmBase := "me"
	if d.db != nil && d.db.SQL() != nil {
		var metaUserID string
		if qErr := d.db.SQL().QueryRowContext(ctx,
			`SELECT meta_user_id FROM accounts WHERE id = ?`, accountID,
		).Scan(&metaUserID); qErr == nil && strings.TrimSpace(metaUserID) != "" {
			dmBase = strings.TrimSpace(metaUserID)
		}
	}
	return dmBase
}

func (d appCRMFlowDispatcher) SendPrivateReply(ctx context.Context, accountID, commentID, text string) (string, error) {
	if d.accounts == nil {
		return "", errors.New("instagram accounts registry is not configured")
	}
	client, _, err := d.accounts.IGClient(ctx, domain.AccountID(accountID))
	if err != nil {
		return "", err
	}
	eng, ok := client.(instagram.EngagementClient)
	if !ok {
		return "", errors.New("instagram client does not implement EngagementClient")
	}
	return eng.SendPrivateReply(ctx, d.resolveDMBase(ctx, accountID), commentID, text)
}

func (d appCRMFlowDispatcher) SendFlowDM(ctx context.Context, accountID string, req crm.FlowDMRequest) (string, error) {
	if d.accounts == nil {
		return "", errors.New("instagram accounts registry is not configured")
	}
	client, _, err := d.accounts.IGClient(ctx, domain.AccountID(accountID))
	if err != nil {
		return "", err
	}
	richClient, ok := client.(instagram.DMRichClient)
	if !ok {
		return "", errors.New("instagram client does not implement DMRichClient")
	}
	var qrs []instagram.QuickReply
	if len(req.QuickReplies) > 0 {
		qrs = make([]instagram.QuickReply, 0, len(req.QuickReplies))
		for _, btn := range req.QuickReplies {
			qrs = append(qrs, instagram.QuickReply{
				Title:   btn.Title,
				Payload: btn.Payload,
			})
		}
	}
	res, err := richClient.SendRichDM(ctx, "", d.resolveDMBase(ctx, accountID), instagram.RichDMRequest{
		RecipientIGSID: req.RecipientIGSID,
		Text:           req.Text,
		Tag:            "", // Hardcoded empty: automated flows must NEVER send HUMAN_AGENT.
		QuickReplies:   qrs,
	})
	if err != nil {
		return "", err
	}
	return res.MessageID, nil
}

// appWebUICRMFlowService adapts *crm.Store to webui.CRMFlowService.
type appWebUICRMFlowService struct {
	store *crm.Store
	clk   clock.Clock
}

var _ webui.CRMFlowService = appWebUICRMFlowService{}

func (a appWebUICRMFlowService) now() time.Time {
	if a.clk != nil {
		return a.clk.Now().UTC()
	}
	return time.Now().UTC()
}

func (a appWebUICRMFlowService) toWebUIFlow(ctx context.Context, principalID string, f crm.Flow) webui.CRMFlow {
	trigRaw, _ := json.Marshal(f.TriggerConfig)
	var dagRaw json.RawMessage
	if a.store != nil {
		if fv, _, err := a.store.GetFlowVersion(ctx, principalID, f.ID, f.CurrentVersion); err == nil && len(fv.DAGJSON) > 0 {
			dagRaw = fv.DAGJSON
		}
	}
	return webui.CRMFlow{
		ID:             f.ID,
		PrincipalID:    f.PrincipalID,
		AccountID:      f.AccountID,
		Name:           f.Name,
		TriggerKind:    string(f.TriggerKind),
		TriggerConfig:  trigRaw,
		Enabled:        f.Enabled,
		HourlyCap:      f.HourlyCap,
		CurrentVersion: f.CurrentVersion,
		EntryNodeID:    f.EntryNodeID,
		PendingOpID:    f.PendingOpID,
		DAG:            dagRaw,
		StatsStarted:   f.StatsStarted,
		StatsCompleted: f.StatsCompleted,
		CreatedAt:      f.CreatedAt,
		UpdatedAt:      f.UpdatedAt,
	}
}

func (a appWebUICRMFlowService) ListFlows(ctx context.Context, principalID string) ([]webui.CRMFlow, error) {
	if a.store == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	flows, err := a.store.ListFlows(ctx, principalID, "")
	if err != nil {
		return nil, err
	}
	out := make([]webui.CRMFlow, 0, len(flows))
	for _, f := range flows {
		out = append(out, a.toWebUIFlow(ctx, principalID, f))
	}
	return out, nil
}

func (a appWebUICRMFlowService) GetFlow(ctx context.Context, principalID, flowID string) (webui.CRMFlow, error) {
	if a.store == nil {
		return webui.CRMFlow{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	f, dag, err := a.store.GetFlow(ctx, principalID, flowID)
	if err != nil {
		return webui.CRMFlow{}, err
	}
	wf := a.toWebUIFlow(ctx, principalID, f)
	if len(wf.DAG) == 0 {
		wf.DAG, _ = json.Marshal(dag)
	}
	return wf, nil
}

func decodeWebUIDAG(raw json.RawMessage) (crm.DAG, error) {
	if len(raw) == 0 {
		return crm.DAG{}, errs.InvalidArgument("dag", "dag is required")
	}
	var dag crm.DAG
	if err := json.Unmarshal(raw, &dag); err != nil {
		return crm.DAG{}, errs.InvalidArgument("dag", err.Error())
	}
	return dag, nil
}

func (a appWebUICRMFlowService) CreateFlow(ctx context.Context, principalID string, in webui.CRMFlowUpsert) (webui.CRMFlow, error) {
	return a.upsertFlow(ctx, principalID, "", in)
}

func (a appWebUICRMFlowService) UpdateFlow(ctx context.Context, principalID, flowID string, in webui.CRMFlowUpsert) (webui.CRMFlow, error) {
	return a.upsertFlow(ctx, principalID, flowID, in)
}

func (a appWebUICRMFlowService) upsertFlow(ctx context.Context, principalID, flowID string, in webui.CRMFlowUpsert) (webui.CRMFlow, error) {
	if a.store == nil {
		return webui.CRMFlow{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	dag, err := decodeWebUIDAG(in.DAG)
	if err != nil {
		return webui.CRMFlow{}, err
	}
	var trigCfg crm.TriggerConfig
	if len(in.TriggerConfig) > 0 {
		if err := json.Unmarshal(in.TriggerConfig, &trigCfg); err != nil {
			return webui.CRMFlow{}, errs.InvalidArgument("trigger_config", err.Error())
		}
	}
	entryNodeID := strings.TrimSpace(in.EntryNodeID)
	if entryNodeID == "" && len(dag.Nodes) > 0 {
		entryNodeID = dag.Nodes[0].ID
	}
	saved, err := a.store.UpsertFlow(ctx, crm.Flow{
		ID:            flowID,
		PrincipalID:   principalID,
		AccountID:     in.AccountID,
		Name:          in.Name,
		TriggerKind:   crm.TriggerKind(strings.TrimSpace(in.TriggerKind)),
		TriggerConfig: trigCfg,
		EntryNodeID:   entryNodeID,
		PendingOpID:   strings.TrimSpace(in.PendingOpID),
		HourlyCap:     in.HourlyCap,
		Enabled:       false,
	}, dag)
	if err != nil {
		return webui.CRMFlow{}, err
	}
	return a.toWebUIFlow(ctx, principalID, saved), nil
}

func (a appWebUICRMFlowService) DeleteFlow(ctx context.Context, principalID, flowID string) error {
	if a.store == nil {
		return errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	deleted, _, err := a.store.DeleteFlow(ctx, principalID, flowID)
	if err != nil {
		return err
	}
	if !deleted {
		return errs.New(errs.CodeNotFound, "dm flow not found")
	}
	return nil
}

func (a appWebUICRMFlowService) ValidateFlow(ctx context.Context, principalID, flowID string, rawDAG json.RawMessage) (webui.CRMFlowValidationResult, error) {
	if a.store == nil {
		return webui.CRMFlowValidationResult{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	f, storedDAG, err := a.store.GetFlow(ctx, principalID, flowID)
	if err != nil {
		return webui.CRMFlowValidationResult{}, err
	}
	dag := storedDAG
	if len(rawDAG) > 0 {
		parsed, pErr := decodeWebUIDAG(rawDAG)
		if pErr != nil {
			return webui.CRMFlowValidationResult{
				Valid: false,
				Issues: []webui.CRMFlowValidationIssue{{
					Code:     "invalid_dag_json",
					Severity: "error",
					Message:  pErr.Error(),
				}},
			}, nil
		}
		dag = parsed
	}
	if err := crm.ValidateDAG(f.TriggerKind, f.EntryNodeID, dag); err != nil {
		return webui.CRMFlowValidationResult{
			Valid: false,
			Issues: []webui.CRMFlowValidationIssue{{
				Code:     "dag_invalid",
				Severity: "error",
				Message:  err.Error(),
			}},
		}, nil
	}
	return webui.CRMFlowValidationResult{Valid: true, Issues: []webui.CRMFlowValidationIssue{}}, nil
}

func (a appWebUICRMFlowService) SimulateFlow(
	ctx context.Context,
	principalID, flowID string,
	rawDAG json.RawMessage,
	events []webui.CRMFlowSimEvent,
) (webui.CRMFlowSimResult, error) {
	if a.store == nil {
		return webui.CRMFlowSimResult{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	f, storedDAG, err := a.store.GetFlow(ctx, principalID, flowID)
	if err != nil {
		return webui.CRMFlowSimResult{}, err
	}
	dag := storedDAG
	if len(rawDAG) > 0 {
		parsed, pErr := decodeWebUIDAG(rawDAG)
		if pErr != nil {
			return webui.CRMFlowSimResult{}, pErr
		}
		dag = parsed
	}
	simEvents := make([]crm.SimulationEvent, 0, len(events))
	for _, ev := range events {
		se := crm.SimulationEvent{
			Kind:          ev.Kind,
			Text:          ev.Text,
			OffsetSeconds: ev.OffsetSeconds,
		}
		switch ev.Kind {
		case "quick_reply":
			se.QuickReplyPayload = ev.Payload
		case "postback":
			se.PostbackPayload = ev.Payload
		}
		simEvents = append(simEvents, se)
	}
	simRes, err := crm.SimulateFlow(f, dag, simEvents, a.now())
	if err != nil {
		return webui.CRMFlowSimResult{}, err
	}
	steps := make([]webui.CRMFlowSimStep, 0, len(simRes.Transitions))
	for i, tr := range simRes.Transitions {
		step := webui.CRMFlowSimStep{
			Step:        i + 1,
			NodeID:      tr.NodeID,
			NodeType:    string(tr.NodeType),
			Status:      string(tr.StatusAfter),
			PolicyCheck: tr.PolicyCheck,
			Error:       tr.SimulatedError,
		}
		if tr.OutboundText != "" {
			env := webui.UntrustedEnvelope{Text: tr.OutboundText, Untrusted: false, Source: "local"}
			step.OutboundPreview = &env
		}
		steps = append(steps, step)
	}
	whPayloads := make([]json.RawMessage, 0, len(simRes.WebhookPayloads))
	for _, wh := range simRes.WebhookPayloads {
		whPayloads = append(whPayloads, wh.Payload)
	}
	return webui.CRMFlowSimResult{
		FinalStatus:     string(simRes.FinalStatus),
		Steps:           steps,
		WebhookJSON:     whPayloads,
		MetaCalls:       0,
		OutboxHTTPCalls: 0,
	}, nil
}

func (a appWebUICRMFlowService) SetFlowEnabled(ctx context.Context, principalID, flowID string, enabled bool) (webui.CRMFlow, error) {
	if a.store == nil {
		return webui.CRMFlow{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	f, err := a.store.SetFlowEnabled(ctx, principalID, flowID, enabled)
	if err != nil {
		return webui.CRMFlow{}, err
	}
	return a.toWebUIFlow(ctx, principalID, f), nil
}

func (a appWebUICRMFlowService) ListFlowSessions(ctx context.Context, principalID, flowID string, limit int) ([]webui.CRMFlowSession, error) {
	if a.store == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	sessions, err := a.store.ListSessions(ctx, principalID, flowID, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]webui.CRMFlowSession, 0, len(sessions))
	for _, s := range sessions {
		handle := s.IGSID
		var maskedEmail string
		if cv, cErr := a.store.GetContact(ctx, principalID, s.ContactID, false, "web_studio"); cErr == nil {
			if cv.Username != "" {
				handle = cv.Username
			}
			maskedEmail = cv.EmailMasked
		}
		item := webui.CRMFlowSession{
			ID:            s.ID,
			FlowID:        s.FlowID,
			FlowVersion:   s.FlowVersion,
			ContactID:     s.ContactID,
			ContactHandle: webui.UntrustedEnvelope{Text: handle, Untrusted: true, Source: "meta"},
			MaskedEmail:   maskedEmail,
			CurrentNodeID: s.CurrentNodeID,
			Status:        string(s.Status),
			UpdatedAt:     s.UpdatedAt,
		}
		if !s.WindowExpiresAt.IsZero() {
			item.WindowExpiresAt = s.WindowExpiresAt.UTC().Format(time.RFC3339)
		}
		if !s.LastInboundAt.IsZero() {
			item.LastInboundAt = s.LastInboundAt.UTC().Format(time.RFC3339)
		}
		out = append(out, item)
	}
	return out, nil
}

// appWebUICRMLeadService adapts *crm.Store to webui.CRMLeadService.
type appWebUICRMLeadService struct {
	store *crm.Store
}

var _ webui.CRMLeadService = appWebUICRMLeadService{}

func contactViewToWebUILead(principalID string, cv crm.ContactView) webui.CRMLead {
	tags := cv.Tags
	if tags == nil {
		tags = []string{}
	}
	handle := cv.Username
	if handle == "" {
		handle = cv.IGSID
	}
	return webui.CRMLead{
		ContactID:     cv.ID,
		PrincipalID:   principalID,
		AccountID:     cv.AccountID,
		IGScopedID:    cv.IGSID,
		Handle:        webui.UntrustedEnvelope{Text: handle, Untrusted: true, Source: "meta"},
		MaskedEmail:   cv.EmailMasked,
		HasEmail:      cv.HasEmail,
		ConsentAt:     cv.ConsentAt,
		ConsentSource: cv.ConsentSource,
		ConsentFlowID: cv.ConsentFlowID,
		Tags:          tags,
		CreatedAt:     cv.CreatedAt,
		UpdatedAt:     cv.UpdatedAt,
	}
}

func (a appWebUICRMLeadService) ListLeads(ctx context.Context, principalID string, filter webui.CRMLeadFilter) (webui.CRMLeadPage, error) {
	if a.store == nil {
		return webui.CRMLeadPage{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	page, err := a.store.ListContacts(ctx, crm.ContactListFilter{
		PrincipalID:  principalID,
		AccountID:    filter.Account,
		Tag:          filter.Tag,
		HasEmail:     filter.HasEmail,
		ConsentOnly:  filter.ConsentOnly,
		IncludeEmail: false,
		Limit:        filter.Limit,
		Cursor:       filter.Cursor,
		Actor:        "web_studio",
		Format:       "json",
	})
	if err != nil {
		return webui.CRMLeadPage{}, err
	}
	items := make([]webui.CRMLead, 0, len(page.Contacts))
	for _, c := range page.Contacts {
		items = append(items, contactViewToWebUILead(principalID, c))
	}
	return webui.CRMLeadPage{
		Items:      items,
		NextCursor: page.NextCursor,
		Total:      len(items),
	}, nil
}

func (a appWebUICRMLeadService) GetLead(ctx context.Context, principalID, contactID string) (webui.CRMLead, error) {
	if a.store == nil {
		return webui.CRMLead{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	cv, err := a.store.GetContact(ctx, principalID, contactID, false, "web_studio")
	if err != nil {
		return webui.CRMLead{}, err
	}
	return contactViewToWebUILead(principalID, cv), nil
}

func (a appWebUICRMLeadService) EraseContactGDPR(ctx context.Context, principalID, contactID string) error {
	if a.store == nil {
		return errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	_, err := a.store.EraseContactGDPR(ctx, principalID, contactID, "human:"+principalID)
	return err
}

func (a appWebUICRMLeadService) AddContactTag(ctx context.Context, principalID, contactID, tag string) (webui.CRMLead, error) {
	if a.store == nil {
		return webui.CRMLead{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if err := a.store.AddContactTag(ctx, principalID, contactID, tag); err != nil {
		return webui.CRMLead{}, err
	}
	return a.GetLead(ctx, principalID, contactID)
}

func (a appWebUICRMLeadService) RemoveContactTag(ctx context.Context, principalID, contactID, tag string) (webui.CRMLead, error) {
	if a.store == nil {
		return webui.CRMLead{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	if err := a.store.RemoveContactTag(ctx, principalID, contactID, tag); err != nil {
		return webui.CRMLead{}, err
	}
	return a.GetLead(ctx, principalID, contactID)
}

func (a appWebUICRMLeadService) ListLeadsForExport(ctx context.Context, principalID string, filter webui.CRMLeadFilter) ([]webui.CRMLeadExportRow, error) {
	if a.store == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	page, err := a.store.ListContacts(ctx, crm.ContactListFilter{
		PrincipalID:  principalID,
		AccountID:    filter.Account,
		Tag:          filter.Tag,
		HasEmail:     filter.HasEmail,
		ConsentOnly:  filter.ConsentOnly,
		IncludeEmail: true,
		Limit:        filter.Limit,
		Cursor:       filter.Cursor,
		Actor:        "human:" + principalID,
		Format:       "csv",
	})
	if err != nil {
		return nil, err
	}
	rows := make([]webui.CRMLeadExportRow, 0, len(page.Contacts))
	for _, c := range page.Contacts {
		handle := c.Username
		if handle == "" {
			handle = c.IGSID
		}
		rows = append(rows, webui.CRMLeadExportRow{
			ContactID:     c.ID,
			AccountID:     c.AccountID,
			Handle:        handle,
			Email:         c.Email,
			ConsentAt:     c.ConsentAt,
			ConsentSource: c.ConsentSource,
			ConsentFlowID: c.ConsentFlowID,
			Tags:          c.Tags,
			CreatedAt:     c.CreatedAt,
		})
	}
	return rows, nil
}

func outboxItemToWebUIDLQ(it crm.OutboxItem) webui.CRMOutboxDLQItem {
	return webui.CRMOutboxDLQItem{
		ID:             it.ID,
		FlowID:         it.FlowID,
		ContactID:      it.ContactID,
		TargetURL:      it.URL,
		EventType:      it.Preset,
		IdempotencyKey: it.IdempotencyKey,
		Status:         string(it.Status),
		Attempts:       it.Attempts,
		MaxAttempts:    it.MaxAttempts,
		LastError:      it.LastError,
		CreatedAt:      it.CreatedAt,
		UpdatedAt:      it.UpdatedAt,
	}
}

func (a appWebUICRMLeadService) ListOutboxDLQ(ctx context.Context, principalID string, limit int) ([]webui.CRMOutboxDLQItem, error) {
	if a.store == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	items, err := a.store.ListDLQ(ctx, principalID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]webui.CRMOutboxDLQItem, 0, len(items))
	for _, it := range items {
		out = append(out, outboxItemToWebUIDLQ(it))
	}
	return out, nil
}

func (a appWebUICRMLeadService) ReplayOutboxDLQ(ctx context.Context, principalID, itemID string) (webui.CRMOutboxDLQItem, error) {
	if a.store == nil {
		return webui.CRMOutboxDLQItem{}, errs.New(errs.CodeUnavailable, "crm store is not configured")
	}
	it, err := a.store.ReplayDLQ(ctx, principalID, itemID, "human:"+principalID)
	if err != nil {
		return webui.CRMOutboxDLQItem{}, err
	}
	return outboxItemToWebUIDLQ(it), nil
}
