package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

const (
	actAutoDMRuleSet    = "autodm.rule_set"
	actAutoDMRuleDelete = "autodm.rule_delete"
)

type igAutoDMRuleView struct {
	ID                   string   `json:"id"`
	AccountID            string   `json:"account_id"`
	MediaID              string   `json:"media_id"`
	Match                string   `json:"match"`
	Keywords             []string `json:"keywords"`
	Exclude              []string `json:"exclude"`
	DMTemplates          []string `json:"dm_templates"`
	PublicReplyTemplates []string `json:"public_reply_templates"`
	Enabled              bool     `json:"enabled"`
	MatchedCount         int64    `json:"matched_count"`
	SentCount            int64    `json:"sent_count"`
	LastFiredAt          string   `json:"last_fired_at,omitempty"`
	CreatedAt            string   `json:"created_at,omitempty"`
	UpdatedAt            string   `json:"updated_at,omitempty"`
}

func toIGAutoDMRuleView(r webhook.AutoDMRule) igAutoDMRuleView {
	kw := r.Keywords
	if kw == nil {
		kw = []string{}
	}
	excl := r.Exclude
	if excl == nil {
		excl = []string{}
	}
	dmTpls := r.DMTemplates
	if dmTpls == nil {
		dmTpls = []string{}
	}
	replyTpls := r.PublicReplyTemplates
	if replyTpls == nil {
		replyTpls = []string{}
	}
	return igAutoDMRuleView{
		ID:                   r.ID,
		AccountID:            r.AccountID,
		MediaID:              r.MediaID,
		Match:                r.MatchMode,
		Keywords:             kw,
		Exclude:              excl,
		DMTemplates:          dmTpls,
		PublicReplyTemplates: replyTpls,
		Enabled:              r.Enabled,
		MatchedCount:         r.MatchedCount,
		SentCount:            r.SentCount,
		LastFiredAt:          r.LastFiredAt,
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,
	}
}

type igAutoDMRuleSetIntent struct {
	Action               string   `json:"action"`
	AccountID            string   `json:"account_id"`
	RuleID               string   `json:"rule_id,omitempty"`
	MediaID              string   `json:"media_id,omitempty"`
	Match                string   `json:"match,omitempty"`
	Keywords             []string `json:"keywords,omitempty"`
	Exclude              []string `json:"exclude,omitempty"`
	DMTemplates          []string `json:"dm_templates,omitempty"`
	PublicReplyTemplates []string `json:"public_reply_templates,omitempty"`
	Enabled              bool     `json:"enabled"`
}

type igAutoDMRuleSetOutput struct {
	OpID           string            `json:"op_id,omitempty"`
	Account        string            `json:"account,omitempty"`
	Action         string            `json:"action,omitempty"`
	Phase          string            `json:"phase"`
	ConfirmChannel string            `json:"confirm_channel,omitempty"`
	Rule           *igAutoDMRuleView `json:"rule,omitempty"`
	Deleted        bool              `json:"deleted,omitempty"`
	PreviewText    string            `json:"preview_text,omitempty"`
	PayloadDigest  string            `json:"payload_digest,omitempty"`
	PlannedCalls   []string          `json:"planned_calls,omitempty"`
}

type igAutoDMRuleListOutput struct {
	Account string             `json:"account,omitempty"`
	Rules   []igAutoDMRuleView `json:"rules"`
}

func (s *Server) autoDMStore() (*webhook.AutoDMStore, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "autodm store is not configured")
	}
	return webhook.NewAutoDMStore(s.opts.DB, s.opts.Clock, nil), nil
}

