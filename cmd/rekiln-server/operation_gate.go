package main

import (
	"context"
	"sync"
)

type gateEntry struct {
	token chan struct{}
	refs  int
}

type sandboxGates struct {
	mu      sync.Mutex
	entries map[string]*gateEntry
}

func (g *sandboxGates) acquire(
	ctx context.Context,
	id string,
) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	g.mu.Lock()

	if g.entries == nil {
		g.entries = make(map[string]*gateEntry)
	}
	entry := g.entries[id]
	if entry == nil {
		entry = &gateEntry{
			token: make(chan struct{}, 1),
		}
		g.entries[id] = entry
	}
	entry.refs++

	g.mu.Unlock()

	select {
	case entry.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-entry.token
			g.dropReference(id, entry)
			return nil, err
		}

		var once sync.Once

		release := func() {
			once.Do(func() {
				<-entry.token
				g.dropReference(id, entry)
			})
		}

		return release, nil

	case <-ctx.Done():
		g.dropReference(id, entry)
		return nil, ctx.Err()
	}

}

func (g *sandboxGates) dropReference(id string, entry *gateEntry) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry.refs--
	if entry.refs == 0 {
		delete(g.entries, id)
	}
}
