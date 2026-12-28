// Package confirm implements the human confirmation gate, signed requestState,
// unforgeable Approval token, and opt-in local tool_code store (EPIC-05).
package confirm

import "time"

// Approval is an unforgeable capability proving that a human confirmed one exact operation
// (op_id, payload_digest, principal) through a valid confirmation channel (STORY-05-04).
// All fields are unexported and no exported constructor exists; callers obtain an Approval
// only from Gate.Decide (Proceed) or Codes.Verify. The zero value is invalid.
type Approval struct {
	opID       string
	digest     string
	principal  string
	channel    string
	approvedAt time.Time
	valid      bool
}

func newApproval(opID, digest, principal, channel string, approvedAt time.Time) Approval {
	return Approval{
		opID:       opID,
		digest:     digest,
		principal:  principal,
		channel:    channel,
		approvedAt: approvedAt.UTC(),
		valid:      true,
	}
}

// OpID returns the operation ID bound to this approval.
func (a Approval) OpID() string { return a.opID }

// Digest returns the canonical payload digest bound to this approval.
func (a Approval) Digest() string { return a.digest }

// Principal returns the principal ID bound to this approval.
func (a Approval) Principal() string { return a.principal }

// Channel returns the confirmation channel that produced this approval.
func (a Approval) Channel() string { return a.channel }

// ApprovedAt returns the UTC timestamp when this approval was granted.
func (a Approval) ApprovedAt() time.Time { return a.approvedAt }

// Valid reports whether this Approval was minted by package confirm.
// The zero value of Approval always returns false.
func (a Approval) Valid() bool { return a.valid }
