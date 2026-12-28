package domain

import (
	"context"
	"time"
)

// Operation is the single write aggregate (architecture section 8.1, table operations).
type Operation struct {
	ID               string
	PrincipalID      string
	AccountID        string
	Kind             string
	Phase            Phase
	Version          int64
	IntentJSON       string
	PayloadDigest    string
	PreviewText      string
	ConfirmChannel   string
	ApprovedBy       string
	ApprovedAt       time.Time
	ExpiresAt        time.Time
	ScheduledAt      time.Time
	ContainerIDsJSON string
	MediaID          string
	Permalink        string
	ErrorJSON        string
	Attempts         int
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// AccountRef identifies a connected Meta account.
type AccountRef struct {
	ID         string
	Platform   string
	MetaUserID string
	Handle     string
}

// Notification is a message for the human or the client (architecture section 6, Notifier).
type Notification struct {
	Kind    string
	OpID    string
	Message string
}

// Notifier is the Notifier port.
type Notifier interface {
	Notify(ctx context.Context, n Notification) error
}
