package authserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
)

const (
	pkceMinVerifierLen = 43
	pkceMaxVerifierLen = 128
)

// ComputeS256 returns BASE64URL-NOPAD(SHA256(verifier)) per RFC 7636.
func ComputeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// VerifyS256 verifies a PKCE S256 code_verifier against code_challenge in constant time (RFC 7636).
func VerifyS256(verifier, challenge string) bool {
	if len(verifier) < pkceMinVerifierLen || len(verifier) > pkceMaxVerifierLen || challenge == "" {
		return false
	}
	for i := 0; i < len(verifier); i++ {
		if !isPKCEUnreserved(verifier[i]) {
			return false
		}
	}
	computed := ComputeS256(verifier)
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func isPKCEUnreserved(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '-' || b == '.' || b == '_' || b == '~'
}
