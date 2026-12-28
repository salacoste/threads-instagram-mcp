package audit_test

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/audit"
)

// T-09-02-8
// FR-070 AC1
func TestActions_StableStrings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  string
		want string
	}{
		{name: "ActGateDecision", got: audit.ActGateDecision, want: "gate.decision"},
		{name: "ActOpTransition", got: audit.ActOpTransition, want: "op.transition"},
		{name: "ActAccountConnect", got: audit.ActAccountConnect, want: "account.connect"},
		{name: "ActAccountDisconnect", got: audit.ActAccountDisconnect, want: "account.disconnect"},
		{name: "ActKeysRotate", got: audit.ActKeysRotate, want: "keys.rotate"},
		{name: "ActBreakerReset", got: audit.ActBreakerReset, want: "breaker.reset"},
		{name: "ActWebhookSigRejected", got: audit.ActWebhookSigRejected, want: "webhook.signature_rejected"},
	}

	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}
