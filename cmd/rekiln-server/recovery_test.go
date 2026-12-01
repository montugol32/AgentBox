package main

import (
	"context"
	"testing"
	"time"
)

type recoveryFunc func(context.Context, time.Duration) ([]string, error)

func (f recoveryFunc) RecoverCreated(ctx context.Context, minAge time.Duration) ([]string, error) {
	return f(ctx, minAge)
}

func TestRecoveryWorkerStopBeforeTick(t *testing.T) {
	ticks := make(chan time.Time)
	called := make(chan struct{}, 1)
	runtime := recoveryFunc(func(context.Context, time.Duration) ([]string, error) {
		called <- struct{}{}
		return nil, nil
	})

	stop := startRecoveryWorkerWithTicks(runtime, ticks)
	stop()
	stop() // Repeated shutdown must also be safe.

	select {
	case <-called:
		t.Fatal("recovery ran without a tick")
	default:
	}
}

func TestRecoveryWorkerStopCancelsActivePass(t *testing.T) {
	ticks := make(chan time.Time, 1)
	started := make(chan context.Context, 1)
	finished := make(chan struct{})
	runtime := recoveryFunc(func(ctx context.Context, minAge time.Duration) ([]string, error) {
		if minAge != 3*time.Minute {
			t.Errorf("minimum age = %v, want 3m", minAge)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("recovery pass has no deadline")
		}
		started <- ctx
		<-ctx.Done()
		close(finished)
		return nil, ctx.Err()
	})

	stop := startRecoveryWorkerWithTicks(runtime, ticks)
	defer stop()
	ticks <- time.Now()

	var passCtx context.Context
	select {
	case passCtx = <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("recovery pass did not start")
	}

	stop()

	if err := passCtx.Err(); err != context.Canceled {
		t.Errorf("pass context error = %v, want context.Canceled", err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("stop returned before the active recovery pass finished")
	}
}
