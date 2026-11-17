package pool

import (
	"errors"
	"fmt"
	"sync"
)

var (
	ErrClosed    = errors.New("ready queue is closed")
	ErrFull      = errors.New("ready queue is full")
	ErrDuplicate = errors.New("sandbox is already queued")
)

type ReadyQueue struct {
	mu       sync.Mutex
	capacity int
	ids      []string
	closed   bool
}

func NewReadyQueue(capacity int) (*ReadyQueue, error) {
	if capacity < 1 {
		return nil, fmt.Errorf("ready queue capacity must be positive")
	}

	return &ReadyQueue{
		capacity: capacity,
	}, nil
}

// Add transfers a fresh container into the queue on success.
// On error, the caller remains responsible for the container.
func (q *ReadyQueue) Add(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed {
		return ErrClosed
	}
	if id == "" {
		return fmt.Errorf("sandbox ID must not be empty")
	}

	for _, existing := range q.ids {
		if existing == id {
			return ErrDuplicate
		}
	}

	if len(q.ids) >= q.capacity {
		return ErrFull
	}

	q.ids = append(q.ids, id)
	return nil
}

// Take transfers the oldest queued container to the caller.
// The caller must check readiness before handing it to a client.
func (q *ReadyQueue) Take() (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed || len(q.ids) == 0 {
		return "", false
	}

	id := q.ids[0]

	copy(q.ids, q.ids[1:])
	q.ids[len(q.ids)-1] = ""
	q.ids = q.ids[:len(q.ids)-1]

	return id, true
}

// Close prevents further additions and returns the remaining containers.
// The caller must remove those containers from Docker.
func (q *ReadyQueue) Close() []string {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed {
		return nil
	}

	q.closed = true

	ids := q.ids
	q.ids = nil

	return ids
}

func (q *ReadyQueue) Missing() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed {
		return 0
	}

	return q.capacity - len(q.ids)
}
