package admission

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestNewRejectsInvalidLimits(t *testing.T) {
	for _, limit := range []int{0, -1, -10} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			limiter, err := New(limit)
			if err == nil || limiter != nil {
				t.Fatalf("New(%d) = (%v, %v), want nil limiter and error", limit, limiter, err)
			}
		})
	}
}

func TestCapacityAndReuse(t *testing.T) {
	for _, limit := range []int{1, 3, 10} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			limiter := newLimiter(t, limit)
			releases := make([]func(), 0, limit)
			for range limit {
				release := acquire(t, limiter)
				t.Cleanup(release)
				releases = append(releases, release)
			}
			assertFull(t, limiter)

			releases[0]()
			t.Cleanup(acquire(t, limiter))
			assertFull(t, limiter)
		})
	}
}

func TestRepeatedReleaseDoesNotFreeAnotherReservation(t *testing.T) {
	limiter := newLimiter(t, 2)
	first := acquire(t, limiter)
	t.Cleanup(first)
	t.Cleanup(acquire(t, limiter))

	first()
	first()
	t.Cleanup(acquire(t, limiter))
	assertFull(t, limiter)
}

func TestConcurrentCallersCannotExceedCapacity(t *testing.T) {
	const limit = 7
	const callers = 128
	limiter := newLimiter(t, limit)
	type result struct {
		release func()
		err     error
	}
	results := make(chan result, callers)
	start := make(chan struct{})
	for range callers {
		go func() {
			<-start
			release, err := limiter.TryAcquire()
			results <- result{release, err}
		}()
	}
	close(start)

	var releases []func()
	rejected := 0
	// Keep every successful reservation held until all callers have tried.
	for range callers {
		got := <-results
		if got.err == nil {
			if got.release == nil {
				t.Fatal("successful acquisition returned no release function")
			}
			t.Cleanup(got.release)
			releases = append(releases, got.release)
		} else {
			if !errors.Is(got.err, ErrCapacityExceeded) || got.release != nil {
				t.Fatalf("rejected acquisition: release present=%t, error=%v; want nil release and capacity error", got.release != nil, got.err)
			}
			rejected++
		}
	}
	if len(releases) != limit || rejected != callers-limit {
		t.Fatalf("reserved=%d rejected=%d, want %d and %d", len(releases), rejected, limit, callers-limit)
	}
	assertFull(t, limiter)

	for _, release := range releases {
		release()
	}
	for range limit {
		t.Cleanup(acquire(t, limiter))
	}
	assertFull(t, limiter)
}

func TestConcurrentDuplicateRelease(t *testing.T) {
	limiter := newLimiter(t, 2)
	first := acquire(t, limiter)
	t.Cleanup(first)
	t.Cleanup(acquire(t, limiter))

	var workers sync.WaitGroup
	for range 64 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			first()
		}()
	}
	workers.Wait()

	// Duplicate releases must free exactly one slot, preserving the second.
	t.Cleanup(acquire(t, limiter))
	assertFull(t, limiter)
}

func newLimiter(t *testing.T, limit int) *Limiter {
	t.Helper()
	limiter, err := New(limit)
	if err != nil {
		t.Fatal(err)
	}
	return limiter
}

func acquire(t *testing.T, limiter *Limiter) func() {
	t.Helper()
	release, err := limiter.TryAcquire()
	if err != nil || release == nil {
		t.Fatalf("acquisition failed: %v", err)
	}
	return release
}

func assertFull(t *testing.T, limiter *Limiter) {
	t.Helper()
	release, err := limiter.TryAcquire()
	if release != nil {
		t.Cleanup(release)
	}
	if !errors.Is(err, ErrCapacityExceeded) || release != nil {
		t.Fatalf("full acquisition: release present=%t, error=%v; want nil release and capacity error", release != nil, err)
	}
}
