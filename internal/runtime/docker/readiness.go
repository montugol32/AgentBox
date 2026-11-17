package dockerruntime

import (
	"context"
	"fmt"

	"github.com/moby/moby/api/types/container"
)

func (r *Runtime) IsRunning(
	ctx context.Context,
	id string,
) (bool, error) {
	info, err := r.inspectOwnedContainer(ctx, id)
	if err != nil {
		return false, err
	}

	if info.State == nil {
		return false, fmt.Errorf("sandbox %s: missing container state", id)
	}

	state := info.State

	return state.Status == container.StateRunning &&
		state.Running &&
		!state.Paused &&
		!state.Restarting &&
		!state.Dead, nil
}
