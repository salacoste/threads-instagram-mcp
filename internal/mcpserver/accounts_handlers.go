package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
)

type accountsConnectArgs struct {
	Toolsets []string `json:"toolsets"`
}

type accountsConnectOutput struct {
	AuthorizeURL string   `json:"authorize_url"`
	ExpiresAt    string   `json:"expires_at"`
	Scopes       []string `json:"scopes"`
}

func (s *Server) handleAccountsConnect(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Connector == nil {
		return nil, errs.New(errs.CodeUnavailable, "account connector is not configured")
	}
	var args accountsConnectArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal

	// Round 2 after modern URL elicitation: return the echoed authorization metadata.
	if call.Responses != nil {
		var out accountsConnectOutput
		if call.State != "" {
			_ = json.Unmarshal([]byte(call.State), &out)
		}
		if out.Scopes == nil {
			out.Scopes = []string{}
		}
		return Result{
			Text:       "Authorization flow completed. Call accounts_list to verify your connected account.",
			Structured: out,
		}, nil
	}

	toolsets := args.Toolsets
	if len(toolsets) == 0 {
		toolsets = s.effectiveToolsets
	}

	res, err := s.opts.Connector.StartConnect(ctx, principal, toolsets)
	if err != nil {
		return nil, err
	}

	scopes := res.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	out := accountsConnectOutput{
		AuthorizeURL: res.AuthorizeURL,
		ExpiresAt:    res.ExpiresAt.UTC().Format(time.RFC3339),
		Scopes:       scopes,
	}

	s.recordAudit(ctx, audit.Entry{
		PrincipalID: principal,
		Actor:       ops.ActorAgent,
		Action:      audit.ActAccountConnect,
		Target:      principal,
		Detail: map[string]any{
			"stage":  "start",
			"scopes": scopes,
		},
	})

	if meta.era == EraModern && meta.hasURLElicitation {
		stateBytes, _ := json.Marshal(out)
		return NeedInput{
			Form: Form{
				Message:       "Open the Meta Threads authorization URL to connect your account.",
				URL:           res.AuthorizeURL,
				ElicitationID: res.State,
			},
			State: string(stateBytes),
		}, nil
	}

	return Result{
		Text:       fmt.Sprintf("Open this URL to connect your Threads account (expires %s): %s", out.ExpiresAt, out.AuthorizeURL),
		Structured: out,
	}, nil
}

type accountListItem struct {
	AccountID      string        `json:"account_id"`
	Handle         string        `json:"handle"`
	Platform       string        `json:"platform"`
	AuthProfile    string        `json:"auth_profile"`
	Status         string        `json:"status"`
	IsDefault      bool          `json:"is_default"`
	TokenExpiresAt string        `json:"token_expires_at,omitempty"`
	GrantExpiresAt string        `json:"grant_expires_at,omitempty"`
	MissingScopes  []string      `json:"missing_scopes"`
	Warnings       []diagWarning `json:"warnings"`
}

type accountsListOutput struct {
	Items []accountListItem `json:"items"`
}

