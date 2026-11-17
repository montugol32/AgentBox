package pool

import (
	"errors"
	"sync"
	"testing"
)

func TestReadyQueueCapacityAndFIFO(t *testing.T) {
	q, err := NewReadyQueue(2)
	if err != nil {
		t.Fatal(err)
	}

	add := func(id string) {
		t.Helper()
		if err := q.Add(id); err != nil {
			t.Fatal(err)
		}
	}

	add("a")
	add("b")

	if err := q.Add("a"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate error = %v, want ErrDuplicate", err)
	}
	if err := q.Add("c"); !errors.Is(err, ErrFull) {
		t.Fatalf("capacity error = %v, want ErrFull", err)
	}

	if id, ok := q.Take(); !ok || id != "a" {
		t.Fatalf("first Take = %q, %t; want a, true", id, ok)
	}

	// Taking an entry frees capacity.
	add("c")

	for _, want := range []string{"b", "c"} {
		if id, ok := q.Take(); !ok || id != want {
			t.Fatalf("Take = %q, %t; want %q, true", id, ok, want)
		}
	}

	if id, ok := q.Take(); ok || id != "" {
		t.Fatalf("empty Take = %q, %t", id, ok)
	}
}

func TestReadyQueueCloseTransfersRemaining(t *testing.T) {
	q, err := NewReadyQueue(2)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := q.Add(id); err != nil {
			t.Fatal(err)
		}
	}

	// An acquired sandbox belongs to its caller, not shutdown cleanup.
	if id, ok := q.Take(); !ok || id != "a" {
		t.Fatalf("Take = %q, %t; want a, true", id, ok)
	}

	remaining := q.Close()
	if len(remaining) != 1 || remaining[0] != "b" {
		t.Fatalf("Close = %v, want [b]", remaining)
	}
	if remaining := q.Close(); len(remaining) != 0 {
		t.Fatalf("repeated Close = %v, want empty", remaining)
	}
	if err := q.Add("c"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Add after Close = %v, want ErrClosed", err)
	}
	if id, ok := q.Take(); ok || id != "" {
		t.Fatalf("Take after Close = %q, %t", id, ok)
	}
}

func TestReadyQueueRejectsInvalidInput(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		if _, err := NewReadyQueue(capacity); err == nil {
			t.Errorf("capacity %d accepted", capacity)
		}
	}

	q, err := NewReadyQueue(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add(""); err == nil {
		t.Fatal("empty sandbox ID accepted")
	}
	if _, ok := q.Take(); ok {
		t.Fatal("invalid addition changed queue contents")
	}
}

func TestReadyQueueConcurrentTake(t *testing.T) {
	q, err := NewReadyQueue(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Add("only-sandbox"); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	taken := make(chan string, 32)
	var workers sync.WaitGroup

	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			if id, ok := q.Take(); ok {
				taken <- id
			}
		}()
	}

	close(start)
	workers.Wait()
	close(taken)

	count := 0
	for id := range taken {
		count++
		if id != "only-sandbox" {
			t.Errorf("unexpected sandbox: %q", id)
		}
	}
	if count != 1 {
		t.Fatalf("successful acquisitions = %d, want 1", count)
	}
}

func TestReadyQueueMissing(t *testing.T) {
	q, err := NewReadyQueue(2)
	if err != nil {
		t.Fatal(err)
	}
	checkMissing := func(want int) {
		t.Helper()
		if got := q.Missing(); got != want {
			t.Errorf("Missing = %d, want %d", got, want)
		}
	}
	checkMissing(2)
	for index, id := range []string{"a", "b"} {
		if err := q.Add(id); err != nil {
			t.Fatal(err)
		}
		checkMissing(1 - index)
	}
	q.Take()
	checkMissing(1)
	q.Close()
	checkMissing(0)
}
