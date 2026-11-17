package pool

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestManagerClosePreservesAcquiredSandbox(t *testing.T) {
	runtime := &warmRuntime{}
	manager, err := NewManager(runtime, 3)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"a", "b", "c"} {
		if err := manager.ready.Add(id); err != nil {
			t.Fatal(err)
		}
	}

	id, acquired, err := manager.AcquireReady(context.Background())
	if err != nil || !acquired || id != "a" {
		t.Fatalf("acquisition = %q, %t, %v", id, acquired, err)
	}

	if err := manager.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	wantCalls := []string{
		"inspect:a",
		"remove:b",
		"remove:c",
	}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", runtime.calls, wantCalls)
	}

	// Closing again must not repeat removals.
	if err := manager.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Errorf("repeated Close changed calls: %v", runtime.calls)
	}

	if err := manager.ready.Add("d"); !errors.Is(err, ErrClosed) {
		t.Errorf("Add after Close = %v, want ErrClosed", err)
	}
	if id, ok := manager.ready.Take(); ok {
		t.Errorf("closed queue returned sandbox %q", id)
	}
}

func TestManagerCloseContinuesAfterErrors(t *testing.T) {
	firstErr := errors.New("first removal failed")
	secondErr := errors.New("second removal failed")

	attempts := 0
	runtime := &warmRuntime{
		removeFn: func(context.Context) error {
			attempts++
			switch attempts {
			case 1:
				return firstErr
			case 2:
				return secondErr
			default:
				return nil
			}
		},
	}

	manager, err := NewManager(runtime, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if err := manager.ready.Add(id); err != nil {
			t.Fatal(err)
		}
	}

	err = manager.Close(context.Background())

	if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
		t.Errorf("error = %v, want both removal errors", err)
	}

	wantCalls := []string{"remove:a", "remove:b", "remove:c"}
	if !slices.Equal(runtime.calls, wantCalls) {
		t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
	}
}
