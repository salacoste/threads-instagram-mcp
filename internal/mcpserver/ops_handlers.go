package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
)

type jobFinder interface {
	FindByPayloadSubstr(ctx context.Context, kind jobs.Kind, substr string) ([]jobs.Record, error)
}

type operationJobView struct {
	ID    string `json:"id"`
	State string `json:"state"`
	RunAt string `json:"run_at"`
}

type operationGetOutput struct {
	OpID           string            `json:"op_id"`
	Kind           string            `json:"kind"`
	Account        string            `json:"account"`
	Phase          domain.Phase      `json:"phase"`
	ConfirmChannel string            `json:"confirm_channel,omitempty"`
	PreviewText    string            `json:"preview_text"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
	ScheduledAt    string            `json:"scheduled_at,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	MediaID        string            `json:"media_id,omitempty"`
	Permalink      string            `json:"permalink,omitempty"`
	Job            *operationJobView `json:"job,omitempty"`
	Error          json.RawMessage   `json:"error,omitempty"`
	Events         []ops.OpEventView `json:"events"`
}

type operationGetArgs struct {
	OpID string `json:"op_id"`
}

func (s *Server) handleOperationGet(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Ops == nil {
		return nil, errs.New(errs.CodeUnavailable, "operations service is not configured")
	}
	var args operationGetArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	opID := strings.TrimSpace(args.OpID)
	if opID == "" {
		return nil, errs.InvalidArgument("op_id", "op_id is required")
	}

	principal := callMetaFrom(ctx).principal
	view, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, err
	}

	out := operationGetOutput{
		OpID:           view.OpID,
		Kind:           view.Kind,
		Account:        view.Account,
		Phase:          view.Phase,
		ConfirmChannel: view.ConfirmChannel,
		PreviewText:    view.PreviewText,
		ExpiresAt:      view.ExpiresAt,
		CreatedAt:      view.CreatedAt,
		UpdatedAt:      view.UpdatedAt,
		MediaID:        view.MediaID,
		Permalink:      view.Permalink,
		Error:          view.Error,
		Events:         view.Events,
	}

	var hasScheduledAt bool
	if s.opts.DB != nil {
		if rawOp, getErr := s.opts.DB.Operations().Get(ctx, opID); getErr == nil && !rawOp.ScheduledAt.IsZero() {
			out.ScheduledAt = rawOp.ScheduledAt.UTC().Format(time.RFC3339)
			hasScheduledAt = true
		}
	}

	if (view.Phase == domain.SCHEDULED || hasScheduledAt) && s.opts.Jobs != nil {
		if finder, ok := s.opts.Jobs.(jobFinder); ok {
			if recs, findErr := finder.FindByPayloadSubstr(ctx, jobs.KindPublishScheduled, opID); findErr == nil {
				for i := len(recs) - 1; i >= 0; i-- {
					rec := recs[i]
					var payload ops.ScheduledJobPayload
					if json.Unmarshal(rec.PayloadJSON, &payload) == nil && payload.OpID == opID {
						out.Job = &operationJobView{
							ID:    string(rec.ID),
							State: string(rec.State),
							RunAt: rec.RunAt.UTC().Format(time.RFC3339),
						}
						break
					}
				}
			}
		}
	}

	return Result{Structured: out}, nil
}

type operationsListArgs struct {
	Phase   []string `json:"phase"`
	Account string   `json:"account"`
	Since   string   `json:"since"`
	Until   string   `json:"until"`
	Limit   *int     `json:"limit"`
	Cursor  string   `json:"cursor"`
}

func (s *Server) handleOperationsList(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Ops == nil {
		return nil, errs.New(errs.CodeUnavailable, "operations service is not configured")
	}
	var args operationsListArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	phases := make([]domain.Phase, 0, len(args.Phase))
	for i, raw := range args.Phase {
		p, err := domain.ParsePhase(strings.TrimSpace(raw))
		if err != nil {
			return nil, errs.InvalidArgument(fmt.Sprintf("phase[%d]", i), fmt.Sprintf("unknown phase %q", raw))
		}
		phases = append(phases, p)
	}

	since, err := parseRFC3339Arg("since", args.Since)
	if err != nil {
		return nil, err
	}
	until, err := parseRFC3339Arg("until", args.Until)
	if err != nil {
		return nil, err
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return nil, errs.InvalidArgument("since", "since must not be after until")
	}

	limit := 0
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > ops.MaxListLimit {
			return nil, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", ops.MaxListLimit))
		}
		limit = *args.Limit
	}

	principal := callMetaFrom(ctx).principal
	page, err := s.opts.Ops.List(ctx, principal, ops.ListFilter{
		Phases:  phases,
		Account: strings.TrimSpace(args.Account),
		Since:   since,
		Until:   until,
		Limit:   limit,
		Cursor:  args.Cursor,
	})
	if err != nil {
		return nil, err
	}
	return Result{Structured: page}, nil
}

