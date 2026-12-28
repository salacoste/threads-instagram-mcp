package confirm

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

const (
	// ChannelScheduled identifies an Approval re-opened from a verified ScheduledGrant (architecture §9.1).
	ChannelScheduled Channel = "scheduled"

	// scheduledGrantWireVersion is distinct from stateWireVersion (0x01) for domain separation.
	scheduledGrantWireVersion byte = 0x02

	// scheduledGrantGraceWindow is added to op.ScheduledAt to form the grant expiry,
	// comfortably covering the 24h quota reschedule window.
	scheduledGrantGraceWindow = 48 * time.Hour

	// minScheduledRawSize = version(1) + 4*uint32 lengths(16) + approvedAt(8) + expiresAt(8) + HMAC-SHA256(32).
	minScheduledRawSize = 1 + 4 + 4 + 4 + 4 + 8 + 8 + hmacTagSize
)

// ScheduledGrant is an opaque, HMAC-authenticated capability serialized into a
// publish_scheduled job payload. Only OpenScheduled can verify it and mint a
// scheduled-channel Approval (rule R5, STORY-14-02 AC7).
type ScheduledGrant string

type scheduledClaims struct {
	opID            string
	digest          string
	principal       string
	approvedChannel string
	approvedAt      time.Time
	expiresAt       time.Time
}

// SealScheduled authenticates an existing human Approval bound to op into an opaque ScheduledGrant.
func SealScheduled(codec *StateCodec, approval Approval, op domain.Operation) (ScheduledGrant, error) {
	if codec == nil || len(codec.key) == 0 {
		return "", mismatchErr("scheduled grant codec is not configured")
	}
	if !approval.Valid() || approval.OpID() == "" || approval.Digest() == "" {
		return "", mismatchErr("approval is invalid or empty")
	}
	if op.ID == "" || op.PayloadDigest == "" {
		return "", mismatchErr("operation is missing id or payload digest")
	}
	if approval.OpID() != op.ID || approval.Digest() != op.PayloadDigest || approval.Principal() != op.PrincipalID {
		return "", mismatchErr("approval does not match operation digest or principal")
	}

	var exp time.Time
	if !op.ScheduledAt.IsZero() {
		exp = op.ScheduledAt.UTC().Add(scheduledGrantGraceWindow)
	}

	claims := scheduledClaims{
		opID:            approval.OpID(),
		digest:          approval.Digest(),
		principal:       approval.Principal(),
		approvedChannel: approval.Channel(),
		approvedAt:      approval.ApprovedAt().UTC(),
		expiresAt:       exp,
	}
	return encodeScheduledGrant(codec.key, claims), nil
}

// OpenScheduled verifies the HMAC signature, canonical encoding, expiry, and exact binding
// to op (op_id, payload_digest, principal_id). On success it returns a valid Approval with
// channel "scheduled". Any failure returns errs.CodeConfirmationMismatch.
func OpenScheduled(codec *StateCodec, grant ScheduledGrant, op domain.Operation, now time.Time) (Approval, error) {
	if codec == nil || len(codec.key) == 0 {
		return Approval{}, mismatchErr("scheduled grant codec is not configured")
	}
	claims, err := decodeScheduledGrant(codec.key, grant)
	if err != nil {
		return Approval{}, err
	}
	if claims.opID == "" || claims.digest == "" ||
		claims.opID != op.ID ||
		claims.digest != op.PayloadDigest ||
		claims.principal != op.PrincipalID {
		return Approval{}, mismatchErr("scheduled grant does not match operation digest or principal")
	}
	if !claims.expiresAt.IsZero() && !now.IsZero() && !now.UTC().Before(claims.expiresAt) {
		return Approval{}, mismatchErr("scheduled grant has expired")
	}
	return newApproval(op.ID, op.PayloadDigest, op.PrincipalID, string(ChannelScheduled), claims.approvedAt), nil
}

// RewrapScheduled verifies grant under oldCodec and re-signs the exact same claims under newCodec
// for key rotation (FR-012).
func RewrapScheduled(oldCodec, newCodec *StateCodec, grant ScheduledGrant) (ScheduledGrant, error) {
	if oldCodec == nil || len(oldCodec.key) == 0 || newCodec == nil || len(newCodec.key) == 0 {
		return "", mismatchErr("scheduled grant codecs are not configured")
	}
	claims, err := decodeScheduledGrant(oldCodec.key, grant)
	if err != nil {
		return "", err
	}
	return encodeScheduledGrant(newCodec.key, claims), nil
}

