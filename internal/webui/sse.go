package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
)

const (
	// DefaultSSERingSize is the bounded per-principal replay ring buffer capacity.
	DefaultSSERingSize = 256
	// DefaultSSEKeepalive is the SSE heartbeat comment interval.
	DefaultSSEKeepalive = 25 * time.Second
	sseSubBufferSize    = 64
)

// SSEEvent represents one real-time Web Studio event scoped to a single principal.
type SSEEvent struct {
	ID          int64
	Type        string
	PrincipalID string
	Payload     []byte
	At          time.Time
}

type sseSubscriber struct {
	principalID string
	sessionID   string
	ch          chan SSEEvent
	cancel      context.CancelFunc
}

type principalRing struct {
	nextID int64
	ring   []SSEEvent
	subs   map[*sseSubscriber]struct{}
}

// SSEBroker delivers principal-scoped Server-Sent Events with bounded per-principal
// replay buffers (256 events), Last-Event-ID catch-up, 25s keepalive, and immediate
// disconnect upon session revocation.
type SSEBroker struct {
	mu        sync.RWMutex
	clk       clock.Clock
	ringSize  int
	keepalive time.Duration
	tenants   map[string]*principalRing
	bySession map[string]map[*sseSubscriber]struct{}
}

// SSEOption configures an SSEBroker.
type SSEOption func(*SSEBroker)

// WithSSEKeepalive overrides the default 25s keepalive interval (useful in tests).
func WithSSEKeepalive(d time.Duration) SSEOption {
	return func(b *SSEBroker) {
		if d > 0 {
			b.keepalive = d
		}
	}
}

// WithSSERingSize overrides the per-principal ring buffer capacity (default 256).
func WithSSERingSize(n int) SSEOption {
	return func(b *SSEBroker) {
		if n > 0 {
			b.ringSize = n
		}
	}
}

// NewSSEBroker constructs a principal-scoped SSEBroker.
func NewSSEBroker(clk clock.Clock, opts ...SSEOption) *SSEBroker {
	if clk == nil {
		clk = clock.Real{}
	}
	b := &SSEBroker{
		clk:       clk,
		ringSize:  DefaultSSERingSize,
		keepalive: DefaultSSEKeepalive,
		tenants:   make(map[string]*principalRing),
		bySession: make(map[string]map[*sseSubscriber]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// Publish records an event in principalID's ring buffer and fans it out strictly to
// subscribers authenticated as principalID. Zero cross-principal event bleed.
func (b *SSEBroker) Publish(principalID, eventType string, data any) int64 {
	if b == nil {
		return 0
	}
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return 0
	}
	evType := strings.TrimSpace(eventType)
	if evType == "" {
		evType = "message"
	}
	payload, err := json.Marshal(data)
	if err != nil {
		payload = []byte("{}")
	}

	b.mu.Lock()
	tr := b.tenants[pid]
	if tr == nil {
		tr = &principalRing{
			subs: make(map[*sseSubscriber]struct{}),
		}
		b.tenants[pid] = tr
	}
	tr.nextID++
	ev := SSEEvent{
		ID:          tr.nextID,
		Type:        evType,
		PrincipalID: pid,
		Payload:     payload,
		At:          b.clk.Now().UTC(),
	}
	tr.ring = append(tr.ring, ev)
	if len(tr.ring) > b.ringSize {
		tr.ring = append([]SSEEvent(nil), tr.ring[len(tr.ring)-b.ringSize:]...)
	}

	subs := make([]*sseSubscriber, 0, len(tr.subs))
	for sub := range tr.subs {
		subs = append(subs, sub)
	}
	b.mu.Unlock()

	for _, sub := range subs {
		select {
		case sub.ch <- ev:
		default:
			// Slow consumer: drop oldest buffered item so broker never blocks publishers.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
	return ev.ID
}

// RevokeSession immediately terminates all active SSE connections bound to sessionID.
func (b *SSEBroker) RevokeSession(sessionID string) {
	if b == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	b.mu.Lock()
	subsMap := b.bySession[sessionID]
	cancels := make([]context.CancelFunc, 0, len(subsMap))
	for sub := range subsMap {
		if sub.cancel != nil {
			cancels = append(cancels, sub.cancel)
		}
	}
	b.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

func (b *SSEBroker) subscribe(
	principalID, sessionID string,
	lastEventID int64,
	cancel context.CancelFunc,
) (*sseSubscriber, []SSEEvent) {
	sub := &sseSubscriber{
		principalID: principalID,
		sessionID:   sessionID,
		ch:          make(chan SSEEvent, sseSubBufferSize),
		cancel:      cancel,
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	tr := b.tenants[principalID]
	if tr == nil {
		tr = &principalRing{
			subs: make(map[*sseSubscriber]struct{}),
		}
		b.tenants[principalID] = tr
	}
	tr.subs[sub] = struct{}{}

	if sessionID != "" {
		set := b.bySession[sessionID]
		if set == nil {
			set = make(map[*sseSubscriber]struct{})
			b.bySession[sessionID] = set
		}
		set[sub] = struct{}{}
	}

	var replay []SSEEvent
	if lastEventID > 0 {
		for _, ev := range tr.ring {
			if ev.ID > lastEventID {
				replay = append(replay, ev)
			}
		}
	}
	return sub, replay
}

func (b *SSEBroker) unsubscribe(sub *sseSubscriber) {
	if b == nil || sub == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if tr := b.tenants[sub.principalID]; tr != nil {
		delete(tr.subs, sub)
	}
	if sub.sessionID != "" {
		if set := b.bySession[sub.sessionID]; set != nil {
			delete(set, sub)
			if len(set) == 0 {
				delete(b.bySession, sub.sessionID)
			}
		}
	}
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	auth, ok := authContextFrom(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if s.sse == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "unavailable", "event broker is not initialized")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming_unsupported", "response writer does not support streaming")
		return
	}

	var lastID int64
	if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			lastID = parsed
		}
	}

	streamCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	sub, replay := s.sse.subscribe(auth.PrincipalID, auth.SessionID, lastID, cancel)
	defer s.sse.unsubscribe(sub)

	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	var sentID int64
	for _, ev := range replay {
		if err := writeSSEEvent(w, ev); err != nil {
			return
		}
		sentID = ev.ID
	}
	if len(replay) > 0 {
		flusher.Flush()
	}

	ticker := time.NewTicker(s.sse.keepalive)
	defer ticker.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case ev := <-sub.ch:
			if ev.ID <= sentID {
				continue
			}
			if !s.sessionStillAlive(streamCtx, r, auth) {
				return
			}
			if err := writeSSEEvent(w, ev); err != nil {
				return
			}
			sentID = ev.ID
			flusher.Flush()
		case <-ticker.C:
			if !s.sessionStillAlive(streamCtx, r, auth) {
				return
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, ev SSEEvent) error {
	_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, string(ev.Payload))
	return err
}
