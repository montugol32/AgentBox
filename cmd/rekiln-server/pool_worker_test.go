package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/pool"
)

// Catch manager/worker method mismatches before production integration.
var _ poolRefiller = (*pool.Manager)(nil)

type refillFunc func(context.Context) error

func (f refillFunc) Refill(ctx context.Context) error {
	return f(ctx)
}

func waitForPoolPass(t *testing.T, calls <-chan context.Context) context.Context {
	t.Helper()
	select {
	case ctx := <-calls:
		if _, ok := ctx.Deadline(); !ok {
			t.Error("refill pass has no deadline")
		}
		return ctx
	case <-time.After(2 * time.Second):
		t.Fatal("refill pass did not start")
		return nil
	}
}

func TestPoolWorkerInitialPassAndRetryOnTick(t *testing.T) {
	ticks := make(chan time.Time)
	calls := make(chan context.Context, 2)
	refiller := refillFunc(func(ctx context.Context) error {
		calls <- ctx
		return errors.New("temporary refill failure")
	})
	stop := startPoolWorkerWithTicks(refiller, ticks)
	defer stop()

	// No tick is sent before this call: initial warming must be immediate.
	first := waitForPoolPass(t, calls)
	select {
	case ticks <- time.Now():
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not accept retry tick")
	}
	second := waitForPoolPass(t, calls)
	if first.Err() != context.Canceled {
		t.Errorf("completed pass context error = %v, want canceled", first.Err())
	}

	stop()
	stop() // Shutdown is safe to repeat.
	if second.Err() != context.Canceled {
		t.Errorf("second pass context error = %v, want canceled", second.Err())
	}
	select {
	case <-calls:
		t.Error("unexpected extra refill pass")
	default:
	}
}

func TestPoolWorkerStopCancelsAndWaitsForActivePass(t *testing.T) {
	ticks := make(chan time.Time, 1)
	started := make(chan context.Context, 1)
	canceled := make(chan struct{})
	allowCleanup := make(chan struct{})
	finished := make(chan struct{})
	var callCount atomic.Int32
	refiller := refillFunc(func(ctx context.Context) error {
		if callCount.Add(1) != 1 {
			t.Error("another pass started while shutting down")
			return nil
		}
		started <- ctx
		<-ctx.Done()
		close(canceled)
		// Simulate cleanup that must finish before stop returns.
		<-allowCleanup
		close(finished)
		return ctx.Err()
	})
	stop := startPoolWorkerWithTicks(refiller, ticks)
	var releaseOnce sync.Once
	releaseCleanup := func() { releaseOnce.Do(func() { close(allowCleanup) }) }
	defer func() {
		releaseCleanup()
		stop()
	}()

	passCtx := waitForPoolPass(t, started)
	ticks <- time.Now() // A queued tick must not create a parallel pass.
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not cancel the active pass")
	}
	if passCtx.Err() != context.Canceled {
		t.Errorf("active context error = %v, want canceled", passCtx.Err())
	}
	select {
	case <-stopped:
		t.Error("stop returned before active cleanup finished")
	default:
	}

	releaseCleanup()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return after cleanup finished")
	}
	select {
	case <-finished:
	default:
		t.Error("stop returned without the active pass finishing")
	}
	if got := callCount.Load(); got != 1 {
		t.Errorf("refill passes = %d, want 1", got)
	}
}
