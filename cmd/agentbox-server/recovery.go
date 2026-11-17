package main

import (
	"context"
	"log"
	"sync"
	"time"
)

type recoveryRuntime interface {
	RecoverCreated(context.Context, time.Duration) ([]string, error)
}

func startRecoveryWorker(runtime recoveryRuntime) func() {
	ticker := time.NewTicker(time.Minute)
	stopWorker := startRecoveryWorkerWithTicks(runtime, ticker.C)

	return func() {
		ticker.Stop()
		stopWorker()
	}
}

func startRecoveryWorkerWithTicks(runtime recoveryRuntime, ticks <-chan time.Time) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		for {
			select {
			case <-ctx.Done():
				return

			case _, open := <-ticks:
				if !open {
					return
				}
				if ctx.Err() != nil {
					return
				}
				passCtx, cancelPass := context.WithTimeout(ctx, 15*time.Second)

				removed, err := runtime.RecoverCreated(
					passCtx,
					3*time.Minute,
				)
				cancelPass()

				for _, id := range removed {
					log.Printf("periodic recovery removed stale created sandbox: %s", id)
				}

				if err != nil && ctx.Err() == nil {
					log.Printf("periodic recovery failed: %v", err)
				}
			}
		}
	}()
	var stopOnce sync.Once

	return func() {
		stopOnce.Do(cancel)
		<-done
	}
}
