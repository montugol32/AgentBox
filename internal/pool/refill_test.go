package pool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestRefillCapacity(t *testing.T) {
	tests := []struct {
		name     string
		existing int
		closed   bool
	}{
		{name: "empty queue"},
		{name: "partially full queue", existing: 1},
		{name: "full queue", existing: 3},
		{name: "closed queue", closed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			created := 0
			runtime := &warmRuntime{
				createFn: func(context.Context) (string, error) {
					created++
					return fmt.Sprintf("fresh-%d", created), nil
				},
			}
			manager, err := NewManager(runtime, 3)
			if err != nil {
				t.Fatal(err)
			}
			var wantIDs []string
			for index := range tt.existing {
				id := fmt.Sprintf("existing-%d", index)
				if err := manager.ready.Add(id); err != nil {
					t.Fatal(err)
				}
				wantIDs = append(wantIDs, id)
			}
			if tt.closed {
				manager.ready.Close()
			}

			if err := manager.Refill(context.Background()); err != nil {
				t.Fatal(err)
			}
			wantCreated := 3 - tt.existing
			if tt.closed {
				wantCreated = 0
			}
			if created != wantCreated {
				t.Errorf("created = %d, want %d", created, wantCreated)
			}
			var wantCalls []string
			for index := 1; index <= wantCreated; index++ {
				id := fmt.Sprintf("fresh-%d", index)
				wantIDs = append(wantIDs, id)
				wantCalls = append(wantCalls, "create", "start:"+id, "inspect:"+id)
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
			}
			var gotIDs []string
			for {
				id, ok := manager.ready.Take()
				if !ok {
					break
				}
				gotIDs = append(gotIDs, id)
			}
			if !slices.Equal(gotIDs, wantIDs) {
				t.Errorf("queued IDs = %v, want %v", gotIDs, wantIDs)
			}
		})
	}
}

func TestRefillStopsAfterFailureAndCanRetry(t *testing.T) {
	createErr := errors.New("creation failed")
	attempts := 0
	runtime := &warmRuntime{
		createFn: func(context.Context) (string, error) {
			attempts++
			if attempts == 2 {
				return "", createErr
			}
			return fmt.Sprintf("fresh-%d", attempts), nil
		},
	}
	manager, err := NewManager(runtime, 3)
	if err != nil {
		t.Fatal(err)
	}

	err = manager.Refill(context.Background())
	if !errors.Is(err, createErr) {
		t.Errorf("error = %v, want creation error", err)
	}
	wantCalls := []string{"create", "start:fresh-1", "inspect:fresh-1", "create"}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", runtime.calls, wantCalls)
	}
	if missing := manager.ready.Missing(); missing != 2 {
		t.Fatalf("missing = %d, want 2", missing)
	}

	if err := manager.Refill(context.Background()); err != nil {
		t.Fatal(err)
	}
	if attempts != 4 {
		t.Errorf("creation attempts = %d, want 4", attempts)
	}
	for _, want := range []string{"fresh-1", "fresh-3", "fresh-4"} {
		if id, ok := manager.ready.Take(); !ok || id != want {
			t.Errorf("Take = %q, %t; want %q, true", id, ok, want)
		}
	}
}

func TestRefillPreparationFailure(t *testing.T) {
	startErr := errors.New("startup failed")
	runtime := &warmRuntime{startErr: startErr}
	manager, err := NewManager(runtime, 3)
	if err != nil {
		t.Fatal(err)
	}
	err = manager.Refill(context.Background())
	if !errors.Is(err, startErr) {
		t.Errorf("error = %v, want startup error", err)
	}
	wantCalls := []string{"create", "start:fresh-id", "remove:fresh-id"}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
	}
	if missing := manager.ready.Missing(); missing != 3 {
		t.Errorf("missing = %d, want 3", missing)
	}
}

func TestRefillCanceled(t *testing.T) {
	runtime := &warmRuntime{}
	manager, err := NewManager(runtime, 2)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.Refill(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want canceled", err)
	}
	if len(runtime.calls) != 0 {
		t.Errorf("canceled refill called runtime: %v", runtime.calls)
	}
}

func TestRefillUsesBoundedSnapshot(t *testing.T) {
	created := 0
	runtime := &warmRuntime{
		createFn: func(context.Context) (string, error) {
			created++
			return fmt.Sprintf("fresh-%d", created), nil
		},
	}
	manager, err := NewManager(runtime, 2)
	if err != nil {
		t.Fatal(err)
	}
	runtime.inspectFn = func(context.Context) (bool, error) {
		// Consume an earlier queued entry while the next one is prepared.
		manager.ready.Take()
		return true, nil
	}
	if err := manager.Refill(context.Background()); err != nil {
		t.Fatal(err)
	}
	if created != 2 {
		t.Errorf("created = %d, want initial shortage of 2", created)
	}
	if missing := manager.ready.Missing(); missing != 1 {
		t.Errorf("missing = %d, want 1 left for a later pass", missing)
	}
}
