package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/crm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// CRMService is the narrow backend port used by the 6 Wave 11 EPIC-34 MCP handlers.
// Satisfied directly by *crm.Store.
type CRMService interface {
	UpsertFlow(ctx context.Context, flow crm.Flow, dag crm.DAG) (crm.Flow, error)
	GetFlow(ctx context.Context, principalID, flowID string) (crm.Flow, crm.DAG, error)
	ListFlows(ctx context.Context, principalID, accountID string) ([]crm.Flow, error)
	DeleteFlow(ctx context.Context, principalID, flowID string) (deleted bool, sessionsCancelled int64, err error)
	ListContacts(ctx context.Context, filter crm.ContactListFilter) (crm.ContactPage, error)
	ExportContactsCSV(ctx context.Context, filter crm.ContactListFilter) (csvText string, count int, err error)
	EraseContactGDPR(ctx context.Context, principalID, contactID, actor string) (crm.ErasureReceipt, error)
}

var _ CRMService = (*crm.Store)(nil)

// CRMHandlers binds the 6 Wave 11 EPIC-34 MCP tools to a Server and CRMService.
type CRMHandlers struct {
	srv *Server
	svc CRMService
}

// NewCRMHandlers constructs a CRMHandlers binding for Gate 11 registration in server.go.
func NewCRMHandlers(s *Server, svc CRMService) *CRMHandlers {
	return &CRMHandlers{srv: s, svc: svc}
}

// Map returns the 6 handler bindings keyed by tool name.
func (h *CRMHandlers) Map() map[string]Handler {
	return map[string]Handler{
		"ig_dm_flow_set":      h.HandleIGDMFlowSet,
		"ig_dm_flow_list":     h.HandleIGDMFlowList,
		"ig_dm_flow_simulate": h.HandleIGDMFlowSimulate,
		"ig_dm_flow_delete":   h.HandleIGDMFlowDelete,
		"crm_leads_list":      h.HandleCRMLeadsList,
		"crm_lead_delete":     h.HandleCRMLeadDelete,
	}
}

// RegisterCRMTools registers all 6 EPIC-34 tools on s behind DOUBLE OPT-IN
// (--enable-ig-dm AND --enable-ig-autodm). When either flag is off, the tools are omitted
// from tools/list and recorded in s.disabled so direct calls fail closed with tool_disabled.
func (s *Server) RegisterCRMTools(svc CRMService) error {
	handlers := NewCRMHandlers(s, svc).Map()
	for _, entry := range tools.CRMCatalog() {
		if !s.opts.Config.IGDM.AutoDMActive() {
			s.mu.Lock()
			s.disabled[entry.Name] = disabledTool{
				entry:  entry,
				reason: "flag_disabled",
				hint:   "start the server with both --enable-ig-dm and --enable-ig-autodm",
			}
			s.mu.Unlock()
			continue
		}
		if h, ok := handlers[entry.Name]; ok {
			if err := s.AddTool(entry, h); err != nil {
				return err
			}
		}
	}
	return nil
}

// CRMHandlers returns the 6 Wave 11 EPIC-34 handler bindings for Server.
func (s *Server) CRMHandlers(svc CRMService) map[string]Handler {
	return NewCRMHandlers(s, svc).Map()
}

type crmFlowSetOutput struct {
	OpID           string    `json:"op_id,omitempty"`
	Account        string    `json:"account,omitempty"`
	Phase          string    `json:"phase"`
	ConfirmChannel string    `json:"confirm_channel,omitempty"`
	Flow           *crm.Flow `json:"flow,omitempty"`
	PreviewText    string    `json:"preview_text,omitempty"`
	PayloadDigest  string    `json:"payload_digest,omitempty"`
	PlannedCalls   []string  `json:"planned_calls,omitempty"`
}

type crmFlowListOutput struct {
	Account string     `json:"account,omitempty"`
	Flows   []crm.Flow `json:"flows"`
}