func (s *Server) resolveIGAccountOnly(ctx context.Context, principal, accountArg string) (accounts.Account, error) {
	if s.opts.Accounts == nil {
		return accounts.Account{}, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	ref, err := s.opts.Accounts.ResolveInstagram(ctx, principal, accountArg)
	if err != nil {
		return accounts.Account{}, err
	}
	return s.opts.Accounts.Get(ctx, principal, ref.ID)
}

func (s *Server) handleIGAutoDMRuleSet(ctx context.Context, call Call) (Reply, error) {
	if !s.opts.Config.IGDM.AutoDMActive() {
		return nil, errs.New(
			errs.CodeToolDisabled,
			"ig_autodm_rule_set is disabled; start the server with both --enable-ig-dm and --enable-ig-autodm",
			errs.WithHint("Enable Instagram AutoDM with both --enable-ig-dm and --enable-ig-autodm (ig_dm.enabled: true and ig_dm.autodm_enabled: true)."),
		)
	}

	parsed, err := tools.ParseIGAutoDMRuleSet(call.Args)
	if err != nil {
		return nil, err
	}

	st, err := s.autoDMStore()
	if err != nil {
		return nil, err
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	if strings.TrimSpace(principal) == "" {
		principal = s.resolvePrincipal(ctx)
	}

	acct, err := s.resolveIGAccountOnly(ctx, principal, parsed.Account)
	if err != nil {
		return nil, err
	}

	action := "upsert"
	if parsed.Delete {
		action = "delete"
	}

	intent := igAutoDMRuleSetIntent{
		Action:               action,
		AccountID:            acct.ID,
		RuleID:               parsed.RuleID,
		MediaID:              parsed.MediaID,
		Match:                parsed.Match,
		Keywords:             parsed.Keywords,
		Exclude:              parsed.Exclude,
		DMTemplates:          parsed.DMTemplates,
		PublicReplyTemplates: parsed.PublicReplyTemplates,
		Enabled:              parsed.Enabled,
	}
	prevBytes, mErr := json.Marshal(intent)
	if mErr != nil {
		return nil, errs.InvalidArgument("arguments", mErr.Error())
	}
	sum := sha256.Sum256(prevBytes)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	preview := string(prevBytes)

	if parsed.DryRun || s.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (ig_autodm_rule_set): %s", preview),
			Structured: igAutoDMRuleSetOutput{
				Account:       acct.Handle,
				Action:        action,
				Phase:         "DRY_RUN",
				PreviewText:   preview,
				PayloadDigest: digest,
				PlannedCalls:  []string{"local:ig_autodm_rules"},
			},
		}, nil
	}

	if s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "confirmation gate is not configured")
	}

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

	if !isRoundTwo {
		opID := idgen.NewULID(s.opts.Clock, nil).New("op")
		gateIn.Op = confirm.OpMeta{
			ID:        opID,
			Digest:    digest,
			Principal: principal,
			Preview:   preview,
			ExpiresAt: now.Add(10 * time.Minute),
		}
		gateDec := s.opts.Gate.Decide(gateIn)
		s.recordIGGateAudit(ctx, principal, ops.ActorAgent, opID, confirm.ClassWrite, gateDec)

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
			return s.applyIGAutoDMRuleSet(ctx, st, principal, acct, parsed, opID, string(d.Approval.Channel()))
		case confirm.Deny:
			return nil, d.Err()
		case confirm.Pending:
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel", "channel": string(d.Channel)},
				errs.WithHint("ig_autodm_rule_set requires interactive human confirmation via an MCP client with MRTR or elicitation form support"),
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

	gateDec := s.opts.Gate.Decide(gateIn)
	s.recordIGGateAudit(ctx, principal, ops.HumanActor(principal), opID, confirm.ClassWrite, gateDec)

	switch d := gateDec.(type) {
	case confirm.Proceed:
		return s.applyIGAutoDMRuleSet(ctx, st, principal, acct, parsed, opID, string(d.Approval.Channel()))
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			return Result{
				Structured: igAutoDMRuleSetOutput{
					OpID:    opID,
					Account: acct.Handle,
					Action:  action,
					Phase:   string(domain.CANCELLED),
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

func (s *Server) applyIGAutoDMRuleSet(
	ctx context.Context,
	st *webhook.AutoDMStore,
	principal string,
	acct accounts.Account,
	parsed tools.IGAutoDMRuleSetArgs,
	opID string,
	channel string,
) (Reply, error) {
	now := s.now()
	if parsed.Delete {
		deleted, err := st.DeleteRule(ctx, principal, parsed.RuleID)
		if err != nil {
			return nil, err
		}
		if s.opts.Audit != nil {
			_, _ = s.opts.Audit.Append(ctx, audit.Entry{
				At:     now,
				Actor:  ops.HumanActor(principal),
				Action: actAutoDMRuleDelete,
				Target: acct.ID,
				Detail: map[string]any{
					"op_id":   opID,
					"rule_id": parsed.RuleID,
					"deleted": deleted,
				},
			})
		}
		return Result{
			Structured: igAutoDMRuleSetOutput{
				OpID:           opID,
				Account:        acct.Handle,
				Action:         "delete",
				Phase:          "COMMITTED",
				ConfirmChannel: channel,
				Deleted:        deleted,
			},
		}, nil
	}

	saved, err := st.UpsertRule(ctx, webhook.AutoDMRule{
		ID:                   parsed.RuleID,
		PrincipalID:          principal,
		AccountID:            acct.ID,
		MediaID:              parsed.MediaID,
		MatchMode:            parsed.Match,
		Keywords:             parsed.Keywords,
		Exclude:              parsed.Exclude,
		DMTemplates:          parsed.DMTemplates,
		PublicReplyTemplates: parsed.PublicReplyTemplates,
		Enabled:              parsed.Enabled,
	})
	if err != nil {
		return nil, err
	}
	if s.opts.Audit != nil {
		_, _ = s.opts.Audit.Append(ctx, audit.Entry{
			At:     now,
			Actor:  ops.HumanActor(principal),
			Action: actAutoDMRuleSet,
			Target: acct.ID,
			Detail: map[string]any{
				"op_id":    opID,
				"rule_id":  saved.ID,
				"media_id": saved.MediaID,
				"match":    saved.MatchMode,
				"enabled":  saved.Enabled,
			},
		})
	}
	view := toIGAutoDMRuleView(saved)
	return Result{
		Structured: igAutoDMRuleSetOutput{
			OpID:           opID,
			Account:        acct.Handle,
			Action:         "upsert",
			Phase:          "COMMITTED",
			ConfirmChannel: channel,
			Rule:           &view,
		},
	}, nil
}

func (s *Server) handleIGAutoDMRuleList(ctx context.Context, call Call) (Reply, error) {
	if !s.opts.Config.IGDM.AutoDMActive() {
		return nil, errs.New(
			errs.CodeToolDisabled,
			"ig_autodm_rule_list is disabled; start the server with both --enable-ig-dm and --enable-ig-autodm",
			errs.WithHint("Enable Instagram AutoDM with both --enable-ig-dm and --enable-ig-autodm (ig_dm.enabled: true and ig_dm.autodm_enabled: true)."),
		)
	}

	parsed, err := tools.ParseIGAutoDMRuleList(call.Args)
	if err != nil {
		return nil, err
	}

	st, err := s.autoDMStore()
	if err != nil {
		return nil, err
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	if strings.TrimSpace(principal) == "" {
		principal = s.resolvePrincipal(ctx)
	}

	var (
		accountID     string
		accountHandle string
	)
	if parsed.Account != "" {
		acct, err := s.resolveIGAccountOnly(ctx, principal, parsed.Account)
		if err != nil {
			return nil, err
		}
		accountID = acct.ID
		accountHandle = acct.Handle
	}

	rules, err := st.ListRules(ctx, principal, accountID)
	if err != nil {
		return nil, err
	}

	views := make([]igAutoDMRuleView, 0, len(rules))
	for _, r := range rules {
		views = append(views, toIGAutoDMRuleView(r))
	}

	return Result{
		Structured: igAutoDMRuleListOutput{
			Account: accountHandle,
			Rules:   views,
		},
	}, nil
}
