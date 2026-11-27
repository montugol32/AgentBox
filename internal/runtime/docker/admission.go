package dockerruntime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"example.com/agentbox/internal/admission"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

type containerCapacity struct {
	mu           sync.Mutex
	limit        int
	limiter      *admission.Limiter
	reservations map[string]func()
}

// ConfigureAdmission adopts all existing managed containers, including stopped
// ones. Call once at startup, before workers or requests can use this Runtime.
// An over-limit inventory may be drained, but cannot grow.
func (r *Runtime) ConfigureAdmission(ctx context.Context, limit int) error {
	if limit < 1 {
		return fmt.Errorf("sandbox capacity must be positive")
	}
	if r.capacity != nil {
		return fmt.Errorf("sandbox admission is already configured")
	}
	listed, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", "agentbox.managed=true"),
	})
	if err != nil {
		return fmt.Errorf("list managed sandbox inventory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ids := make(map[string]bool)
	for _, item := range listed.Items {
		if item.Labels["agentbox.managed"] == "true" {
			if item.ID == "" {
				return fmt.Errorf("managed sandbox inventory contains an empty ID")
			}
			ids[item.ID] = true
		}
	}
	limiter, err := admission.New(max(limit, len(ids)))
	if err != nil {
		return err
	}
	capacity := &containerCapacity{
		limit: limit, limiter: limiter, reservations: make(map[string]func()),
	}
	for id := range ids {
		release, err := limiter.TryAcquire()
		if err != nil {
			return err
		}
		capacity.reservations[id] = release
	}
	r.capacity = capacity
	return nil
}

func (r *Runtime) reserveCapacity(name string) error {
	if r.capacity == nil {
		return nil
	}
	c := r.capacity
	c.mu.Lock()
	defer c.mu.Unlock()
	// The explicit count also prevents growth when adopted inventory was above
	// the configured limit and required a larger underlying limiter.
	if len(c.reservations) >= c.limit {
		return admission.ErrCapacityExceeded
	}
	release, err := c.limiter.TryAcquire()
	if err != nil {
		return err
	}
	c.reservations["name:"+name] = release
	return nil
}

func (r *Runtime) bindCapacity(name, id string) error {
	if r.capacity == nil {
		return nil
	}
	c := r.capacity
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || c.reservations[id] != nil {
		return fmt.Errorf("Docker returned an empty or duplicate sandbox ID")
	}
	key := "name:" + name
	release := c.reservations[key]
	if release == nil {
		return fmt.Errorf("sandbox creation has no capacity reservation")
	}
	c.reservations[id] = release
	delete(c.reservations, key)
	return nil
}

func (r *Runtime) releaseCapacity(key string) {
	if r.capacity == nil {
		return
	}
	c := r.capacity
	c.mu.Lock()
	defer c.mu.Unlock()
	if release := c.reservations[key]; release != nil {
		delete(c.reservations, key)
		release()
	}
}

// A failed create can still have created a container. Reconcile using its unique
// name and an independent context. A 404 after an ambiguous failure does not prove
// a still-running Docker creation will not finish later: keep that slot reserved.
func (r *Runtime) failedCreation(name string, createErr error) error {
	if r.capacity == nil {
		return createErr
	}
	if errdefs.IsInvalidArgument(createErr) || errdefs.IsNotFound(createErr) ||
		errdefs.IsConflict(createErr) ||
		errdefs.IsPermissionDenied(createErr) || errdefs.IsUnauthorized(createErr) ||
		errdefs.IsNotImplemented(createErr) {
		r.releaseCapacity("name:" + name)
		return createErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := r.inspectOwnedContainer(ctx, name)
	if err == nil {
		err = r.bindCapacity(name, info.ID)
		if err == nil {
			err = r.Remove(ctx, info.ID)
			if err == nil || errors.Is(err, ErrSandboxNotFound) {
				return createErr
			}
		}
	}
	log.Printf("sandbox capacity retained after uncertain creation name=%s: %v", name, err)
	return errors.Join(createErr, fmt.Errorf("creation outcome uncertain for %s; capacity retained: %w", name, err))
}

func (r *Runtime) releaseRecoveredCapacity(id string, names []string) {
	r.releaseCapacity(id)
	for _, name := range names {
		r.releaseCapacity("name:" + strings.TrimPrefix(name, "/"))
	}
}
