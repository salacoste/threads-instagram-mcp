package confirm

import (
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// Class is the safety class of a tool operation (architecture section 7.1).
type Class string

const (
	ClassRead        Class = "read"
	ClassLocal       Class = "local"
	ClassWrite       Class = "write"
	ClassDestructive Class = "destructive"
)

// Era is the MCP protocol era negotiated for the call.
type Era string

const (
	EraModern Era = "modern"
	EraLegacy Era = "legacy"
)

// ParseEra maps either canonical era names ("modern"/"legacy") or wire protocol
// versions ("2026-07-28"/"2025-11-25") to an Era.
func ParseEra(s string) Era {
	switch s {
	case "modern", "2026-07-28":
		return EraModern
	case "legacy", "2025-11-25":
		return EraLegacy
	default:
		return Era(s)
	}
}

// Transport is the MCP transport carrying the request.
type Transport string

const (
	TransportStdio         Transport = "stdio"
	TransportHTTPStateless Transport = "httpStateless"
	TransportHTTPStateful  Transport = "httpStateful"
)

// Mode is the server deployment mode.
type Mode string

const (
	ModeLocal       Mode = "local"
	ModeLocalDaemon Mode = "local-daemon"
	ModeRemote      Mode = "remote"
)

// Source distinguishes interactive tool calls from scheduled job executions.
type Source string

const (
	SourceInteractive Source = "interactive"
	SourceScheduled   Source = "scheduled"
)

// Channel identifies a human confirmation channel (architecture section 9.1).
type Channel string

const (
	ChannelMRTR         Channel = "mrtr"
	ChannelElicitation  Channel = "elicitation"
	ChannelApprovalLink Channel = "approval_link"
	ChannelToolCode     Channel = "tool_code"
)

// Caps describes the client's interactive form capabilities.
type Caps struct {
	MRTRForm        bool
	ElicitationForm bool
}

// OpMeta carries the immutable operation fields needed by Gate and Codes.
type OpMeta struct {
	ID        string
	Digest    string
	Principal string
	Preview   string
	ExpiresAt time.Time
}

// Responses carries the human's decision submitted on confirmation round two.
type Responses struct {
	Decision string // "approve" or "reject"
}

// GateInput is the pure input to Gate.Decide.
type GateInput struct {
	Class           Class
	Caps            Caps
	Era             Era
	Transport       Transport
	Mode            Mode
	ToolCodeEnabled bool
	Source          Source
	Op              OpMeta
	Now             time.Time

	// Round-two fields (STORY-05-05). Nil / empty on round one.
	Responses    *Responses
	RequestState string
}

// Form describes the read-only preview and approve/reject decision schema shown to the human.
type Form struct {
	Message string         `json:"message"`
	Schema  map[string]any `json:"schema"`
}

// DecisionKind names one branch of the GateDecision sum type.
type DecisionKind string

const (
	DecisionProceed   DecisionKind = "Proceed"
	DecisionNeedInput DecisionKind = "NeedInput"
	DecisionPending   DecisionKind = "Pending"
	DecisionDeny      DecisionKind = "Deny"
)

// GateDecision is the closed sum type returned by Gate.Decide.
//
//sumtype:decl
type GateDecision interface {
	isGateDecision()
	Kind() DecisionKind
}

// Proceed indicates that human confirmation succeeded and carries the minted Approval.
type Proceed struct {
	Approval Approval
}

// NeedInput instructs the caller to present Form to the human and return RequestState on round two.
type NeedInput struct {
	Channel      Channel
	Form         Form
	RequestState string
}

// Pending indicates that confirmation must proceed out-of-band (approval_link or tool_code).
type Pending struct {
	Channel Channel
}

// Deny refuses confirmation with a machine-readable Reason, actionable Hint, and errs.Code.
type Deny struct {
	Reason string
	Hint   string
	Code   errs.Code
}

func (Proceed) isGateDecision()   {}
func (NeedInput) isGateDecision() {}
func (Pending) isGateDecision()   {}
func (Deny) isGateDecision()      {}

// Kind returns DecisionProceed.
func (Proceed) Kind() DecisionKind { return DecisionProceed }

// Kind returns DecisionNeedInput.
func (NeedInput) Kind() DecisionKind { return DecisionNeedInput }

// Kind returns DecisionPending.
func (Pending) Kind() DecisionKind { return DecisionPending }

// Kind returns DecisionDeny.
func (Deny) Kind() DecisionKind { return DecisionDeny }

// Err converts Deny to a domain *errs.Error.
func (d Deny) Err() *errs.Error {
	code := d.Code
	if code == "" {
		code = errs.CodeConfirmationDenied
	}
	opts := []errs.Option{
		errs.WithDetails{"reason": d.Reason},
	}
	if d.Hint != "" {
		opts = append(opts, errs.WithHint(d.Hint))
	}
	return errs.New(code, d.Reason, opts...)
}

const (
	reasonClassNotConfirmable        = "class_not_confirmable"
	reasonUnsupportedTransport       = "unsupported_transport"
	reasonScheduledRequiresApproval  = "scheduled_requires_stored_approval"
	reasonDestructiveRequiresHuman   = "destructive_requires_human"
	reasonNoConfirmationChannel      = "no_confirmation_channel"
	reasonConfirmationMismatch       = "confirmation_mismatch"
	reasonRejectedByHuman            = "rejected_by_human"

	hintClassNotConfirmable = "read and local operations do not use the confirmation gate"
	hintUnsupportedTransport = "legacy MCP protocol (2025-11-25) is unsupported on stateless HTTP; use stdio or stateful HTTP"
	hintScheduledWrite = "scheduled operations require a stored human approval created interactively before scheduling"
	hintDestructiveNoChannel = "destructive operations require human confirmation via an MCP client with MRTR or elicitation form support"
	hintLocalWriteNoChannel = "no confirmation channel available: use an MCP client with MRTR or elicitation form support, or set confirm.tool_code=true for local writes"
	hintDaemonWriteNoChannel = "no confirmation channel available in local-daemon mode: use an MCP client with MRTR or elicitation form support"
	hintMismatch = "confirmation state does not match this operation or has expired; start the operation again and confirm the exact request"
	hintRejected = "operation was rejected by the human"
)

// Gate is the pure confirmation decision function (architecture sections 6 and 9.1).
// It performs no I/O and reads time strictly from GateInput.Now.
type Gate struct {
	codec StateCodec
}

// NewGate builds a Gate that signs and verifies round-trip requestState with stateKey.
func NewGate(stateKey []byte) Gate {
	return Gate{codec: NewStateCodec(stateKey)}
}

// Decide evaluates round one (channel selection) or round two (signed requestState + human decision).
func (g Gate) Decide(in GateInput) GateDecision {
	switch in.Class {
	case ClassWrite, ClassDestructive:
	case ClassRead, ClassLocal:
		return denyDenied(reasonClassNotConfirmable, hintClassNotConfirmable)
	default:
		return denyDenied(reasonClassNotConfirmable, hintClassNotConfirmable)
	}

	switch in.Source {
	case SourceScheduled:
		if in.Class == ClassDestructive {
			return denyDenied(reasonDestructiveRequiresHuman, hintDestructiveNoChannel)
		}
		return denyDenied(reasonScheduledRequiresApproval, hintScheduledWrite)
	case SourceInteractive:
	default:
		return denyDenied(reasonNoConfirmationChannel, hintLocalWriteNoChannel)
	}

	if in.Era == EraLegacy && in.Transport == TransportHTTPStateless {
		return denyDenied(reasonUnsupportedTransport, hintUnsupportedTransport)
	}

	// Round two: human submitted a response or echoed a requestState.
	if in.Responses != nil || in.RequestState != "" {
		return g.decideRoundTwo(in)
	}

	// Round one: channel selection in architecture §9.1 order:
	// mrtr -> elicitation -> approval_link (remote) -> tool_code (local, opt-in, write only) -> deny.
	if ch, ok := formChannel(in); ok {
		return NeedInput{
			Channel:      ch,
			Form:         buildConfirmationForm(in.Op.Preview),
			RequestState: g.codec.Seal(in.Op.ID, in.Op.Digest, in.Op.Principal, in.Op.ExpiresAt),
		}
	}

	switch normalizeMode(in.Mode) {
	case ModeRemote:
		return Pending{Channel: ChannelApprovalLink}
	case ModeLocal:
		if in.ToolCodeEnabled {
			if in.Class == ClassWrite {
				return Pending{Channel: ChannelToolCode}
			}
			return denyDenied(reasonDestructiveRequiresHuman, hintDestructiveNoChannel)
		}
		if in.Class == ClassDestructive {
			return denyDenied(reasonDestructiveRequiresHuman, hintDestructiveNoChannel)
		}
		return denyDenied(reasonNoConfirmationChannel, hintLocalWriteNoChannel)
	case ModeLocalDaemon:
		if in.Class == ClassDestructive {
			return denyDenied(reasonDestructiveRequiresHuman, hintDestructiveNoChannel)
		}
		return denyDenied(reasonNoConfirmationChannel, hintDaemonWriteNoChannel)
	default:
		if in.Class == ClassDestructive {
			return denyDenied(reasonDestructiveRequiresHuman, hintDestructiveNoChannel)
		}
		return denyDenied(reasonNoConfirmationChannel, hintLocalWriteNoChannel)
	}
}

func (g Gate) decideRoundTwo(in GateInput) GateDecision {
	ch, ok := formChannel(in)
	if !ok {
		return denyMismatch()
	}

	claims, err := g.codec.Open(in.RequestState, in.Now)
	if err != nil {
		return denyMismatch()
	}
	if claims.OpID == "" || claims.Digest == "" ||
		claims.OpID != in.Op.ID ||
		claims.Digest != in.Op.Digest ||
		claims.Principal != in.Op.Principal {
		return denyMismatch()
	}

	if in.Responses == nil {
		return denyMismatch()
	}

	switch in.Responses.Decision {
	case "approve":
		return Proceed{
			Approval: newApproval(in.Op.ID, in.Op.Digest, in.Op.Principal, string(ch), in.Now),
		}
	case "reject":
		return denyDenied(reasonRejectedByHuman, hintRejected)
	default:
		return denyMismatch()
	}
}

func formChannel(in GateInput) (Channel, bool) {
	switch in.Era {
	case EraModern:
		if in.Caps.MRTRForm {
			return ChannelMRTR, true
		}
	case EraLegacy:
		if in.Caps.ElicitationForm && (in.Transport == TransportStdio || in.Transport == TransportHTTPStateful) {
			return ChannelElicitation, true
		}
	default:
		return "", false
	}
	return "", false
}

func normalizeMode(m Mode) Mode {
	if string(m) == "daemon" {
		return ModeLocalDaemon
	}
	return m
}

func buildConfirmationForm(preview string) Form {
	return Form{
		Message: preview,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"decision": map[string]any{
					"type": "string",
					"enum": []string{"approve", "reject"},
				},
			},
			"required":             []string{"decision"},
			"additionalProperties": false,
		},
	}
}

func denyDenied(reason, hint string) Deny {
	return Deny{
		Reason: reason,
		Hint:   hint,
		Code:   errs.CodeConfirmationDenied,
	}
}

func denyMismatch() Deny {
	return Deny{
		Reason: reasonConfirmationMismatch,
		Hint:   hintMismatch,
		Code:   errs.CodeConfirmationMismatch,
	}
}
