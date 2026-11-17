package pool

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type warmRuntime struct {
	calls      []string
	createErr  error
	startErr   error
	removeErr  error
	inspectErr error
	notRunning bool
	createFn   func(context.Context) (string, error)
	inspectFn  func(context.Context) (bool, error)
	removeFn   func(context.Context) error
}

func (f *warmRuntime) Create(ctx context.Context) (string, error) {
	f.calls = append(f.calls, "create")
	if f.createFn != nil {
		return f.createFn(ctx)
	}
	if f.createErr != nil {
		return "", f.createErr
	}
	return "fresh-id", nil
}

func TestWarmOneCreationFailure(t *testing.T) {
	createErr := errors.New("creation failed")
	runtime := &warmRuntime{createErr: createErr}
	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}

	err = manager.WarmOne(context.Background())
	if !errors.Is(err, createErr) {
		t.Errorf("error = %v, want creation error", err)
	}
	if !slices.Equal(runtime.calls, []string{"create"}) {
		t.Errorf("unexpected runtime calls: %v", runtime.calls)
	}
	if id, ok := manager.ready.Take(); ok {
		t.Errorf("failed creation queued a sandbox: %q", id)
	}
}

func (f *warmRuntime) Start(_ context.Context, id string) error {
	f.calls = append(f.calls, "start:"+id)
	return f.startErr
}

func (f *warmRuntime) IsRunning(
	ctx context.Context,
	id string,
) (bool, error) {
	f.calls = append(f.calls, "inspect:"+id)
	if f.inspectFn != nil {
		return f.inspectFn(ctx)
	}
	return !f.notRunning, f.inspectErr
}

func (f *warmRuntime) Remove(ctx context.Context, id string) error {
	f.calls = append(f.calls, "remove:"+id)
	if f.removeFn != nil {
		return f.removeFn(ctx)
	}
	return f.removeErr
}

func TestWarmOneCanceledBeforeCreate(t *testing.T) {
	runtime := &warmRuntime{}
	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = manager.WarmOne(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if len(runtime.calls) != 0 {
		t.Fatalf("canceled preparation called runtime: %v",
			runtime.calls)
	}
}

func TestWarmOneCancellationUsesIndependentCleanup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cleanupCalled := false

	runtime := &warmRuntime{
		inspectFn: func(context.Context) (bool, error) {
			// Simulate cancellation as readiness inspection completes.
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
			return nil
		},
	}

	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}

	err = manager.WarmOne(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !cleanupCalled {
		t.Error("cleanup was not attempted")
	}

	wantCalls := []string{
		"create",
		"start:fresh-id",
		"inspect:fresh-id",
		"remove:fresh-id",
	}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
	}
	if id, ok := manager.ready.Take(); ok {
		t.Errorf("canceled preparation queued a sandbox: %q", id)
	}
}

func TestWarmOneSuccess(t *testing.T) {
	runtime := &warmRuntime{}

	manager, err := NewManager(runtime, 1)
	if err != nil {
		t.Fatal(err)
	}

	if err := manager.WarmOne(context.Background()); err != nil {
		t.Fatalf("WarmOne failed: %v; calls: %v", err, runtime.calls)
	}

	wantCalls := []string{
		"create",
		"start:fresh-id",
		"inspect:fresh-id",
	}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", runtime.calls, wantCalls)
	}

	id, ok := manager.ready.Take()
	if !ok || id != "fresh-id" {
		t.Fatalf("Take = %q, %t; want fresh-id, true", id, ok)
	}

	if _, ok := manager.ready.Take(); ok {
		t.Fatal("sandbox was queued more than once")
	}
}

func TestWarmOneStartupFailure(t *testing.T) {
	startErr := errors.New("start failed")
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
			runtime := &warmRuntime{
				startErr:  startErr,
				removeErr: tt.removeErr,
			}

			manager, err := NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}

			err = manager.WarmOne(context.Background())

			if !errors.Is(err, startErr) {
				t.Errorf("error = %v, want startup error", err)
			}
			if tt.removeErr != nil &&
				!errors.Is(err, tt.removeErr) {
				t.Errorf("error = %v, want cleanup error too", err)
			}

			wantCalls := []string{
				"create",
				"start:fresh-id",
				"remove:fresh-id",
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v",
					runtime.calls, wantCalls)
			}

			if id, ok := manager.ready.Take(); ok {
				t.Errorf("failed sandbox was queued: %q", id)
			}
		})
	}
}

func TestWarmOneReadinessFailure(t *testing.T) {
	inspectErr := errors.New("inspection failed")

	tests := []struct {
		name       string
		inspectErr error
		notRunning bool
	}{
		{name: "inspection fails", inspectErr: inspectErr},
		{name: "container is not running", notRunning: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &warmRuntime{
				inspectErr: tt.inspectErr,
				notRunning: tt.notRunning,
			}
			manager, err := NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}

			err = manager.WarmOne(context.Background())
			if err == nil {
				t.Fatal("expected readiness failure")
			}
			if tt.inspectErr != nil &&
				!errors.Is(err, tt.inspectErr) {
				t.Errorf("inspection error was lost: %v", err)
			}

			wantCalls := []string{
				"create",
				"start:fresh-id",
				"inspect:fresh-id",
				"remove:fresh-id",
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v",
					runtime.calls, wantCalls)
			}
			if id, ok := manager.ready.Take(); ok {
				t.Errorf("unready sandbox was queued: %q", id)
			}
		})
	}
}

func TestWarmOneQueueRejection(t *testing.T) {
	tests := []struct {
		name    string
		closed  bool
		wantErr error
	}{
		{name: "full queue", wantErr: ErrFull},
		{name: "closed queue", closed: true, wantErr: ErrClosed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &warmRuntime{}
			manager, err := NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}

			if tt.closed {
				manager.ready.Close()
			} else {
				if err := manager.ready.Add("existing-id"); err != nil {
					t.Fatal(err)
				}
			}

			err = manager.WarmOne(context.Background())
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}

			wantCalls := []string{
				"create",
				"start:fresh-id",
				"inspect:fresh-id",
				"remove:fresh-id",
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v",
					runtime.calls, wantCalls)
			}

			if !tt.closed {
				id, ok := manager.ready.Take()
				if !ok || id != "existing-id" {
					t.Fatalf("existing entry changed: %q, %t", id, ok)
				}
				if id, ok := manager.ready.Take(); ok {
					t.Errorf("rejected sandbox was queued: %q", id)
				}
			}
		})
	}
}
