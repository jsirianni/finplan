package finance

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// Cancel at a specific checkpoint without racing a timer against the engine.
type checkpointContext struct {
	context.Context
	remaining atomic.Int32
	cancel    context.CancelFunc
}

func (c *checkpointContext) Err() error {
	if c.remaining.Add(-1) == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func cancelAt(t *testing.T, checkpoint int32) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	c := &checkpointContext{Context: ctx, cancel: cancel}
	c.remaining.Store(checkpoint)
	return c
}

func TestProjectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ProjectContext(ctx, Plan{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation before validation, got %v", err)
	}
	// Eight years, with one initial check before the annual and discount loops.
	for _, checkpoint := range []int32{4, 12} {
		out, err := ProjectContext(cancelAt(t, checkpoint), example(8))
		if !errors.Is(err, context.Canceled) || out.Rows != nil {
			t.Fatalf("checkpoint %d returned %d rows and %v", checkpoint, len(out.Rows), err)
		}
	}
}

func TestTodayCancellation(t *testing.T) {
	p := example(8)
	p.Assets[0].Amount = 10_000
	out := project(t, p)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := out.TodayContext(ctx, 300); !errors.Is(err, context.Canceled) || out.Rows[1].Assets != 10_000 {
		t.Fatalf("expected cancellation before conversion, got %v", err)
	}
	if err := out.TodayContext(cancelAt(t, 4), 300); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation during conversion, got %v", err)
	}
	if out.Rows[1].Assets >= 10_000 || out.Rows[8].Assets != 10_000 {
		t.Fatal("conversion did not stop between years")
	}
}
