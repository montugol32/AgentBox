package dockerruntime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func (r *Runtime) RecoverCreated(
	ctx context.Context,
	minAge time.Duration,
) ([]string, error) {
	if minAge <= 0 {
		return nil, fmt.Errorf("recovery minimum age must be positive")
	}

	filters := make(client.Filters).
		Add("label", "agentbox.managed=true").
		Add("status", "created")

	listed, err := r.cli.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: filters,
	})
	if err != nil {
		return nil, fmt.Errorf("list recovery candidates: %w", err)
	}

	cutoff := time.Now().Add(-minAge)
	var removed []string
	var recoveryErr error

	for _, candidate := range listed.Items {
		// Check the eligibility conditions explicitly.
		if candidate.Labels["agentbox.managed"] != "true" ||
			candidate.State != container.StateCreated ||
			candidate.Created <= 0 ||
			!time.Unix(candidate.Created, 0).Before(cutoff) {
			continue
		}

		if err := ctx.Err(); err != nil {
			recoveryErr = errors.Join(recoveryErr, err)
			break
		}

		_, err := r.cli.ContainerRemove(
			ctx,
			candidate.ID,
			client.ContainerRemoveOptions{Force: false},
		)
		if err != nil {
			// Another operation may have removed or started it.
			if errdefs.IsNotFound(err) || errdefs.IsConflict(err) {
				if errdefs.IsNotFound(err) {
					r.releaseRecoveredCapacity(candidate.ID, candidate.Names)
				}
				continue
			}

			recoveryErr = errors.Join(
				recoveryErr,
				fmt.Errorf("recover sandbox %s: %w", candidate.ID, err),
			)
			continue
		}

		r.releaseRecoveredCapacity(candidate.ID, candidate.Names)
		removed = append(removed, candidate.ID)
	}

	return removed, recoveryErr
}