type crmFlowDeleteOutput struct {
	OpID              string `json:"op_id,omitempty"`
	FlowID            string `json:"flow_id,omitempty"`
	Phase             string `json:"phase"`
	ConfirmChannel    string `json:"confirm_channel,omitempty"`
	Deleted           bool   `json:"deleted,omitempty"`
	SessionsCancelled int64  `json:"sessions_cancelled,omitempty"`
	PreviewText       string `json:"preview_text,omitempty"`
	PayloadDigest     string `json:"payload_digest,omitempty"`
}

type crmLeadsListOutput struct {
	Account    string            `json:"account,omitempty"`
	Format     string            `json:"format"`
	Count      int               `json:"count"`
	Contacts   []crm.ContactView `json:"contacts,omitempty"`
	CSV        string            `json:"csv,omitempty"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type crmLeadDeleteOutput struct {
	OpID             string `json:"op_id,omitempty"`
	ContactID        string `json:"contact_id,omitempty"`
	Phase            string `json:"phase"`
	ConfirmChannel   string `json:"confirm_channel,omitempty"`
	SessionsScrubbed int64  `json:"sessions_scrubbed,omitempty"`
	OutboxCancelled  int64  `json:"outbox_cancelled,omitempty"`
	ErasedAt         string `json:"erased_at,omitempty"`
	PreviewText      string `json:"preview_text,omitempty"`
	PayloadDigest    string `json:"payload_digest,omitempty"`
}

func (h *CRMHandlers) requireActive(toolName string) error {
	if h == nil || h.srv == nil {
		return errs.New(errs.CodeUnavailable, "mcp server is not configured")
	}
	if !h.srv.opts.Config.IGDM.AutoDMActive() {
		return errs.New(
			errs.CodeToolDisabled,
			fmt.Sprintf("%s is disabled; start the server with both --enable-ig-dm and --enable-ig-autodm", toolName),
			errs.WithHint("Enable Instagram DM flows & CRM with both --enable-ig-dm and --enable-ig-autodm."),
		)
	}
	return nil
}

func (h *CRMHandlers) requireService() (CRMService, error) {
	if h == nil || h.svc == nil {
		return nil, errs.New(errs.CodeUnavailable, "crm service is not configured")
	}
	return h.svc, nil
}

func (h *CRMHandlers) principalFor(ctx context.Context) (callMeta, string) {
	meta := callMetaFrom(ctx)
	principal := strings.TrimSpace(meta.principal)
	if principal == "" {
		principal = h.srv.resolvePrincipal(ctx)
	}
	return meta, principal
}

// HandleIGDMFlowSet handles ig_dm_flow_set (ClassWrite, dry_run supported).
func (h *CRMHandlers) HandleIGDMFlowSet(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("ig_dm_flow_set"); err != nil {
		return nil, err
	}
	svc, err := h.requireService()
	if err != nil {
		return nil, err
	}
	parsed, err := tools.ParseIGDMFlowSet(call.Args)
	if err != nil {
		return nil, err
	}

	meta, principal := h.principalFor(ctx)
	acct, err := h.srv.resolveIGAccountOnly(ctx, principal, parsed.Account)
	if err != nil {
		return nil, err
	}

	intent := map[string]any{
		"action":        "flow_upsert",
		"account_id":    acct.ID,
		"flow_id":       parsed.FlowID,
		"name":          parsed.Name,
		"trigger_kind":  parsed.TriggerKind,
		"entry_node_id": parsed.EntryNodeID,
		"node_count":    len(parsed.DAG.Nodes),
		"hourly_cap":    parsed.HourlyCap,
		"enabled":       parsed.Enabled,
	}
	prevBytes, err := json.Marshal(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}
	sum := sha256.Sum256(prevBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	preview := string(prevBytes)

	if parsed.DryRun || h.srv.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (ig_dm_flow_set): %s", preview),
			Structured: crmFlowSetOutput{
				Account:       acct.Handle,
				Phase:         "DRY_RUN",
				PreviewText:   preview,
				PayloadDigest: digest,
				PlannedCalls:  []string{"local:dm_flows", "local:dm_flow_versions"},
			},
		}, nil
	}

	return h.runConfirmedAction(ctx, call, meta, principal, confirm.ClassWrite, preview, digest,
		func(opID, channel string) (Reply, error) {
			saved, err := svc.UpsertFlow(ctx, crm.Flow{
				ID:            parsed.FlowID,
				PrincipalID:   principal,
				AccountID:     acct.ID,
				Name:          parsed.Name,
				TriggerKind:   parsed.TriggerKind,
				TriggerConfig: parsed.TriggerConfig,
				EntryNodeID:   parsed.EntryNodeID,
				HourlyCap:     parsed.HourlyCap,
				Enabled:       parsed.Enabled,
			}, parsed.DAG)
			if err != nil {
				return nil, err
			}
			if h.srv.opts.Audit != nil {
				_, _ = h.srv.opts.Audit.Append(ctx, audit.Entry{
					At:          h.srv.now(),
					PrincipalID: principal,
					Actor:       ops.HumanActor(principal),
					Action:      crm.ActFlowSet,
					Target:      acct.ID,
					OpID:        opID,
					Detail: map[string]any{
						"flow_id":      saved.ID,
						"version":      saved.CurrentVersion,
						"trigger_kind": string(saved.TriggerKind),
						"enabled":      saved.Enabled,
						"hourly_cap":   saved.HourlyCap,
					},
				})
			}
			return Result{
				Structured: crmFlowSetOutput{
					OpID:           opID,
					Account:        acct.Handle,
					Phase:          "COMMITTED",
					ConfirmChannel: channel,
					Flow:           &saved,
				},
			}, nil
		},
		func(opID string) Reply {
			return Result{
				Structured: crmFlowSetOutput{
					OpID:    opID,
					Account: acct.Handle,
					Phase:   string(domain.CANCELLED),
				},
			}
		},
	)
}

// HandleIGDMFlowList handles ig_dm_flow_list (ClassRead).
func (h *CRMHandlers) HandleIGDMFlowList(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("ig_dm_flow_list"); err != nil {
		return nil, err
	}
	svc, err := h.requireService()
	if err != nil {
		return nil, err
	}
	parsed, err := tools.ParseIGDMFlowList(call.Args)
	if err != nil {
		return nil, err
	}

	_, principal := h.principalFor(ctx)
	var accountID, accountHandle string
	if parsed.Account != "" {
		acct, err := h.srv.resolveIGAccountOnly(ctx, principal, parsed.Account)
		if err != nil {
			return nil, err
		}
		accountID = acct.ID
		accountHandle = acct.Handle
	}

	flows, err := svc.ListFlows(ctx, principal, accountID)
	if err != nil {
		return nil, err
	}
	if flows == nil {
		flows = []crm.Flow{}
	}
	return Result{
		Structured: crmFlowListOutput{
			Account: accountHandle,
			Flows:   flows,
		},
	}, nil
}

// HandleIGDMFlowSimulate handles ig_dm_flow_simulate (ClassLocal, 0 external calls).
func (h *CRMHandlers) HandleIGDMFlowSimulate(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("ig_dm_flow_simulate"); err != nil {
		return nil, err
	}
	parsed, err := tools.ParseIGDMFlowSimulate(call.Args)
	if err != nil {
		return nil, err
	}

	var (
		flow crm.Flow
		dag  crm.DAG
	)
	if parsed.DAG != nil {
		flow = crm.Flow{
			ID:            "sim_inline",
			AccountID:     "sim_account",
			TriggerKind:   parsed.TriggerKind,
			TriggerConfig: parsed.TriggerConfig,
			EntryNodeID:   parsed.EntryNodeID,
			CurrentVersion: 1,
		}
		dag = *parsed.DAG
	} else {
		svc, err := h.requireService()
		if err != nil {
			return nil, err
		}
		_, principal := h.principalFor(ctx)
		flow, dag, err = svc.GetFlow(ctx, principal, parsed.FlowID)
		if err != nil {
			return nil, err
		}
	}

	simRes, err := crm.SimulateFlow(flow, dag, parsed.Events, h.srv.now())
	if err != nil {
		return nil, err
	}
	return Result{Structured: simRes}, nil
}

// HandleIGDMFlowDelete handles ig_dm_flow_delete (ClassDestructive, human-only confirmation).
func (h *CRMHandlers) HandleIGDMFlowDelete(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("ig_dm_flow_delete"); err != nil {
		return nil, err
	}
	svc, err := h.requireService()
	if err != nil {
		return nil, err
	}
	parsed, err := tools.ParseIGDMFlowDelete(call.Args)
	if err != nil {
		return nil, err
	}

	meta, principal := h.principalFor(ctx)
	intent := map[string]any{
		"action":      "flow_delete",
		"flow_id":     parsed.FlowID,
		"destructive": true,
	}
	prevBytes, _ := json.Marshal(intent)
	sum := sha256.Sum256(prevBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	preview := string(prevBytes)

	if parsed.DryRun || h.srv.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (ig_dm_flow_delete): %s", preview),
			Structured: crmFlowDeleteOutput{
				FlowID:        parsed.FlowID,
				Phase:         "DRY_RUN",
				PreviewText:   preview,
				PayloadDigest: digest,
			},
		}, nil
	}

	return h.runConfirmedAction(ctx, call, meta, principal, confirm.ClassDestructive, preview, digest,
		func(opID, channel string) (Reply, error) {
			deleted, cancelled, err := svc.DeleteFlow(ctx, principal, parsed.FlowID)
			if err != nil {
				return nil, err
			}
			if h.srv.opts.Audit != nil {
				_, _ = h.srv.opts.Audit.Append(ctx, audit.Entry{
					At:          h.srv.now(),
					PrincipalID: principal,
					Actor:       ops.HumanActor(principal),
					Action:      crm.ActFlowDelete,
					Target:      parsed.FlowID,
					OpID:        opID,
					Detail: map[string]any{
						"flow_id":            parsed.FlowID,
						"deleted":            deleted,
						"sessions_cancelled": cancelled,
					},
				})
			}
			return Result{
				Structured: crmFlowDeleteOutput{
					OpID:              opID,
					FlowID:            parsed.FlowID,
					Phase:             "COMMITTED",
					ConfirmChannel:    channel,
					Deleted:           deleted,
					SessionsCancelled: cancelled,
				},
			}, nil
		},
		func(opID string) Reply {
			return Result{
				Structured: crmFlowDeleteOutput{
					OpID:   opID,
					FlowID: parsed.FlowID,
					Phase:  string(domain.CANCELLED),
				},
			}
		},
	)
}

// HandleCRMLeadsList handles crm_leads_list (ClassRead).
func (h *CRMHandlers) HandleCRMLeadsList(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("crm_leads_list"); err != nil {
		return nil, err
	}
	svc, err := h.requireService()
	if err != nil {
		return nil, err
	}
	parsed, err := tools.ParseCRMLeadsList(call.Args)
	if err != nil {
		return nil, err
	}

	_, principal := h.principalFor(ctx)
	var accountID, accountHandle string
	if parsed.Account != "" {
		acct, err := h.srv.resolveIGAccountOnly(ctx, principal, parsed.Account)
		if err != nil {
			return nil, err
		}
		accountID = acct.ID
		accountHandle = acct.Handle
	}

	filter := crm.ContactListFilter{
		PrincipalID:  principal,
		AccountID:    accountID,
		Tag:          parsed.Tag,
		HasEmail:     parsed.HasEmail,
		ConsentOnly:  parsed.ConsentOnly,
		IncludeEmail: parsed.IncludeEmail,
		Limit:        parsed.Limit,
		Cursor:       parsed.Cursor,
		Actor:        ops.ActorAgent,
		Format:       parsed.Format,
	}

	if parsed.Format == "csv" {
		csvText, count, err := svc.ExportContactsCSV(ctx, filter)
		if err != nil {
			return nil, err
		}
		return Result{
			Text: csvText,
			Structured: crmLeadsListOutput{
				Account: accountHandle,
				Format:  "csv",
				Count:   count,
				CSV:     csvText,
			},
		}, nil
	}

	page, err := svc.ListContacts(ctx, filter)
	if err != nil {
		return nil, err
	}
	return Result{
		Structured: crmLeadsListOutput{
			Account:    accountHandle,
			Format:     "json",
			Count:      len(page.Contacts),
			Contacts:   page.Contacts,
			NextCursor: page.NextCursor,
		},
	}, nil
}

// HandleCRMLeadDelete handles crm_lead_delete (ClassDestructive, human-only confirmation).
func (h *CRMHandlers) HandleCRMLeadDelete(ctx context.Context, call Call) (Reply, error) {
	if err := h.requireActive("crm_lead_delete"); err != nil {
		return nil, err
	}
	svc, err := h.requireService()
	if err != nil {
		return nil, err
	}
	parsed, err := tools.ParseCRMLeadDelete(call.Args)
	if err != nil {
		return nil, err
	}

	meta, principal := h.principalFor(ctx)
	intent := map[string]any{
		"action":       "gdpr_erase_contact",
		"contact_id":   parsed.ContactID,
		"destructive":  true,
		"irreversible": true,
	}
	prevBytes, _ := json.Marshal(intent)
	sum := sha256.Sum256(prevBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	preview := string(prevBytes)

	if parsed.DryRun || h.srv.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (crm_lead_delete): %s", preview),
			Structured: crmLeadDeleteOutput{
				ContactID:     parsed.ContactID,
				Phase:         "DRY_RUN",
				PreviewText:   preview,
				PayloadDigest: digest,
			},
		}, nil
	}

	return h.runConfirmedAction(ctx, call, meta, principal, confirm.ClassDestructive, preview, digest,
		func(opID, channel string) (Reply, error) {
			receipt, err := svc.EraseContactGDPR(ctx, principal, parsed.ContactID, ops.HumanActor(principal))
			if err != nil {
				return nil, err
			}
			return Result{
				Structured: crmLeadDeleteOutput{
					OpID:             opID,
					ContactID:        receipt.ContactID,
					Phase:            "COMMITTED",
					ConfirmChannel:   channel,
					SessionsScrubbed: receipt.SessionsScrubbed,
					OutboxCancelled:  receipt.OutboxCancelled,
					ErasedAt:         receipt.ErasedAt,
				},
			}, nil
		},
		func(opID string) Reply {
			return Result{
				Structured: crmLeadDeleteOutput{
					OpID:      opID,
					ContactID: parsed.ContactID,
					Phase:     string(domain.CANCELLED),
				},
			}
		},
	)
}

func (h *CRMHandlers) runConfirmedAction(
	ctx context.Context,
	call Call,
	meta callMeta,
	principal string,
	class confirm.Class,
	preview string,
	digest string,
	onProceed func(opID, channel string) (Reply, error),
	onCancel func(opID string) Reply,
) (Reply, error) {
	if h.srv.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation gate is not configured")
	}

	isRoundTwo := call.Responses != nil || call.State != ""
	now := h.srv.now()
	gateIn := confirm.GateInput{
		Class:           class,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(h.srv.opts.Config.Mode),
		ToolCodeEnabled: h.srv.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		opID := idgen.NewULID(h.srv.opts.Clock, nil).New("op")
		gateIn.Op = confirm.OpMeta{
			ID:        opID,
			Digest:    digest,
			Principal: principal,
			Preview:   preview,
			ExpiresAt: now.Add(10 * time.Minute),
		}
		gateDec := h.srv.opts.Gate.Decide(gateIn)
		h.srv.recordIGGateAudit(ctx, principal, ops.ActorAgent, opID, class, gateDec)

		switch d := gateDec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Proceed:
			return onProceed(opID, string(d.Approval.Channel()))
		case confirm.Deny:
			return nil, d.Err()
		case confirm.Pending:
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel", "channel": string(d.Channel)},
				errs.WithHint("This CRM action requires interactive human confirmation via MRTR or elicitation."),
			)
		default:
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	opID, ok := peekStateOpID(call.State)
	if !ok {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state is invalid")
	}
	gateIn.Op = confirm.OpMeta{
		ID:        opID,
		Digest:    digest,
		Principal: principal,
		Preview:   preview,
		ExpiresAt: now.Add(10 * time.Minute),
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	gateDec := h.srv.opts.Gate.Decide(gateIn)
	h.srv.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, class, gateDec)

	switch d := gateDec.(type) {
	case confirm.Proceed:
		return onProceed(opID, string(d.Approval.Channel()))
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			return onCancel(opID), nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}
