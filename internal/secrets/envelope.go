package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	envelopeVersion byte = 0x01
	dekSize              = 32
	gcmNonceSize         = 12
	gcmTagSize           = 16
	wrappedDEKSize       = dekSize + gcmTagSize
)

// ErrDecrypt is returned when an AEAD envelope cannot be opened (wrong KEK, wrong AAD, or tampered ciphertext).
var ErrDecrypt = errors.New("secrets: decrypt failed")

// ErrNotFound is returned when a named secret does not exist in the Vault.
var ErrNotFound = errors.New("secrets: not found")

// Envelope seals and opens secrets using per-record 256-bit DEKs wrapped under a KEK (AES-256-GCM).
//
// Binary layout (version 0x01):
//
//	[0]                : version (0x01)
//	[1]                : kek_id length L (1..255)
//	[2 .. 2+L)         : kek_id bytes
//	[2+L .. 2+L+12)    : wrap nonce (12 random bytes)
//	[2+L+12 .. 2+L+60) : wrapped 32-byte DEK + 16-byte GCM tag (48 bytes)
//	[2+L+60 .. 2+L+72) : data nonce (12 random bytes)
//	[2+L+72 .. end)    : data ciphertext + 16-byte GCM tag
type Envelope struct {
	kek KEKProvider
}

// NewEnvelope returns an Envelope using the given KEKProvider.
func NewEnvelope(provider KEKProvider) *Envelope {
	return &Envelope{kek: provider}
}

// Seal generates a fresh 256-bit DEK, encrypts plain with AES-256-GCM under the DEK using aad,
// wraps the DEK with the active KEK using AES-256-GCM, and returns the versioned envelope ciphertext.
func (e *Envelope) Seal(ctx context.Context, plain, aad []byte) ([]byte, error) {
	if e == nil || e.kek == nil {
		return nil, errs.New(errs.CodeKEKUnavailable, "no KEK provider configured")
	}
	kekID, kek, err := e.kek.KEK(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(kek)

	if len(kek) != KEKSize {
		return nil, errs.New(errs.CodeKEKUnavailable, "KEK must be 32 bytes")
	}
	if kekID == "" {
		kekID = KEKID(kek)
	}
	if len(kekID) > 255 {
		return nil, fmt.Errorf("secrets: kek_id too long (%d bytes)", len(kekID))
	}

	dek := make([]byte, dekSize)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return nil, fmt.Errorf("secrets: generate dek: %w", err)
	}
	defer clear(dek)

	wrapNonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, wrapNonce); err != nil {
		return nil, fmt.Errorf("secrets: generate wrap nonce: %w", err)
	}

	kekGCM, err := newAESGCM(kek)
	if err != nil {
		return nil, fmt.Errorf("secrets: init kek cipher: %w", err)
	}
	wrappedDEK := kekGCM.Seal(nil, wrapNonce, dek, []byte{envelopeVersion})

	dataNonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, dataNonce); err != nil {
		return nil, fmt.Errorf("secrets: generate data nonce: %w", err)
	}

	dekGCM, err := newAESGCM(dek)
	if err != nil {
		return nil, fmt.Errorf("secrets: init dek cipher: %w", err)
	}
	dataCT := dekGCM.Seal(nil, dataNonce, plain, aad)

	return encodeEnvelope(kekID, wrapNonce, wrappedDEK, dataNonce, dataCT), nil
}

