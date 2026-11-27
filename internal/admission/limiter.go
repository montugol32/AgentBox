package admission

import (
	"errors"
	"fmt"
	"sync"
)

var ErrCapacityExceeded = errors.New("sandbox capacity exceeded")

// Limiter bounds outstanding reservations. Construct it with New.
type Limiter struct {
	slots chan struct{}
}

func New(limit int) (*Limiter, error) {
	if limit < 1 {
		return nil, fmt.Errorf("sandbox capacity must be positive")
	}

	return &Limiter{
		slots: make(chan struct{}, limit),
	}, nil
}

// TryAcquire reserves one slot without waiting.
// The returned release function is safe to call repeatedly and concurrently.
func (l *Limiter) TryAcquire() (release func(), err error) {
	select {
	case l.slots <- struct{}{}:
		var once sync.Once

		return func() {
			once.Do(func() {
				<-l.slots
			})
		}, nil

	default:
		return nil, ErrCapacityExceeded
	}
}
