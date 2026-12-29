// Package crm implements Wave 11 EPIC-34: multi-step Instagram DM lead-capture FSM,
// envelope-encrypted contact CRM with GDPR erasure, and transactional HMAC-SHA256 signed
// webhook outbox delivery.
package crm

import (
	"encoding/json"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
)

// Background job kinds registered with internal/jobs.Scheduler (FR-319, FR-322).
const (
	JobKindCRMResume = jobs.KindCRMResume
	JobKindCRMOutbox = jobs.KindCRMOutbox
)

// Audit action names emitted by the CRM flow engine, contact store, and outbox worker.
const (
	ActFlowSet       = "crm.flow_set"
	ActFlowToggle    = "crm.flow_toggle"
	ActFlowDelete    = "crm.flow_delete"
	ActLeadsAccessed = "crm.leads_accessed"
	ActContactErased = "crm.contact_erased"
	ActHandoffHuman  = "crm.handoff_human"
	ActOutboxReplay  = "crm.outbox_replay"
)

// Platform and safety limits enforced by DAG validation, policy gating, and pacing.
const (
	MaxDAGNodes              = 50
	MaxDelayWindow           = 23 * time.Hour
	MaxDelayWindowSeconds    = int(MaxDelayWindow / time.Second)
	MaxQuickReplyButtons     = 13
	MaxQuickReplyTitleRunes  = 20
	MaxMessageBytes          = 1000
	MaxNodeRetries           = 2
	QuickReplyPayloadPrefix  = "tim_qr:"
	DefaultHourlyCap         = 200
	MaxHourlyCap             = 700
	MinSendGap               = 5 * time.Second
	ResumeWindowBuffer       = 5 * time.Minute
	PrivateReplyWindow       = 7 * 24 * time.Hour
	HandoffSuppressionWindow = 24 * time.Hour
	DefaultOutboxMaxAttempts = 8
	OutboxBackoffBase        = 15 * time.Second
	OutboxBackoffMax         = 1 * time.Hour
	OutboxHTTPTimeout        = 10 * time.Second
	OutboxMaxResponseBytes   = 64 * 1024
	MaxCASRetries            = 3
	InboxKindNeedsHuman      = "needs_human"
)

// TriggerKind identifies how a DM flow is initiated.
type TriggerKind string

const (
	TriggerCommentKeyword TriggerKind = "comment_keyword"
	TriggerDMKeyword      TriggerKind = "dm_keyword"
	TriggerIceBreaker     TriggerKind = "ice_breaker"
)

// NodeType identifies one of the 7 supported DM flow DAG primitives (FR-319).
type NodeType string

const (
	NodeSend           NodeType = "send"
	NodeQuickReplyWait NodeType = "quick_reply_wait"
	NodeCaptureEmail   NodeType = "capture_email"
	NodeTag            NodeType = "tag"
	NodeDelayInWindow  NodeType = "delay_in_window"
	NodeWebhookEmit    NodeType = "webhook_emit"
	NodeHandoffHuman   NodeType = "handoff_human"
)

// SessionStatus identifies the lifecycle state of a dm_sessions row.
type SessionStatus string

const (
	SessionAwaitingFirstReply SessionStatus = "awaiting_first_reply"
	SessionActive             SessionStatus = "active"
	SessionDelayed            SessionStatus = "delayed"
	SessionCompleted          SessionStatus = "completed"
	SessionWindowExpired      SessionStatus = "window_expired"
	SessionHandedOff          SessionStatus = "handed_off"
	SessionCancelled          SessionStatus = "cancelled"
)

// IsActiveSessionStatus reports whether status counts as an active session under
// idx_dm_sessions_one_active.
func IsActiveSessionStatus(s SessionStatus) bool {
	return s == SessionAwaitingFirstReply || s == SessionActive || s == SessionDelayed
}

// OutboxStatus identifies the delivery state of a crm_webhook_outbox row.
type OutboxStatus string