// Open unwraps the DEK using the active KEK and decrypts the envelope ciphertext with aad.
// Returns (nil, ErrDecrypt) on wrong AAD, wrong KEK, or tampered/malformed ciphertext.
// Returns an errs.Error with CodeKEKUnavailable if the KEKProvider cannot supply a KEK.
func (e *Envelope) Open(ctx context.Context, ct, aad []byte) ([]byte, error) {
	if e == nil || e.kek == nil {
		return nil, errs.New(errs.CodeKEKUnavailable, "no KEK provider configured")
	}
	_, kek, err := e.kek.KEK(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(kek)

	if len(kek) != KEKSize {
		return nil, errs.New(errs.CodeKEKUnavailable, "KEK must be 32 bytes")
	}
	return OpenWithKey(ct, aad, kek)
}

// OpenWithKey opens an envelope ciphertext directly with a raw 32-byte KEK.
// Returns (nil, ErrDecrypt) on wrong key, wrong AAD, or malformed/tampered ciphertext.
func OpenWithKey(ct, aad, key []byte) ([]byte, error) {
	if len(key) != KEKSize {
		return nil, ErrDecrypt
	}
	parts, err := parseEnvelope(ct)
	if err != nil {
		return nil, ErrDecrypt
	}

	kekGCM, err := newAESGCM(key)
	if err != nil {
		return nil, ErrDecrypt
	}
	dek, err := kekGCM.Open(nil, parts.wrapNonce, parts.wrappedDEK, []byte{envelopeVersion})
	if err != nil || len(dek) != dekSize {
		clear(dek)
		return nil, ErrDecrypt
	}
	defer clear(dek)

	dekGCM, err := newAESGCM(dek)
	if err != nil {
		return nil, ErrDecrypt
	}
	plain, err := dekGCM.Open(nil, parts.dataNonce, parts.dataCT, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	if plain == nil {
		// Preserve non-nil empty slice for empty plaintext so callers can distinguish nil error returns.
		plain = []byte{}
	}
	return plain, nil
}

// Rewrap unwraps the DEK from ct using oldKey and re-wraps the same DEK under newKey with newID,
// leaving the data nonce and data ciphertext unchanged.
// If aad is non-nil, the data ciphertext is also authenticated against aad before rewrapping so
// corrupted data bytes are caught during key rotation.
func Rewrap(ct, aad, oldKey []byte, newID string, newKey []byte) ([]byte, error) {
	if len(oldKey) != KEKSize || len(newKey) != KEKSize {
		return nil, ErrDecrypt
	}
	if newID == "" {
		newID = KEKID(newKey)
	}
	if len(newID) > 255 {
		return nil, fmt.Errorf("secrets: kek_id too long (%d bytes)", len(newID))
	}

	parts, err := parseEnvelope(ct)
	if err != nil {
		return nil, ErrDecrypt
	}

	oldGCM, err := newAESGCM(oldKey)
	if err != nil {
		return nil, ErrDecrypt
	}
	dek, err := oldGCM.Open(nil, parts.wrapNonce, parts.wrappedDEK, []byte{envelopeVersion})
	if err != nil || len(dek) != dekSize {
		clear(dek)
		return nil, ErrDecrypt
	}
	defer clear(dek)

	if aad != nil {
		dekGCM, err := newAESGCM(dek)
		if err != nil {
			return nil, ErrDecrypt
		}
		plain, err := dekGCM.Open(nil, parts.dataNonce, parts.dataCT, aad)
		if err != nil {
			return nil, ErrDecrypt
		}
		clear(plain)
	}

	newWrapNonce := make([]byte, gcmNonceSize)
	if _, err := io.ReadFull(rand.Reader, newWrapNonce); err != nil {
		return nil, fmt.Errorf("secrets: generate wrap nonce: %w", err)
	}
	newGCM, err := newAESGCM(newKey)
	if err != nil {
		return nil, fmt.Errorf("secrets: init new kek cipher: %w", err)
	}
	newWrappedDEK := newGCM.Seal(nil, newWrapNonce, dek, []byte{envelopeVersion})

	return encodeEnvelope(newID, newWrapNonce, newWrappedDEK, parts.dataNonce, parts.dataCT), nil
}

// ExtractKEKID parses an envelope ciphertext and returns its embedded kek_id without decrypting.
func ExtractKEKID(ct []byte) (string, error) {
	parts, err := parseEnvelope(ct)
	if err != nil {
		return "", ErrDecrypt
	}
	return parts.kekID, nil
}

type envelopeParts struct {
	kekID      string
	wrapNonce  []byte
	wrappedDEK []byte
	dataNonce  []byte
	dataCT     []byte
}

func parseEnvelope(ct []byte) (envelopeParts, error) {
	if len(ct) < 2 {
		return envelopeParts{}, ErrDecrypt
	}
	if ct[0] != envelopeVersion {
		return envelopeParts{}, ErrDecrypt
	}
	idLen := int(ct[1])
	if idLen == 0 {
		return envelopeParts{}, ErrDecrypt
	}
	minLen := 2 + idLen + gcmNonceSize + wrappedDEKSize + gcmNonceSize + gcmTagSize
	if len(ct) < minLen {
		return envelopeParts{}, ErrDecrypt
	}

	off := 2
	kekID := string(ct[off : off+idLen])
	off += idLen

	wrapNonce := ct[off : off+gcmNonceSize]
	off += gcmNonceSize

	wrappedDEK := ct[off : off+wrappedDEKSize]
	off += wrappedDEKSize

	dataNonce := ct[off : off+gcmNonceSize]
	off += gcmNonceSize

	dataCT := ct[off:]

	return envelopeParts{
		kekID:      kekID,
		wrapNonce:  wrapNonce,
		wrappedDEK: wrappedDEK,
		dataNonce:  dataNonce,
		dataCT:     dataCT,
	}, nil
}

func encodeEnvelope(kekID string, wrapNonce, wrappedDEK, dataNonce, dataCT []byte) []byte {
	out := make([]byte, 0, 2+len(kekID)+len(wrapNonce)+len(wrappedDEK)+len(dataNonce)+len(dataCT))
	out = append(out, envelopeVersion, byte(len(kekID)&0xff)) // #nosec G115 -- kekID length validated <= 255 by caller
	out = append(out, kekID...)
	out = append(out, wrapNonce...)
	out = append(out, wrappedDEK...)
	out = append(out, dataNonce...)
	out = append(out, dataCT...)
	return out
}

func newAESGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
