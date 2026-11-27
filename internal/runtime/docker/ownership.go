package dockerruntime

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func (r *Runtime) inspectOwnedContainer(
	ctx context.Context,
	id string,
) (container.InspectResponse, error) {
	inspected, err := r.cli.ContainerInspect(
		ctx,
		id,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			r.releaseCapacity(id)
			return container.InspectResponse{}, fmt.Errorf("%w: %s", ErrSandboxNotFound, id)
		}
		return container.InspectResponse{},
			fmt.Errorf("inspect sandbox %s: %w", id, err)
	}
	info := inspected.Container

	if info.Config == nil || info.Config.Labels["agentbox.managed"] != "true" {
		return container.InspectResponse{},
			fmt.Errorf("%w: %s", ErrSandboxNotFound, id)
	}

	return info, nil
}

func (r *Runtime) ownedContainerID(
	ctx context.Context,
	id string,
) (string, error) {
	info, err := r.inspectOwnedContainer(ctx, id)
	if err != nil {
		return "", err
	}

	return info.ID, nil
}
