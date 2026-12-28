package confirm

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

const (
	stateWireVersion byte = 0x01
	stateKeySize          = 32
	hmacTagSize           = sha256.Size
	// minStateRawSize = version(1) + 3*uint32 lengths(12) + exp int64(8) + HMAC-SHA256(32).
	minStateRawSize = 1 + 4 + 4 + 4 + 8 + hmacTagSize

	// StateKeyVaultName is the vault secret name for the requestState HMAC-SHA256 key.
	StateKeyVaultName = "confirm.request_state_key"
)

// SecretVault is the minimal vault seam needed to persist confirmation keys.
type SecretVault interface {
	Get(ctx context.Context, name string) ([]byte, error)
	Put(ctx context.Context, name string, plain []byte) error
}

// StateClaims holds the verified claims decoded from a signed requestState token.
type StateClaims struct {
	OpID      string
	Digest    string
	Principal string
	ExpiresAt time.Time
}

// StateCodec signs and verifies round-trip requestState tokens using HMAC-SHA256.
type StateCodec struct {
	key []byte
}

// NewStateCodec returns a StateCodec backed by a defensive copy of key.
func NewStateCodec(key []byte) StateCodec {
	if len(key) == 0 {
		return StateCodec{}
	}
	cp := make([]byte, len(key))
	copy(cp, key)
	return StateCodec{key: cp}
}

// Seal encodes and signs (opID, digest, principal, exp) into a base64url (no padding) token.
// Wire format: version(1) || len(opID)(4) || opID || len(digest)(4) || digest ||
// len(principal)(4) || principal || expUnixSec(8) || HMAC-SHA256(32).
func (c StateCodec) Seal(opID, digest, principal string, exp time.Time) string {
	if len(c.key) == 0 {
		return ""
	}
	payloadLen := 1 + 4 + len(opID) + 4 + len(digest) + 4 + len(principal) + 8
	buf := make([]byte, 0, payloadLen+hmacTagSize)
	buf = append(buf, stateWireVersion)
	buf = appendLenPrefixed(buf, opID)
	buf = appendLenPrefixed(buf, digest)
	buf = appendLenPrefixed(buf, principal)
	buf = binary.BigEndian.AppendUint64(buf, uint64(exp.UTC().Unix())) // #nosec G115 -- two's complement round-trip for int64 unix seconds

	tag := computeStateMAC(c.key, buf)
	buf = append(buf, tag...)
	return base64.RawURLEncoding.EncodeToString(buf)
}

// Open verifies the HMAC-SHA256 tag, canonical encoding, format, and expiry of state against now.
// Any failure returns an *errs.Error with code confirmation_mismatch.
func (c StateCodec) Open(state string, now time.Time) (StateClaims, error) {
	if len(c.key) == 0 || state == "" || strings.ContainsAny(state, "\r\n") {
		return StateClaims{}, mismatchErr("invalid confirmation state")
	}

	raw, err := base64.RawURLEncoding.Strict().DecodeString(state)
	if err != nil {
		return StateClaims{}, mismatchErr("invalid confirmation state encoding")
	}
	// Ensure exact canonical base64url representation (byte-identical to Seal output).
	if base64.RawURLEncoding.EncodeToString(raw) != state {
		return StateClaims{}, mismatchErr("non-canonical confirmation state")
	}
	if len(raw) < minStateRawSize {
		return StateClaims{}, mismatchErr("truncated confirmation state")
	}

	payload := raw[:len(raw)-hmacTagSize]
	tag := raw[len(raw)-hmacTagSize:]
	expected := computeStateMAC(c.key, payload)
	if !hmac.Equal(tag, expected) {
		return StateClaims{}, mismatchErr("confirmation state signature mismatch")
	}

	if payload[0] != stateWireVersion {
		return StateClaims{}, mismatchErr("unsupported confirmation state version")
	}

	rest := payload[1:]
	opID, rest, ok := readLenPrefixed(rest)
	if !ok {
		return StateClaims{}, mismatchErr("malformed confirmation state op_id")
	}
	digest, rest, ok := readLenPrefixed(rest)
	if !ok {
		return StateClaims{}, mismatchErr("malformed confirmation state digest")
	}
	principal, rest, ok := readLenPrefixed(rest)
	if !ok {
		return StateClaims{}, mismatchErr("malformed confirmation state principal")
	}
	if len(rest) != 8 {
		return StateClaims{}, mismatchErr("malformed confirmation state expiry")
	}

	expUnix := int64(binary.BigEndian.Uint64(rest)) // #nosec G115 -- two's complement round-trip for int64 unix seconds
	if expUnix <= 0 {
		return StateClaims{}, mismatchErr("invalid confirmation state expiry")
	}
	exp := time.Unix(expUnix, 0).UTC()
	if !now.UTC().Before(exp) {
		return StateClaims{}, mismatchErr("confirmation state has expired")
	}

	return StateClaims{
		OpID:      opID,
		Digest:    digest,
		Principal: principal,
		ExpiresAt: exp,
	}, nil
}

// LoadOrCreateStateKey loads the 32-byte HMAC key from vault under StateKeyVaultName,
// or generates, seals, and persists a new 32-byte random key if absent.
func LoadOrCreateStateKey(ctx context.Context, vault SecretVault) ([]byte, error) {
	return loadOrCreateVaultKey(ctx, vault, StateKeyVaultName)
}

func loadOrCreateVaultKey(ctx context.Context, vault SecretVault, name string) ([]byte, error) {
	if vault == nil {
		return nil, errs.New(errs.CodeInternal, "vault is required")
	}
	key, err := vault.Get(ctx, name)
	if err == nil {
		if len(key) != stateKeySize {
			return nil, fmt.Errorf("confirm: vault key %q has unexpected length %d", name, len(key))
		}
		return key, nil
	}
	if !errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("confirm: load vault key %q: %w", name, err)
	}

	fresh := make([]byte, stateKeySize)
	if _, err := io.ReadFull(rand.Reader, fresh); err != nil {
		return nil, fmt.Errorf("confirm: generate vault key %q: %w", name, err)
	}
	if err := vault.Put(ctx, name, fresh); err != nil {
		clear(fresh)
		return nil, fmt.Errorf("confirm: store vault key %q: %w", name, err)
	}
	return fresh, nil
}

func computeStateMAC(key, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func appendLenPrefixed(dst []byte, s string) []byte {
	n := len(s)
	if n > math.MaxUint32 {
		n = math.MaxUint32
	}
	dst = binary.BigEndian.AppendUint32(dst, uint32(n)) // #nosec G115 -- bounded by math.MaxUint32
	return append(dst, s[:n]...)
}

func readLenPrefixed(src []byte) (string, []byte, bool) {
	if len(src) < 4 {
		return "", nil, false
	}
	n := binary.BigEndian.Uint32(src[:4])
	src = src[4:]
	if uint64(n) > uint64(len(src)) {
		return "", nil, false
	}
	return string(src[:n]), src[n:], true
}

func mismatchErr(msg string) *errs.Error {
	return errs.New(errs.CodeConfirmationMismatch, msg)
}
