package pool

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

func TestAcquireReady(t *testing.T) {
	inspectErr := errors.New("inspection failed")
	removeErr := errors.New("removal failed")

	tests := []struct {
		name         string
		queued       bool
		notRunning   bool
		inspectErr   error
		removeErr    error
		wantAcquired bool
		wantErr      error
	}{
		{name: "running candidate", queued: true, wantAcquired: true},
		{name: "empty queue"},
		{name: "stopped candidate", queued: true, notRunning: true},
		{
			name: "inspection fails", queued: true,
			inspectErr: inspectErr, wantErr: inspectErr,
		},
		{
			name: "stopped candidate cleanup fails", queued: true,
			notRunning: true, removeErr: removeErr, wantErr: removeErr,
		},
		{
			name: "inspection and cleanup fail", queued: true,
			inspectErr: inspectErr, removeErr: removeErr, wantErr: inspectErr,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &warmRuntime{
				notRunning: tt.notRunning,
				inspectErr: tt.inspectErr,
				removeErr:  tt.removeErr,
			}
			manager, err := NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}
			if tt.queued {
				if err := manager.ready.Add("candidate"); err != nil {
					t.Fatal(err)
				}
			}

			id, acquired, err := manager.AcquireReady(context.Background())
			if tt.wantErr == nil {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			} else if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.removeErr != nil && !errors.Is(err, tt.removeErr) {
				t.Errorf("cleanup error was lost: %v", err)
			}

			wantID := ""
			if tt.wantAcquired {
				wantID = "candidate"
			}
			if id != wantID || acquired != tt.wantAcquired {
				t.Errorf("result = %q, %t; want %q, %t",
					id, acquired, wantID, tt.wantAcquired)
			}

			var wantCalls []string
			if tt.queued {
				wantCalls = append(wantCalls, "inspect:candidate")
				if !tt.wantAcquired {
					wantCalls = append(wantCalls, "remove:candidate")
				}
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
			}
			if remaining, ok := manager.ready.Take(); ok {
				t.Errorf("candidate remained queued: %q", remaining)
			}
		})
	}
}

func TestAcquireReadyCanceledBeforeTake(t *testing.T) {
	runtime := &warmRuntime{}
	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ready.Add("candidate"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	id, acquired, err := manager.AcquireReady(ctx)
	if id != "" || acquired || !errors.Is(err, context.Canceled) {
		t.Errorf("result = %q, %t, %v; want empty, false, canceled", id, acquired, err)
	}
	if len(runtime.calls) != 0 {
		t.Errorf("canceled acquisition called runtime: %v", runtime.calls)
	}
	if id, ok := manager.ready.Take(); !ok || id != "candidate" {
		t.Errorf("canceled acquisition consumed candidate: %q, %t", id, ok)
	}
}

func TestAcquireReadyCancellationUsesIndependentCleanup(t *testing.T) {
	removeErr := errors.New("removal failed")
	tests := []struct {
		name      string
		removeErr error
	}{
		{name: "cleanup succeeds"},
		{name: "cleanup also fails", removeErr: removeErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cleanupCalled := false
			runtime := &warmRuntime{
				inspectFn: func(context.Context) (bool, error) {
					// Cancellation wins even when inspection reports running.
					cancel()
					return true, nil
				},
				removeFn: func(cleanupCtx context.Context) error {
					cleanupCalled = true
					if err := cleanupCtx.Err(); err != nil {
						t.Errorf("cleanup context already canceled: %v", err)
					}
					if _, ok := cleanupCtx.Deadline(); !ok {
						t.Error("cleanup context has no deadline")
					}
					return tt.removeErr
				},
			}
			manager, err := NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := manager.ready.Add("candidate"); err != nil {
				t.Fatal(err)
			}

			id, acquired, err := manager.AcquireReady(ctx)
			if id != "" || acquired || !errors.Is(err, context.Canceled) {
				t.Errorf("result = %q, %t, %v; want empty, false, canceled", id, acquired, err)
			}
			if tt.removeErr != nil && !errors.Is(err, tt.removeErr) {
				t.Errorf("cleanup error was lost: %v", err)
			}
			if !cleanupCalled {
				t.Error("cleanup was not attempted")
			}
			wantCalls := []string{"inspect:candidate", "remove:candidate"}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
			}
			if id, ok := manager.ready.Take(); ok {
				t.Errorf("canceled candidate was requeued: %q", id)
			}
		})
	}
}

func TestAcquireReadyConcurrentSingleHandout(t *testing.T) {
	runtime := &warmRuntime{}
	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ready.Add("candidate"); err != nil {
		t.Fatal(err)
	}

	type result struct {
		id       string
		acquired bool
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, 32)
	var workers sync.WaitGroup
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			id, acquired, err := manager.AcquireReady(context.Background())
			results <- result{id: id, acquired: acquired, err: err}
		}()
	}
	close(start)
	workers.Wait()
	close(results)

	handouts := 0
	for got := range results {
		if got.err != nil {
			t.Errorf("unexpected acquisition error: %v", got.err)
		}
		if got.acquired {
			handouts++
			if got.id != "candidate" {
				t.Errorf("unexpected handout: %q", got.id)
			}
		} else if got.id != "" {
			t.Errorf("unsuccessful acquisition returned ID: %q", got.id)
		}
	}
	if handouts != 1 {
		t.Errorf("handouts = %d, want 1", handouts)
	}
	// Only the winner inspects the single candidate. Read after all workers exit.
	if !slices.Equal(runtime.calls, []string{"inspect:candidate"}) {
		t.Errorf("unexpected runtime calls: %v", runtime.calls)
	}
}
