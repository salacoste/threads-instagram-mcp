package testkit

import (
	"context"
	"sync"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// RecordingNotifier is a domain.Notifier that records every notification. The zero value is ready to use.
// It is safe for concurrent use.
type RecordingNotifier struct {
	mu   sync.Mutex
	list []domain.Notification
}

var _ domain.Notifier = (*RecordingNotifier)(nil)

// Notify appends n.
func (r *RecordingNotifier) Notify(ctx context.Context, n domain.Notification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, n)
	return nil
}

// Notifications returns a copy of the recorded notifications in call order.
func (r *RecordingNotifier) Notifications() []domain.Notification {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.Notification, len(r.list))
	copy(out, r.list)
	return out
}

// Reset clears the recorded notifications.
func (r *RecordingNotifier) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = nil
}
