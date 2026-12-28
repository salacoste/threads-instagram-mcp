package testkit

import (
	"bytes"
	"testing"
)

// Markers holds stable, distinct synthetic secret strings used by redaction sweeps.
type Markers struct {
	MetaToken    string
	MetaTokenB   string
	AppSecret    string
	MCPToken     string
	ApprovalCode string
	HMACKey      string
	Pepper       string
}

// MarkerSecrets returns stable, pairwise-distinct marker values matching
// ^MARKER_[A-Z_]+_[0-9a-f]{8}$.
func MarkerSecrets() Markers {
	return Markers{
		MetaToken:    "MARKER_META_TOKEN_1a2b3c4d",
		MetaTokenB:   "MARKER_META_TOKEN_B_2b3c4d5e",
		AppSecret:    "MARKER_APP_SECRET_3c4d5e6f",
		MCPToken:     "MARKER_MCP_TOKEN_4d5e6f70",
		ApprovalCode: "MARKER_APPROVAL_CODE_5e6f7081",
		HMACKey:      "MARKER_HMAC_KEY_6f708192",
		Pepper:       "MARKER_PEPPER_708192a3",
	}
}

// All returns all seven marker strings in struct field order.
func (m Markers) All() []string {
	return []string{
		m.MetaToken,
		m.MetaTokenB,
		m.AppSecret,
		m.MCPToken,
		m.ApprovalCode,
		m.HMACKey,
		m.Pepper,
	}
}

// ScanForMarkers fails t via t.Errorf if any marker from MarkerSecrets() appears in data.
func ScanForMarkers(t testing.TB, label string, data []byte) {
	t.Helper()
	for _, marker := range MarkerSecrets().All() {
		if marker != "" && bytes.Contains(data, []byte(marker)) {
			t.Errorf("%s: leaked marker secret %q", label, marker)
		}
	}
}
