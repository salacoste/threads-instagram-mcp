package pdf

import (
	"container/list"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	// DefaultCacheMaxItems is the maximum number of cached PDFs (16).
	DefaultCacheMaxItems = 16
	// DefaultCacheMaxBytes is the maximum aggregate RAM across cached PDFs (32 MiB).
	DefaultCacheMaxBytes = 32 << 20
	// DefaultCacheTTL is the entry lifetime (15 minutes).
	DefaultCacheTTL = 15 * time.Minute
)

// CachedPDF represents one principal-owned PDF entry in PDFCache.
type CachedPDF struct {
	ID          string
	URI         string
	PrincipalID string
	Bytes       []byte
	Meta        RenderMeta
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

type cacheNode struct {
	entry CachedPDF
}

// PDFCache is a principal-scoped, bounded in-memory LRU cache backing
// threads-instagram-mcp://media-kit/{id}.pdf binary MCP resources.
type PDFCache struct {
	mu       sync.Mutex
	maxItems int
	maxBytes int
	ttl      time.Duration
	now      func() time.Time

	totalBytes int
	order      *list.List // front = most recently used
	items      map[string]*list.Element
}

// NewPDFCache constructs a bounded LRU PDFCache with safe defaults.
func NewPDFCache(maxItems, maxBytes int, ttl time.Duration, now func() time.Time) *PDFCache {
	if maxItems <= 0 {
		maxItems = DefaultCacheMaxItems
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if now == nil {
		now = time.Now
	}
	return &PDFCache{
		maxItems: maxItems,
		maxBytes: maxBytes,
		ttl:      ttl,
		now:      now,
		order:    list.New(),
		items:    make(map[string]*list.Element, maxItems),
	}
}

// Put stores a copy of pdfBytes owned by principalID and returns its resource ID and URI.
func (c *PDFCache) Put(principalID string, pdfBytes []byte, meta RenderMeta) (id, uri string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now().UTC()
	c.evictExpiredLocked(now)

	id = newCacheID()
	uri = fmt.Sprintf("threads-instagram-mcp://media-kit/%s.pdf", id)

	// If a single PDF exceeds maxBytes, still return its URI without caching it in RAM.
	if len(pdfBytes) > c.maxBytes {
		return id, uri
	}

	cp := slices.Clone(pdfBytes)
	entry := CachedPDF{
		ID:          id,
		URI:         uri,
		PrincipalID: principalID,
		Bytes:       cp,
		Meta:        meta,
		CreatedAt:   now,
		ExpiresAt:   now.Add(c.ttl),
	}

	for c.order.Len() >= c.maxItems || (c.totalBytes+len(cp) > c.maxBytes && c.order.Len() > 0) {
		c.evictOldestLocked()
	}

	el := c.order.PushFront(&cacheNode{entry: entry})
	c.items[id] = el
	c.totalBytes += len(cp)
	return id, uri
}

// Get retrieves a cached PDF strictly matching principalID and id.
// Returns (CachedPDF{}, false) if missing, expired, or owned by another principal.
func (c *PDFCache) Get(principalID, id string) (CachedPDF, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now().UTC()
	el, ok := c.items[id]
	if !ok {
		return CachedPDF{}, false
	}
	node, ok := el.Value.(*cacheNode)
	if !ok || node == nil {
		return CachedPDF{}, false
	}
	if now.After(node.entry.ExpiresAt) {
		c.removeElementLocked(el)
		return CachedPDF{}, false
	}
	if node.entry.PrincipalID != principalID {
		return CachedPDF{}, false
	}
	c.order.MoveToFront(el)
	out := node.entry
	out.Bytes = slices.Clone(node.entry.Bytes)
	return out, true
}

// Len returns the current number of cached entries.
func (c *PDFCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// TotalBytes returns the current aggregate byte size in cache.
func (c *PDFCache) TotalBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.totalBytes
}

func (c *PDFCache) evictExpiredLocked(now time.Time) {
	for el := c.order.Back(); el != nil; {
		prev := el.Prev()
		if node, ok := el.Value.(*cacheNode); ok && node != nil && now.After(node.entry.ExpiresAt) {
			c.removeElementLocked(el)
		}
		el = prev
	}
}

func (c *PDFCache) evictOldestLocked() {
	el := c.order.Back()
	if el != nil {
		c.removeElementLocked(el)
	}
}

func (c *PDFCache) removeElementLocked(el *list.Element) {
	if node, ok := el.Value.(*cacheNode); ok && node != nil {
		delete(c.items, node.entry.ID)
		c.totalBytes -= len(node.entry.Bytes)
		if c.totalBytes < 0 {
			c.totalBytes = 0
		}
	}
	c.order.Remove(el)
}

func newCacheID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "mk_" + hex.EncodeToString(b)
}
