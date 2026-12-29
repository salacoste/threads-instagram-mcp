package audit

// Frozen audit action constants (STORY-09-02 / FR-070 AC1).
// Their string values are part of the public contract and must not change.
const (
	ActGateDecision       = "gate.decision"
	ActOpTransition       = "op.transition"
	ActAccountConnect         = "account.connect"
	ActAccountConnectRejected = "account.connect_rejected"
	ActAccountDisconnect      = "account.disconnect"
	ActKeysRotate         = "keys.rotate"
	ActBreakerReset       = "breaker.reset"
	ActWebhookSigRejected    = "webhook.signature_rejected"
	ActionPublishMissed      = "publish.missed"
	ActionOAuthRefreshReplay = "oauth_refresh_replay"
	ActionIGAutoDM           = "webhook.autodm_sent"
	ActionIGDMSetProfile     = "ig_dm.set_profile"
)