func (s *Server) buildAccountsList(ctx context.Context, principal string) (accountsListOutput, error) {
	if s.opts.Accounts == nil {
		return accountsListOutput{}, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	accts, err := s.opts.Accounts.List(ctx, principal)
	if err != nil {
		return accountsListOutput{}, err
	}
	now := s.now()
	items := make([]accountListItem, 0, len(accts))
	for _, a := range accts {
		missing := a.MissingScopes
		if missing == nil {
			missing = []string{}
		}
		rawWarnings := accounts.AccountWarnings(a, now)
		ws := make([]diagWarning, 0, len(rawWarnings))
		for _, w := range rawWarnings {
			ws = append(ws, diagWarning{
				Code:    w.Code,
				Account: w.Account,
				Message: w.Message,
				Hint:    w.Hint,
				Details: w.Details,
			})
		}
		item := accountListItem{
			AccountID:     a.ID,
			Handle:        a.Handle,
			Platform:      a.Platform,
			AuthProfile:   a.AuthProfile,
			Status:        a.Status,
			IsDefault:     a.IsDefault,
			MissingScopes: missing,
			Warnings:      ws,
		}
		if !a.TokenExpiresAt.IsZero() {
			item.TokenExpiresAt = a.TokenExpiresAt.UTC().Format(time.RFC3339)
		}
		if !a.GrantExpiresAt.IsZero() {
			item.GrantExpiresAt = a.GrantExpiresAt.UTC().Format(time.RFC3339)
		}
		items = append(items, item)
	}
	return accountsListOutput{Items: items}, nil
}

func (s *Server) handleAccountsList(ctx context.Context, _ Call) (Reply, error) {
	principal := callMetaFrom(ctx).principal
	out, err := s.buildAccountsList(ctx, principal)
	if err != nil {
		return nil, err
	}
	return Result{Structured: out}, nil
}

type accountsSetDefaultArgs struct {
	Account string `json:"account"`
}

type accountsSetDefaultOutput struct {
	AccountID string `json:"account_id"`
	Handle    string `json:"handle"`
	Platform  string `json:"platform"`
	IsDefault bool   `json:"is_default"`
}

func (s *Server) handleAccountsSetDefault(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Accounts == nil {
		return nil, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	var args accountsSetDefaultArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Account) == "" {
		return nil, errs.InvalidArgument("account", "account is required")
	}
	principal := callMetaFrom(ctx).principal
	acct, err := s.opts.Accounts.SetDefault(ctx, principal, args.Account)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, accounts.AccountsResourceURI)
	return Result{
		Structured: accountsSetDefaultOutput{
			AccountID: acct.ID,
			Handle:    acct.Handle,
			Platform:  acct.Platform,
			IsDefault: acct.IsDefault,
		},
	}, nil
}

type accountsDisconnectArgs struct {
	Account string `json:"account"`
}

