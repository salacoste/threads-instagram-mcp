package publish

import "context"

// ProgressFunc receives periodic progress updates during long-running media container polling
// (STORY-24-03, FR-218). progress is the current step or elapsed value, total is the expected
// total (or 0 when indeterminate), and message describes the current state.
type ProgressFunc func(ctx context.Context, progress, total float64, message string)

type progressKey struct{}

// WithProgress returns a child context carrying fn for ReportProgress calls.
// If fn is nil, ctx is returned unchanged (defaulting to context.Background() if ctx is nil).
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, fn)
}

// ReportProgress invokes any ProgressFunc attached to ctx via WithProgress.
// It is nil-safe (both ctx and missing/nil callback) and panic-safe (panics inside the
// callback are recovered and suppressed so polling is never aborted by a progress sink).
func ReportProgress(ctx context.Context, progress, total float64, message string) {
	if ctx == nil {
		return
	}
	fn, ok := ctx.Value(progressKey{}).(ProgressFunc)
	if !ok || fn == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	fn(ctx, progress, total, message)
}
