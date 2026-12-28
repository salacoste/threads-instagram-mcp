package confirm_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-05-05-4
// FR-035 AC3
func FuzzRequestState(f *testing.F) {
	codec := confirm.NewStateCodec(testStateKey())
	exp := testkit.T0.Add(15 * time.Minute)
	now := testkit.T0.Add(time.Minute)
	valid := codec.Seal("op_0001", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "p1", exp)

	// Seed corpus: valid state plus AC2 mutations.
	f.Add(valid)
	f.Add("")
	f.Add("!!!not-base64!!!")
	f.Add(valid[:len(valid)-1])
	if raw, err := base64.RawURLEncoding.DecodeString(valid); err == nil {
		rawFlip0 := append([]byte(nil), raw...)
		rawFlip0[0] ^= 0x01
		f.Add(base64.RawURLEncoding.EncodeToString(rawFlip0))

		rawFlipLast := append([]byte(nil), raw...)
		rawFlipLast[len(rawFlipLast)-1] ^= 0x01
		f.Add(base64.RawURLEncoding.EncodeToString(rawFlipLast))
	}
	otherCodec := confirm.NewStateCodec([]byte("fedcba9876543210fedcba9876543210"))
	f.Add(otherCodec.Seal("op_0001", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "p1", exp))

	f.Fuzz(func(t *testing.T, input string) {
		claims, err := codec.Open(input, now)
		if err != nil {
			return
		}
		// Any input accepted by Open MUST be byte-identical to Seal with the test key.
		reEncoded := codec.Seal(claims.OpID, claims.Digest, claims.Principal, claims.ExpiresAt)
		if input != reEncoded {
			t.Fatalf("Open accepted non-canonical/forged input %q (re-encoded %q)", input, reEncoded)
		}
	})
}