type operationCancelArgs struct {
	OpID   string `json:"op_id"`
	Reason string `json:"reason"`
}

type operationCancelOutput struct {
	OpID        string `json:"op_id"`
	Kind        string `json:"kind"`
	Account     string `json:"account"`
	Phase       string `json:"phase"`
	PreviewText string `json:"preview_text"`
}

func (s *Server) handleOperationCancel(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Ops == nil {
		return nil, errs.New(errs.CodeUnavailable, "operations service is not configured")
	}
	var args operationCancelArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	opID := strings.TrimSpace(args.OpID)
	if opID == "" {
		return nil, errs.InvalidArgument("op_id", "op_id is required")
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		reason = "cancelled_by_agent"
	}

	principal := callMetaFrom(ctx).principal
	var (
		op  domain.Operation
		err error
	)
	if sched, ok := s.opts.Jobs.(*jobs.Scheduler); ok && sched != nil {
		op, err = s.opts.Ops.CancelScheduled(ctx, principal, opID, ops.ActorAgent, reason, sched)
	} else {
		op, err = s.opts.Ops.CancelForPrincipal(ctx, principal, opID, ops.ActorAgent, reason)
	}
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

	return Result{
		Structured: operationCancelOutput{
			OpID:        op.ID,
			Kind:        op.Kind,
			Account:     op.AccountID,
			Phase:       string(op.Phase),
			PreviewText: op.PreviewText,
		},
	}, nil
}

type operationConfirmArgs struct {
	OpID string `json:"op_id"`
	Code string `json:"code"`
}

type operationConfirmOutput struct {
	OpID           string                   `json:"op_id"`
	Kind           string                   `json:"kind"`
	Account        string                   `json:"account"`
	Phase          string                   `json:"phase"`
	ConfirmChannel string                   `json:"confirm_channel"`
	MediaID        string                   `json:"media_id,omitempty"`
	Permalink      string                   `json:"permalink,omitempty"`
	ScheduledAt    string                   `json:"scheduled_at,omitempty"`
	JobID          string                   `json:"job_id,omitempty"`
	Links          []publish.ChainLinkState `json:"links,omitempty"`
	Error          json.RawMessage          `json:"error,omitempty"`
}

