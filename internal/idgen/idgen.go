// Package idgen is the ID seam (architecture section 6).
package idgen

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"sync"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// IDGen returns a new ID of the form "<prefix>_<suffix>".
type IDGen interface {
	New(prefix string) string
}

// ULID generates "<prefix>_<26-char Crockford ULID>" IDs, monotonic within one millisecond.
type ULID struct {
	mu       sync.Mutex
	clock    clock.Clock
	entropy  io.Reader
	lastMS   uint64
	lastRand [10]byte
	hasLast  bool
}

var _ IDGen = (*ULID)(nil)

// NewULID returns a ULID generator driven by the given clock and entropy source.
func NewULID(c clock.Clock, entropy io.Reader) *ULID {
	if c == nil {
		c = clock.Real{}
	}
	if entropy == nil {
		entropy = rand.Reader
	}
	return &ULID{
		clock:   c,
		entropy: entropy,
	}
}

// New implements IDGen.
func (u *ULID) New(prefix string) string {
	u.mu.Lock()
	defer u.mu.Unlock()

	nowMS := u.clock.Now().UnixMilli()
	var ms uint64
	if nowMS > 0 {
		ms = uint64(nowMS)
	}

	if !u.hasLast || ms > u.lastMS {
		if _, err := io.ReadFull(u.entropy, u.lastRand[:]); err != nil {
			panic("idgen: reading ULID entropy: " + err.Error())
		}
		u.lastMS = ms
		u.hasLast = true
	} else {
		// Same millisecond or slight clock regression: increment 80-bit random component.
		overflow := true
		for i := len(u.lastRand) - 1; i >= 0; i-- {
			u.lastRand[i]++
			if u.lastRand[i] != 0 {
				overflow = false
				break
			}
		}
		if overflow {
			panic("idgen: ULID entropy overflow within single millisecond")
		}
	}

	return prefix + "_" + encodeULID(u.lastMS, u.lastRand)
}

func encodeULID(ms uint64, entropy [10]byte) string {
	var buf [26]byte
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], ms)
	t0, t1, t2, t3, t4, t5 := ts[2], ts[3], ts[4], ts[5], ts[6], ts[7]

	buf[0] = crockford[(t0&0xE0)>>5]
	buf[1] = crockford[t0&0x1F]
	buf[2] = crockford[(t1&0xF8)>>3]
	buf[3] = crockford[((t1&0x07)<<2)|((t2&0xC0)>>6)]
	buf[4] = crockford[(t2&0x3E)>>1]
	buf[5] = crockford[((t2&0x01)<<4)|((t3&0xF0)>>4)]
	buf[6] = crockford[((t3&0x0F)<<1)|((t4&0x80)>>7)]
	buf[7] = crockford[(t4&0x7C)>>2]
	buf[8] = crockford[((t4&0x03)<<3)|((t5&0xE0)>>5)]
	buf[9] = crockford[t5&0x1F]

	encode40Bits(buf[10:18], entropy[0:5])
	encode40Bits(buf[18:26], entropy[5:10])
	return string(buf[:])
}

func encode40Bits(dst []byte, src []byte) {
	dst[0] = crockford[(src[0]&0xF8)>>3]
	dst[1] = crockford[((src[0]&0x07)<<2)|((src[1]&0xC0)>>6)]
	dst[2] = crockford[(src[1]&0x3E)>>1]
	dst[3] = crockford[((src[1]&0x01)<<4)|((src[2]&0xF0)>>4)]
	dst[4] = crockford[((src[2]&0x0F)<<1)|((src[3]&0x80)>>7)]
	dst[5] = crockford[(src[3]&0x7C)>>2]
	dst[6] = crockford[((src[3]&0x03)<<3)|((src[4]&0xE0)>>5)]
	dst[7] = crockford[src[4]&0x1F]
}
