package webhook_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/webhook"
)

func signBody(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// T-13-02-1
// FR-091 AC1
func TestVerifySignature_Cases(t *testing.T) {
	secret := []byte("s3cr3t")
	body := []byte(`{"x":1}`)
	valid := signBody(secret, body)
	validUpper := "sha256=" + strings.ToUpper(strings.TrimPrefix(valid, "sha256="))

	cases := []struct {
		name       string
		body       []byte
		header     string
		secret     []byte
		wantOK     bool
		wantReason string
	}{
		{name: "valid_lower", body: body, header: valid, secret: secret, wantOK: true, wantReason: ""},
		{name: "valid_upper", body: body, header: validUpper, secret: secret, wantOK: true, wantReason: ""},
		{name: "missing", body: body, header: "", secret: secret, wantOK: false, wantReason: "missing"},
		{name: "sha1_prefix", body: body, header: "sha1=" + strings.TrimPrefix(valid, "sha256="), secret: secret, wantOK: false, wantReason: "malformed"},
		{name: "hex_63", body: body, header: valid[:len(valid)-1], secret: secret, wantOK: false, wantReason: "malformed"},
		{name: "non_hex", body: body, header: "sha256=" + strings.Repeat("z", 64), secret: secret, wantOK: false, wantReason: "malformed"},
		{name: "body_byte_flipped", body: []byte(`{"x":2}`), header: valid, secret: secret, wantOK: false, wantReason: "mismatch"},
		{name: "empty_body_valid", body: nil, header: signBody(secret, nil), secret: secret, wantOK: true, wantReason: ""},
		{name: "empty_secret", body: body, header: valid, secret: nil, wantOK: false, wantReason: "mismatch"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotOK, gotReason := webhook.VerifySignatureReason(tc.body, tc.header, tc.secret)
			if gotOK != tc.wantOK || gotReason != tc.wantReason {
				t.Errorf("VerifySignatureReason = (%v, %q), want (%v, %q)", gotOK, gotReason, tc.wantOK, tc.wantReason)
			}
			if got := webhook.VerifySignature(tc.body, tc.header, tc.secret); got != tc.wantOK {
				t.Errorf("VerifySignature = %v, want %v", got, tc.wantOK)
			}
		})
	}
}

// T-13-02-2
// FR-091 AC1
func FuzzWebhookSignature(f *testing.F) {
	secret := []byte("fuzz-app-secret")
	f.Add([]byte(`{"x":1}`), signBody(secret, []byte(`{"x":1}`)))
	f.Add([]byte{}, signBody(secret, nil))
	f.Add([]byte(`{"x":1}`), "")
	f.Add([]byte(`{"x":1}`), "sha256= "+strings.Repeat("a", 63))

	f.Fuzz(func(t *testing.T, body []byte, header string) {
		got := webhook.VerifySignature(body, header, secret)
		want := strings.EqualFold(header, signBody(secret, body)) && strings.HasPrefix(header, "sha256=")
		if got != want {
			t.Fatalf("VerifySignature(len=%d, %q) = %v, want %v", len(body), header, got, want)
		}
	})
}