func (s *Server) handleOperationConfirm(ctx context.Context, call Call) (Reply, error) {
	if s.opts.Ops == nil {
		return nil, errs.New(errs.CodeUnavailable, "operations service is not configured")
	}
	var args operationConfirmArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	opID := strings.TrimSpace(args.OpID)
	if opID == "" {
		return nil, errs.InvalidArgument("op_id", "op_id is required")
	}
	if strings.TrimSpace(args.Code) == "" {
		return nil, errs.InvalidArgument("code", "confirmation code is required")
	}

	principal := callMetaFrom(ctx).principal

	// Enforce principal isolation and destructive denial before verifying any code.
	view, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, err
	}
	opKind := domain.Kind(view.Kind)
	opClass := ops.KindClass(opKind)
	if s.opts.DB != nil && opKind == domain.KindIGBatchCommentActions {
		if rawOp, getErr := s.opts.DB.Operations().Get(ctx, opID); getErr == nil {
			opClass = ops.OperationClass(rawOp)
		}
	}
	if opClass == confirm.ClassDestructive {
		return nil, errs.New(
			errs.CodeConfirmationDenied,
			"destructive_requires_human",
			errs.WithDetails{"reason": "destructive_requires_human"},
			errs.WithHint("destructive operations require human confirmation via an MCP client with MRTR or elicitation form support"),
		)
	}
	if s.isDryRun() {
		return Result{
			Text: fmt.Sprintf("DRY_RUN (operation_confirm): would confirm operation %s (%s)", opID, view.Kind),
			Structured: operationConfirmOutput{
				OpID:           opID,
				Kind:           view.Kind,
				Account:        view.Account,
				Phase:          "DRY_RUN",
				ConfirmChannel: string(confirm.ChannelToolCode),
			},
		}, nil
	}

	mode := confirm.Mode(s.opts.Config.Mode)
	if mode != confirm.ModeLocal || !s.opts.ToolCodeEnabled {
		return nil, errs.New(
			errs.CodeConfirmationDenied,
			"tool_code confirmation requires local mode with confirm.tool_code=true",
			errs.WithDetails{"reason": "tool_code_disabled"},
		)
	}

	// Wave 2/3 path: when Executor and Codes are configured and op metadata is available,
	// verify the code to obtain the unforgeable confirm.Approval, approve (and schedule or execute) it.
	if s.opts.Executor != nil && s.opts.Codes != nil && ops.KindClass(opKind) == confirm.ClassWrite {
		if opMeta, ok := s.lookupOpMeta(ctx, principal, opID); ok {
			approval, verifyErr := s.opts.Codes.Verify(ctx, opMeta, args.Code)
			if verifyErr != nil {
				return nil, verifyErr
			}
			var rawSchedAt time.Time
			if s.opts.DB != nil {
				if rawOp, getErr := s.opts.DB.Operations().Get(ctx, opID); getErr == nil {
					rawSchedAt = rawOp.ScheduledAt
				}
			}
			if !rawSchedAt.IsZero() && s.opts.StateCodec != nil && s.opts.Jobs != nil {
				schedOp, jobID, schedErr := s.opts.Ops.Schedule(ctx, approval, rawSchedAt.UTC(), s.opts.StateCodec, s.opts.Jobs)
				if schedErr != nil {
					return nil, schedErr
				}
				s.forgetOpMeta(opID)
				s.notifyResourceUpdated(ctx, ops.OperationResourceURI(schedOp.ID))
				s.recordAudit(ctx, audit.Entry{
					PrincipalID: principal,
					Actor:       ops.HumanActor(principal),
					Action:      audit.ActGateDecision,
					Target:      schedOp.ID,
					OpID:        schedOp.ID,
					Detail: map[string]any{
						"decision": string(confirm.DecisionProceed),
						"channel":  string(confirm.ChannelToolCode),
					},
				})
				if s.opts.Metrics != nil {
					s.opts.Metrics.GateDecision(string(confirm.ChannelToolCode), "approved")
				}
				return Result{
					Structured: operationConfirmOutput{
						OpID:           schedOp.ID,
						Kind:           schedOp.Kind,
						Account:        schedOp.AccountID,
						Phase:          string(schedOp.Phase),
						ConfirmChannel: schedOp.ConfirmChannel,
						ScheduledAt:    schedOp.ScheduledAt.UTC().Format(time.RFC3339),
						JobID:          string(jobID),
					},
				}, nil
			}
			approvedOp, approveErr := s.opts.Ops.Approve(ctx, approval)
			if approveErr != nil {
				return nil, approveErr
			}
			s.forgetOpMeta(opID)
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
			s.recordAudit(ctx, audit.Entry{
				PrincipalID: principal,
				Actor:       ops.HumanActor(principal),
				Action:      audit.ActGateDecision,
				Target:      approvedOp.ID,
				OpID:        approvedOp.ID,
				Detail: map[string]any{
					"decision": string(confirm.DecisionProceed),
					"channel":  string(confirm.ChannelToolCode),
				},
			})

			execOp, execErr := s.opts.Executor.Execute(ctx, approval)
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
			if execErr != nil {
				return nil, execErr
			}
			out := operationConfirmOutput{
				OpID:           execOp.ID,
				Kind:           execOp.Kind,
				Account:        execOp.AccountID,
				Phase:          string(execOp.Phase),
				ConfirmChannel: execOp.ConfirmChannel,
				MediaID:        execOp.MediaID,
				Permalink:      execOp.Permalink,
			}
			if domain.Kind(execOp.Kind) == domain.KindChain {
				if links, lErr := publish.ParseChainLinks(execOp); lErr == nil && len(links) > 0 {
					out.Links = links
				}
			}
			if execOp.ErrorJSON != "" {
				out.Error = json.RawMessage(execOp.ErrorJSON)
			}
			return Result{Structured: out}, nil
		}
	}

	op, err := s.opts.Ops.ConfirmWithCode(ctx, principal, opID, args.Code, mode, s.opts.ToolCodeEnabled)
	if err != nil {
		return nil, err
	}
	s.forgetOpMeta(opID)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))
	s.recordAudit(ctx, audit.Entry{
		PrincipalID: principal,
		Actor:       ops.HumanActor(principal),
		Action:      audit.ActGateDecision,
		Target:      op.ID,
		OpID:        op.ID,
		Detail: map[string]any{
			"decision": string(confirm.DecisionProceed),
			"channel":  string(confirm.ChannelToolCode),
		},
	})

	// Never include the confirmation code in the result (STORY-05-07 AC2).
	return Result{
		Structured: operationConfirmOutput{
			OpID:           op.ID,
			Kind:           op.Kind,
			Account:        op.AccountID,
			Phase:          string(op.Phase),
			ConfirmChannel: op.ConfirmChannel,
		},
	}, nil
}
