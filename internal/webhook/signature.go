package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const sigPrefix = "sha256="

// VerifySignature verifies the X-Hub-Signature-256 header ("sha256=<64 hex>")
// against the HMAC-SHA256 of rawBody using appSecret in constant time.
func VerifySignature(rawBody []byte, sigHeader string, appSecret []byte) bool {
	ok, _ := VerifySignatureReason(rawBody, sigHeader, appSecret)
	return ok
}

// VerifySignatureReason behaves like VerifySignature and also returns a machine-readable
// rejection reason ("missing", "malformed", or "mismatch") when verification fails.
func VerifySignatureReason(rawBody []byte, sigHeader string, appSecret []byte) (bool, string) {
	if sigHeader == "" {
		return false, "missing"
	}
	if !strings.HasPrefix(sigHeader, sigPrefix) {
		return false, "malformed"
	}
	hexPart := sigHeader[len(sigPrefix):]
	if len(hexPart) != sha256.Size*2 {
		return false, "malformed"
	}
	presented, err := hex.DecodeString(hexPart)
	if err != nil || len(presented) != sha256.Size {
		return false, "malformed"
	}
	if len(appSecret) == 0 {
		return false, "mismatch"
	}

	mac := hmac.New(sha256.New, appSecret)
	_, _ = mac.Write(rawBody)
	expected := mac.Sum(nil)

	if !hmac.Equal(presented, expected) {
		return false, "mismatch"
	}
	return true, ""
}

// DeliveryKey returns the lowercase hex SHA-256 digest of rawBody used for delivery deduplication.
func DeliveryKey(rawBody []byte) string {
	sum := sha256.Sum256(rawBody)
	return hex.EncodeToString(sum[:])
}
