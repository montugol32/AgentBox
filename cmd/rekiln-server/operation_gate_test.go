package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSandboxGatesDifferentSandboxes(t *testing.T) {
	var gates sandboxGates

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	releaseA, err := gates.acquire(ctx, "sandbox-a")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseA()

	// A remains locked. B must still be available.
	releaseB, err := gates.acquire(ctx, "sandbox-b")
	if err != nil {
		t.Fatalf("acquiring B while A is locked: %v", err)
	}
	defer releaseB()
}

func TestSandboxGatesSameSandboxWaits(t *testing.T) {
	var gates sandboxGates

	release, err := gates.acquire(context.Background(), "sandbox-a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		50*time.Millisecond,
	)
	defer cancel()

	secondRelease, err := gates.acquire(ctx, "sandbox-a")
	if secondRelease != nil {
		secondRelease()
		t.Fatal("second caller acquired an already locked sandbox")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}

	// Canceling the waiter must preserve the holder's entry.
	gates.mu.Lock()
	entry := gates.entries["sandbox-a"]
	remainingRefs := 0
	if entry != nil {
		remainingRefs = entry.refs
	}
	gates.mu.Unlock()

	if remainingRefs != 1 {
		t.Fatalf("references = %d, want 1", remainingRefs)
	}
}

func TestSandboxGatesReleaseAndReuse(t *testing.T) {
	var gates sandboxGates

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	for range 2 {
		release, err := gates.acquire(ctx, "sandbox-a")
		if err != nil {
			t.Fatal(err)
		}

		release()
		release() // Repeated release must be safe.

		gates.mu.Lock()
		count := len(gates.entries)
		gates.mu.Unlock()

		if count != 0 {
			t.Fatalf("remaining entries = %d, want 0", count)
		}
	}
}