const (
	OutboxPending    OutboxStatus = "pending"
	OutboxDelivering OutboxStatus = "delivering"
	OutboxDelivered  OutboxStatus = "delivered"
	OutboxDeadLetter OutboxStatus = "dead_letter"
	OutboxCancelled  OutboxStatus = "cancelled"
)

// TriggerConfig defines trigger matching criteria persisted in dm_flows.trigger_config.
type TriggerConfig struct {
	MediaID           string   `json:"media_id,omitempty"`
	MatchMode         string   `json:"match_mode,omitempty"` // "any" | "contains" | "word" | "exact"
	Keywords          []string `json:"keywords,omitempty"`
	Exclude           []string `json:"exclude,omitempty"`
	IceBreakerPayload string   `json:"ice_breaker_payload,omitempty"`
}

// QuickReplyButton defines one quick-reply choice inside a quick_reply_wait node.
type QuickReplyButton struct {
	Title      string `json:"title"`
	Payload    string `json:"payload"`
	NextNodeID string `json:"next_node_id,omitempty"`
}

// Node defines a single step inside a DM flow DAG.
type Node struct {
	ID         string   `json:"id"`
	Type       NodeType `json:"type"`
	NextNodeID string   `json:"next_node_id,omitempty"`

	// send / quick_reply_wait / handoff_human message copy
	Text         string             `json:"text,omitempty"`
	QuickReplies []QuickReplyButton `json:"quick_replies,omitempty"`

	// quick_reply_wait
	Buttons        []QuickReplyButton `json:"buttons,omitempty"`
	FallbackNodeID string             `json:"fallback_node_id,omitempty"`
	MaxRetries     int                `json:"max_retries,omitempty"`

	// capture_email
	Prompt        string `json:"prompt,omitempty"`
	ConsentNotice string `json:"consent_notice,omitempty"`
	SaveVar       string `json:"save_var,omitempty"`
	RetryPrompt   string `json:"retry_prompt,omitempty"`

	// tag
	Action string   `json:"action,omitempty"` // "add" | "remove"
	Tags   []string `json:"tags,omitempty"`

	// delay_in_window
	DelaySeconds int `json:"delay_seconds,omitempty"`

	// webhook_emit
	URL            string            `json:"url,omitempty"`
	Preset         string            `json:"preset,omitempty"` // "generic" | "n8n" | "make" | "hubspot" | "google_sheets"
	SecretVaultKey string            `json:"secret_vault_key,omitempty"`
	CustomFields   map[string]string `json:"custom_fields,omitempty"`

	// handoff_human
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// DAG is the versioned node graph of a DM flow.
type DAG struct {
	Nodes []Node `json:"nodes"`
}

// NodeMap returns a map of node ID -> Node.
func (d DAG) NodeMap() map[string]Node {
	m := make(map[string]Node, len(d.Nodes))
	for _, n := range d.Nodes {
		m[n.ID] = n
	}
	return m
}

// Flow is the mutable metadata record stored in dm_flows.
type Flow struct {
	ID             string        `json:"id"`
	PrincipalID    string        `json:"principal_id"`
	AccountID      string        `json:"account_id"`
	Name           string        `json:"name"`
	TriggerKind    TriggerKind   `json:"trigger_kind"`
	TriggerConfig  TriggerConfig `json:"trigger_config"`
	EntryNodeID    string        `json:"entry_node_id"`
	CurrentVersion int           `json:"current_version"`
	Enabled        bool          `json:"enabled"`
	HourlyCap      int           `json:"hourly_cap"`
	PendingOpID    string        `json:"pending_op_id,omitempty"`
	StatsStarted   int64         `json:"stats_started"`
	StatsCompleted int64         `json:"stats_completed"`
	CreatedAt      string        `json:"created_at,omitempty"`
	UpdatedAt      string        `json:"updated_at,omitempty"`
}

// FlowVersion is an immutable DAG snapshot stored in dm_flow_versions.
type FlowVersion struct {
	FlowID      string          `json:"flow_id"`
	Version     int             `json:"version"`
	PrincipalID string          `json:"principal_id"`
	EntryNodeID string          `json:"entry_node_id"`
	DAGJSON     json.RawMessage `json:"dag_json"`
	CreatedAt   string          `json:"created_at,omitempty"`
}

// Session represents a dm_sessions row.
type Session struct {
	ID              string            `json:"id"`
	PrincipalID     string            `json:"principal_id"`
	AccountID       string            `json:"account_id"`
	FlowID          string            `json:"flow_id"`
	FlowVersion     int               `json:"flow_version"`
	ContactID       string            `json:"contact_id"`
	IGSID           string            `json:"igsid"`
	Status          SessionStatus     `json:"status"`
	CurrentNodeID   string            `json:"current_node_id,omitempty"`
	RetryCount      int               `json:"retry_count"`
	Version         int               `json:"version"`
	LastInboundAt   time.Time         `json:"last_inbound_at,omitempty"`
	WindowExpiresAt time.Time         `json:"window_expires_at,omitempty"`
	Vars            map[string]string `json:"-"`
	HandoffUntil    time.Time         `json:"handoff_until,omitempty"`
	CreatedAt       string            `json:"created_at,omitempty"`
	UpdatedAt       string            `json:"updated_at,omitempty"`
}

// Contact represents a crm_contacts row with decrypted fields kept out of JSON by default.
type Contact struct {
	ID            string            `json:"id"`
	PrincipalID   string            `json:"principal_id"`
	AccountID     string            `json:"account_id"`
	IGSID         string            `json:"igsid"`
	Username      string            `json:"username,omitempty"`
	HasEmail      bool              `json:"has_email"`
	Email         string            `json:"-"`
	EmailMasked   string            `json:"email_masked,omitempty"`
	EmailHMAC     string            `json:"-"`
	CustomFields  map[string]string `json:"custom_fields,omitempty"`
	Tags          []string          `json:"tags"`
	ConsentAt     string            `json:"consent_at,omitempty"`
	ConsentSource string            `json:"consent_source,omitempty"`
	ConsentFlowID string            `json:"consent_flow_id,omitempty"`
	CreatedAt     string            `json:"created_at,omitempty"`
	UpdatedAt     string            `json:"updated_at,omitempty"`
}

// ContactView is the safe wire projection of a Contact.
// Email is populated only when the caller explicitly requested include_email=true (audited).
type ContactView struct {
	ID            string            `json:"id"`
	AccountID     string            `json:"account_id"`
	IGSID         string            `json:"igsid"`
	Username      string            `json:"username,omitempty"`
	HasEmail      bool              `json:"has_email"`
	Email         string            `json:"email,omitempty"`
	EmailMasked   string            `json:"email_masked,omitempty"`
	CustomFields  map[string]string `json:"custom_fields,omitempty"`
	Tags          []string          `json:"tags"`
	ConsentAt     string            `json:"consent_at,omitempty"`
	ConsentSource string            `json:"consent_source,omitempty"`
	ConsentFlowID string            `json:"consent_flow_id,omitempty"`
	CreatedAt     string            `json:"created_at,omitempty"`
	UpdatedAt     string            `json:"updated_at,omitempty"`
}

// OutboxItem represents a crm_webhook_outbox row.
type OutboxItem struct {
	ID             string       `json:"id"`
	PrincipalID    string       `json:"principal_id"`
	AccountID      string       `json:"account_id"`
	ContactID      string       `json:"contact_id,omitempty"`
	FlowID         string       `json:"flow_id,omitempty"`
	SessionID      string       `json:"session_id,omitempty"`
	IdempotencyKey string       `json:"idempotency_key"`
	URL            string       `json:"url"`
	Preset         string       `json:"preset"`
	SecretVaultKey string       `json:"secret_vault_key,omitempty"`
	PayloadPlain   []byte       `json:"-"`
	Status         OutboxStatus `json:"status"`
	Attempts       int          `json:"attempts"`
	MaxAttempts    int          `json:"max_attempts"`
	NextAttemptAt  string       `json:"next_attempt_at"`
	LeaseOwner     string       `json:"lease_owner,omitempty"`
	LeaseUntil     string       `json:"lease_until,omitempty"`
	LastError      string       `json:"last_error,omitempty"`
	DeliveredAt    string       `json:"delivered_at,omitempty"`
	CreatedAt      string       `json:"created_at,omitempty"`
	UpdatedAt      string       `json:"updated_at,omitempty"`
}

// PrivateReplyClaim records an atomic claim on (account_id, comment_id) shared across
// dm_flows and legacy ig_autodm_rules.
type PrivateReplyClaim struct {
	AccountID      string
	CommentID      string
	PrincipalID    string
	WebhookEventID string
	OwnerKind      string // "dm_flow" | "autodm_rule"
	OwnerID        string
	ClaimedAt      time.Time
}

// PacingDecision reports whether an automated send is permitted under dm_account_pacing.
type PacingDecision struct {
	Allowed    bool
	Reason     string // "" | "pacing_gap" | "hourly_cap"
	RetryAfter time.Duration
	HourCount  int
	HourlyCap  int
}

// ErasureReceipt summarizes an atomic GDPR erasure operation (PII-free).
type ErasureReceipt struct {
	ContactID        string `json:"contact_id"`
	AccountID        string `json:"account_id"`
	SessionsScrubbed int64  `json:"sessions_scrubbed"`
	OutboxCancelled  int64  `json:"outbox_cancelled"`
	ErasedAt         string `json:"erased_at"`
}

// SimulationEvent is one mock event supplied to SimulateFlow (0 external calls).
type SimulationEvent struct {
	Kind              string `json:"kind"` // "comment" | "dm" | "quick_reply" | "postback" | "resume"
	Text              string `json:"text,omitempty"`
	QuickReplyPayload string `json:"quick_reply_payload,omitempty"`
	PostbackPayload   string `json:"postback_payload,omitempty"`
	MediaID           string `json:"media_id,omitempty"`
	OffsetSeconds     int    `json:"offset_seconds,omitempty"`
}

// SimulationStep captures one FSM state transition in SimulateFlow.
type SimulationStep struct {
	EventIndex     int           `json:"event_index"`
	EventKind      string        `json:"event_kind"`
	NodeID         string        `json:"node_id,omitempty"`
	NodeType       NodeType      `json:"node_type,omitempty"`
	StatusBefore   SessionStatus `json:"status_before,omitempty"`
	StatusAfter    SessionStatus `json:"status_after"`
	Action         string        `json:"action"`
	OutboundText   string        `json:"outbound_text,omitempty"`
	QuickReplies   []string      `json:"quick_replies,omitempty"`
	PolicyCheck    string        `json:"policy_check,omitempty"`
	AtOffsetSec    int           `json:"at_offset_seconds"`
	SimulatedError string        `json:"simulated_error,omitempty"`
}

// RenderedWebhook is a simulated outbound webhook payload emitted by SimulateFlow.
type RenderedWebhook struct {
	NodeID  string          `json:"node_id"`
	URL     string          `json:"url"`
	Preset  string          `json:"preset"`
	Payload json.RawMessage `json:"payload"`
}

// SimulationResult is the pure output of SimulateFlow.
type SimulationResult struct {
	Valid               bool              `json:"valid"`
	FinalStatus         SessionStatus     `json:"final_status"`
	CurrentNodeID       string            `json:"current_node_id,omitempty"`
	Transitions         []SimulationStep  `json:"transitions"`
	Tags                []string          `json:"tags"`
	CapturedEmailMasked string            `json:"captured_email_masked,omitempty"`
	ConsentRecorded     bool              `json:"consent_recorded"`
	WebhookPayloads     []RenderedWebhook `json:"webhook_payloads"`
	PolicyChecks        []string          `json:"policy_checks"`
}