func encodeScheduledGrant(key []byte, c scheduledClaims) ScheduledGrant {
	payloadLen := 1 + 4 + len(c.opID) + 4 + len(c.digest) + 4 + len(c.principal) + 4 + len(c.approvedChannel) + 8 + 8
	buf := make([]byte, 0, payloadLen+hmacTagSize)
	buf = append(buf, scheduledGrantWireVersion)
	buf = appendLenPrefixed(buf, c.opID)
	buf = appendLenPrefixed(buf, c.digest)
	buf = appendLenPrefixed(buf, c.principal)
	buf = appendLenPrefixed(buf, c.approvedChannel)

	var approvedUnix int64
	if !c.approvedAt.IsZero() {
		approvedUnix = c.approvedAt.UTC().Unix()
	}
	var expUnix int64
	if !c.expiresAt.IsZero() {
		expUnix = c.expiresAt.UTC().Unix()
	}
	buf = binary.BigEndian.AppendUint64(buf, uint64(approvedUnix)) // #nosec G115 -- two's complement round-trip for int64 unix seconds
	buf = binary.BigEndian.AppendUint64(buf, uint64(expUnix))      // #nosec G115 -- two's complement round-trip for int64 unix seconds

	tag := computeStateMAC(key, buf)
	buf = append(buf, tag...)
	return ScheduledGrant(base64.RawURLEncoding.EncodeToString(buf))
}

func decodeScheduledGrant(key []byte, grant ScheduledGrant) (scheduledClaims, error) {
	s := string(grant)
	if len(key) == 0 || s == "" || strings.ContainsAny(s, "\r\n") {
		return scheduledClaims{}, mismatchErr("invalid scheduled grant")
	}

	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return scheduledClaims{}, mismatchErr("invalid scheduled grant encoding")
	}
	if base64.RawURLEncoding.EncodeToString(raw) != s {
		return scheduledClaims{}, mismatchErr("non-canonical scheduled grant")
	}
	if len(raw) < minScheduledRawSize {
		return scheduledClaims{}, mismatchErr("truncated scheduled grant")
	}

	payload := raw[:len(raw)-hmacTagSize]
	tag := raw[len(raw)-hmacTagSize:]
	expected := computeStateMAC(key, payload)
	if !hmac.Equal(tag, expected) {
		return scheduledClaims{}, mismatchErr("scheduled grant signature mismatch")
	}

	if payload[0] != scheduledGrantWireVersion {
		return scheduledClaims{}, mismatchErr("unsupported scheduled grant version")
	}

	rest := payload[1:]
	opID, rest, ok := readLenPrefixed(rest)
	if !ok {
		return scheduledClaims{}, mismatchErr("malformed scheduled grant op_id")
	}
	digest, rest, ok := readLenPrefixed(rest)
	if !ok {
		return scheduledClaims{}, mismatchErr("malformed scheduled grant digest")
	}
	principal, rest, ok := readLenPrefixed(rest)
	if !ok {
		return scheduledClaims{}, mismatchErr("malformed scheduled grant principal")
	}
	approvedChannel, rest, ok := readLenPrefixed(rest)
	if !ok {
		return scheduledClaims{}, mismatchErr("malformed scheduled grant channel")
	}
	if len(rest) != 16 {
		return scheduledClaims{}, mismatchErr("malformed scheduled grant timestamps")
	}

	approvedUnix := int64(binary.BigEndian.Uint64(rest[:8])) // #nosec G115 -- two's complement round-trip for int64 unix seconds
	expUnix := int64(binary.BigEndian.Uint64(rest[8:16]))    // #nosec G115 -- two's complement round-trip for int64 unix seconds

	var approvedAt time.Time
	if approvedUnix > 0 {
		approvedAt = time.Unix(approvedUnix, 0).UTC()
	}
	var expiresAt time.Time
	if expUnix > 0 {
		expiresAt = time.Unix(expUnix, 0).UTC()
	}

	return scheduledClaims{
		opID:            opID,
		digest:          digest,
		principal:       principal,
		approvedChannel: approvedChannel,
		approvedAt:      approvedAt,
		expiresAt:       expiresAt,
	}, nil
}
