package publish_test

import (
	"context"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/publish"
)

// T-24-03-1
// FR-218
func TestProgress_NilAndPanicSafe(t *testing.T) {
	// Nil context and missing callback must be no-ops.
	var nilCtx context.Context
	publish.ReportProgress(nilCtx, 1, 2, "nil ctx")
	publish.ReportProgress(context.Background(), 1, 2, "no callback")

	// Nil callback attached via WithProgress must be a no-op.
	ctxNil := publish.WithProgress(context.Background(), nil)
	publish.ReportProgress(ctxNil, 1, 2, "nil callback")

	// WithProgress(nilCtx, fn) must produce a valid non-nil context and invoke fn.
	var called bool
	ctxFromNil := publish.WithProgress(nilCtx, func(_ context.Context, progress, total float64, message string) {
		called = true
		if progress != 1 || total != 3 || message != "polling" {
			t.Errorf("got (%v, %v, %q), want (1, 3, %q)", progress, total, message, "polling")
		}
	})
	publish.ReportProgress(ctxFromNil, 1, 3, "polling")
	if !called {
		t.Fatal("expected callback to be invoked from WithProgress(nil, fn)")
	}

	// Panic inside callback must be recovered without propagating.
	ctxPanic := publish.WithProgress(context.Background(), func(_ context.Context, _, _ float64, _ string) {
		panic("boom")
	})
	publish.ReportProgress(ctxPanic, 2, 3, "panic test")
}

// T-24-03-2
// FR-218
func TestProgress_MultipleCyclesAndNestedOverride(t *testing.T) {
	type event struct {
		progress float64
		total    float64
		message  string
	}
	var outer []event
	ctx := publish.WithProgress(context.Background(), func(_ context.Context, p, tot float64, msg string) {
		outer = append(outer, event{p, tot, msg})
	})

	publish.ReportProgress(ctx, 1, 2, "IN_PROGRESS")
	publish.ReportProgress(ctx, 2, 2, "FINISHED")

	if len(outer) != 2 {
		t.Fatalf("len(outer) = %d, want 2", len(outer))
	}
	if outer[0] != (event{1, 2, "IN_PROGRESS"}) || outer[1] != (event{2, 2, "FINISHED"}) {
		t.Fatalf("outer events = %+v", outer)
	}

	var inner []event
	child := publish.WithProgress(ctx, func(_ context.Context, p, tot float64, msg string) {
		inner = append(inner, event{p, tot, msg})
	})
	publish.ReportProgress(child, 1, 1, "child")
	if len(inner) != 1 || len(outer) != 2 {
		t.Fatalf("nested override mismatch: inner=%+v outer=%+v", inner, outer)
	}
}
