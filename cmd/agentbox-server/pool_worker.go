package main

import (
	"context"
	"log"
	"sync"
	"time"
)

type poolRefiller interface {
	Refill(context.Context) error
}

func startPoolWorker(refiller poolRefiller) func() {
	ticker := time.NewTicker(time.Second)
	stopWorker := startPoolWorkerWithTicks(refiller, ticker.C)

	return func() {
		ticker.Stop()
		stopWorker()
	}
}

func startPoolWorkerWithTicks(
	refiller poolRefiller,
	ticks <-chan time.Time,
) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)

		refil := func() {
			if ctx.Err() != nil {
				return
			}

			passCtx, cancelPass := context.WithTimeout(ctx, 15*time.Second)

			err := refiller.Refill(passCtx)
			cancelPass()

			if err != nil && ctx.Err() == nil {
				log.Printf("warm pool refill failed: %v", err)
			}
		}

		refil()

		for {
			select {
			case <-ctx.Done():
				return
			case _, open := <-ticks:
				if !open {
					return
				}
				refil()
			}
		}
	}()

	var stopOnce sync.Once

	return func() {
		stopOnce.Do(cancel)
		<-done
	}
}
