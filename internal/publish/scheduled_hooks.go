package publish

import "context"

// OnPublishedHook is invoked after a scheduled operation transitions to PUBLISHED
// with a minted media_id (STORY-36-03 / FR-331).
// Implementations must be idempotent on replay and must never block or fail the
// already-published Meta operation.
type OnPublishedHook interface {
	OnOperationPublished(ctx context.Context, principalID, opID, mediaID string) error
}

// OnPublishedFunc adapts a plain function to OnPublishedHook.
type OnPublishedFunc func(ctx context.Context, principalID, opID, mediaID string) error

// OnOperationPublished implements OnPublishedHook.
func (f OnPublishedFunc) OnOperationPublished(ctx context.Context, principalID, opID, mediaID string) error {
	if f == nil {
		return nil
	}
	return f(ctx, principalID, opID, mediaID)
}
