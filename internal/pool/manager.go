package pool

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type Runtime interface {
	Create(context.Context) (string, error)
	Start(context.Context, string) error
	IsRunning(context.Context, string) (bool, error)
	Remove(context.Context, string) error
}

type Manager struct {
	runtime Runtime
	ready   *ReadyQueue
}

func NewManager(runtime Runtime, capacity int) (*Manager, error) {
	ready, err := NewReadyQueue(capacity)
	if err != nil {
		return nil, err
	}

	return &Manager{
		runtime: runtime,
		ready:   ready,
	}, nil
}

func (m *Manager) WarmOne(ctx context.Context) (runErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}

	id, err := m.runtime.Create(ctx)
	if err != nil {
		return fmt.Errorf("create warm sandbox: %w", err)
	}

	queued := false

	defer func() {
		if queued {
			return
		}

		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		if err := m.runtime.Remove(cleanupCtx, id); err != nil {
			runErr = errors.Join(
				runErr,
				fmt.Errorf("cleanup warm sandbox :%s : %w", id, err),
			)
		}
	}()

	if err := m.runtime.Start(ctx, id); err != nil {
		return fmt.Errorf("start warm sandbox %s: %w", id, err)
	}

	running, err := m.runtime.IsRunning(ctx, id)
	if err != nil {
		return fmt.Errorf("inspect warm sandbox %s: %w", id, err)
	}
	if !running {
		return fmt.Errorf("warm sandbox %s is not running", id)
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := m.ready.Add(id); err != nil {
		return fmt.Errorf("queue warm sandbox %s: %w", id, err)
	}

	queued = true
	return nil
}

func (m *Manager) AcquireReady(
	ctx context.Context,
) (id string, acquired bool, runErr error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	candidateID, ok := m.ready.Take()
	if !ok {
		return "", false, nil
	}

	defer func() {
		if acquired {
			return
		}

		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		if err := m.runtime.Remove(cleanupCtx, candidateID); err != nil {
			runErr = errors.Join(
				runErr,
				fmt.Errorf(
					"cleanup acquired candidate %s: %w",
					candidateID,
					err,
				),
			)
		}
	}()

	running, err := m.runtime.IsRunning(ctx, candidateID)
	if err != nil {
		return "", false, fmt.Errorf(
			"inspect warm candidate %s: %w",
			candidateID,
			err,
		)
	}

	if err := ctx.Err(); err != nil {
		return "", false, err
	}

	if !running {
		return "", false, nil
	}

	return candidateID, true, nil
}

func (m *Manager) Close(ctx context.Context) error {
	ids := m.ready.Close()

	var cleanupErrors []error

	for _, id := range ids {
		if err := m.runtime.Remove(ctx, id); err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("remove idle warm sandbox %s: %w", id, err))
		}
	}

	return errors.Join(cleanupErrors...)
}

// Refill prepares the containers missing at the start of this pass.
// The lifecycle owner must ensure only one refill pass runs at a time.
func (m *Manager) Refill(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	missing := m.ready.Missing()

	for range missing {
		if err := m.WarmOne(ctx); err != nil {
			return fmt.Errorf("refill warm pool: %w", err)
		}
	}

	return nil
}
