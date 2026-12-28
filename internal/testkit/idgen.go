package testkit

import (
	"fmt"
	"sync"

	"github.com/salacoste/threads-instagram-mcp/internal/idgen"
)

// IDGen returns <prefix>_0001, <prefix>_0002, ... counting separately per prefix.
// It is safe for concurrent use; every generator has its own counters.
type IDGen struct {
	mu   sync.Mutex
	next map[string]int
}

var _ idgen.IDGen = (*IDGen)(nil)

// SeqIDGen returns a fresh sequential ID generator.
func SeqIDGen() *IDGen { return &IDGen{next: make(map[string]int)} }

// New implements idgen.IDGen.
func (g *IDGen) New(prefix string) string {
	g.mu.Lock()
	g.next[prefix]++
	n := g.next[prefix]
	g.mu.Unlock()
	return fmt.Sprintf("%s_%04d", prefix, n)
}