type accountsDisconnectOutput struct {
	OpID        string `json:"op_id"`
	Phase       string `json:"phase"`
	AccountID   string `json:"account_id,omitempty"`
	Handle      string `json:"handle,omitempty"`
	Status      string `json:"status,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Channel     string `json:"channel,omitempty"`
	ApprovalURL string `json:"approval_url,omitempty"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

func (s *Server) handleAccountsDisconnect(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Accounts == nil || s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "account disconnect confirmation services are not configured")
	}
	var args accountsDisconnectArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	accountArg := strings.TrimSpace(args.Account)
	if accountArg == "" {
		return nil, errs.InvalidArgument("account", "account is required")
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	isRoundTwo := call.Responses != nil || call.State != ""

	ref, err := s.opts.Accounts.Resolve(ctx, principal, accountArg)
	if err != nil {
		if isRoundTwo {
			if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
				return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation arguments do not match any connected account")
			}
		}
		return nil, err
	}

	intent := domain.DisconnectIntent{
		Account:   ref.Handle,
		AccountID: ref.ID,
	}
	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("account", err.Error())
	}
	preview := fmt.Sprintf("Disconnect @%s and delete its stored tokens from this server.", ref.Handle)
	if s.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (accounts_disconnect): %s", preview),
			Structured: accountsDisconnectOutput{
				OpID:      "",
				Phase:     "DRY_RUN",
				AccountID: ref.ID,
				Handle:    ref.Handle,
			},
		}, nil
	}

	now := s.now()
	gateIn := confirm.GateInput{
		Class:           confirm.ClassDestructive,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		op, err := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: ref.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if err != nil {
			return nil, err
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordGateAudit(ctx, principal, ops.ActorAgent, op.ID, dec)

		switch d := dec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Deny:
			return nil, d.Err()
		case confirm.Pending:
			if d.Channel == confirm.ChannelApprovalLink && s.opts.LinkIssuer != nil {
				_, approvalURL, expiresAt, linkErr := s.opts.LinkIssuer.Issue(ctx, op)
				if linkErr != nil {
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "approval_link_failed")
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve disconnect operation %s (expires %s): %s\nPoll operation_get or subscribe to %s for updates.", op.ID, expStr, approvalURL, ops.OperationResourceURI(op.ID)),
					Structured: accountsDisconnectOutput{
						OpID:        op.ID,
						Phase:       string(op.Phase),
						Channel:     string(confirm.ChannelApprovalLink),
						ApprovalURL: approvalURL,
						ExpiresAt:   expStr,
					},
				}, nil
			}
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"destructive_requires_human",
				errs.WithDetails{"reason": "destructive_requires_human"},
				errs.WithHint("destructive operations require human confirmation via an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Proceed:
			return s.finishDisconnect(ctx, principal, ref, d.Approval)
		default:
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: peek op_id to verify single-use PREPARED state, then let confirm.Gate
	// cryptographically verify requestState HMAC, expiry, digest, and principal.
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
		Preview:   preview,
	}
	if opView.ExpiresAt != nil {
		gateIn.Op.ExpiresAt = opView.ExpiresAt.UTC()
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	dec := s.opts.Gate.Decide(gateIn)
	s.recordGateAudit(ctx, principal, ops.HumanActor(principal), opID, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishDisconnect(ctx, principal, ref, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: accountsDisconnectOutput{
					OpID:   rejOp.ID,
					Phase:  string(rejOp.Phase),
					Reason: "rejected_by_human",
				},
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishDisconnect(ctx context.Context, principal string, ref domain.AccountRef, approval confirm.Approval) (Reply, error) {
	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	discAcct, err := s.opts.Accounts.Disconnect(ctx, principal, ref.ID)
	if err != nil {
		return nil, err
	}
	if st, stErr := s.intelStore(); stErr == nil {
		_, _ = st.PauseByAccount(ctx, discAcct.ID)
	}
	s.notifyResourceUpdated(ctx, accounts.AccountsResourceURI)

	s.recordAudit(ctx, audit.Entry{
		PrincipalID: principal,
		Actor:       ops.HumanActor(principal),
		Action:      audit.ActAccountDisconnect,
		Target:      discAcct.ID,
		OpID:        approvedOp.ID,
		Detail: map[string]any{
			"account_id": discAcct.ID,
			"handle":     discAcct.Handle,
			"channel":    approval.Channel(),
		},
	})

	return Result{
		Structured: accountsDisconnectOutput{
			OpID:      approvedOp.ID,
			Phase:     string(approvedOp.Phase),
			AccountID: discAcct.ID,
			Handle:    discAcct.Handle,
			Status:    discAcct.Status,
		},
	}, nil
}

func (s *Server) recordGateAudit(ctx context.Context, principal, actor, opID string, dec confirm.GateDecision) {
	detail := map[string]any{
		"decision": string(dec.Kind()),
	}
	switch d := dec.(type) {
	case confirm.Proceed:
		detail["channel"] = d.Approval.Channel()
		if s.opts.Metrics != nil {
			s.opts.Metrics.GateDecision(d.Approval.Channel(), "approved")
		}
	case confirm.NeedInput:
		detail["channel"] = string(d.Channel)
	case confirm.Pending:
		detail["channel"] = string(d.Channel)
	case confirm.Deny:
		detail["reason"] = d.Reason
		detail["code"] = string(d.Code)
		if s.opts.Metrics != nil {
			outcome := "denied"
			if d.Reason == "rejected_by_human" {
				outcome = "rejected"
			}
			s.opts.Metrics.GateDecision("none", outcome)
		}
	}
	s.recordAudit(ctx, audit.Entry{
		PrincipalID: principal,
		Actor:       actor,
		Action:      audit.ActGateDecision,
		Target:      opID,
		OpID:        opID,
		Detail:      detail,
	})
}

func mapElicitResponse(resp *Responses) *confirm.Responses {
	if resp == nil {
		return nil
	}
	switch resp.Action {
	case "decline", "cancel":
		return &confirm.Responses{Decision: "reject"}
	case "accept":
		if resp.Content != nil {
			if dec, ok := resp.Content["decision"].(string); ok {
				return &confirm.Responses{Decision: dec}
			}
		}
		// Missing decision field must NEVER default to approve (STORY-05-06).
		return &confirm.Responses{Decision: ""}
	default:
		return &confirm.Responses{Decision: ""}
	}
}

// peekStateOpID extracts the unverified op_id prefix from a confirm.StateCodec wire token
// so the handler can verify single-use op state before confirm.Gate performs cryptographic
// HMAC, expiry, digest, and principal validation.
func peekStateOpID(state string) (string, bool) {
	if state == "" || strings.ContainsAny(state, "\r\n") {
		return "", false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(state)
	if err != nil || len(raw) < 1+4 {
		return "", false
	}
	if raw[0] != 0x01 {
		return "", false
	}
	n := binary.BigEndian.Uint32(raw[1:5])
	if n == 0 || uint64(5)+uint64(n) > uint64(len(raw)) {
		return "", false
	}
	return string(raw[5 : 5+n]), true
}
