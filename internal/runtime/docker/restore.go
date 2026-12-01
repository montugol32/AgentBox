package dockerruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/moby/moby/client"
	"github.com/montugol32/rekiln/internal/checkpoint"
)

func (r *Runtime) CreateFromCheckpoint(
	ctx context.Context,
	archive []byte,
) (id string, runErr error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	prepared, err := checkpoint.PrepareRestoreArchive(archive)
	if err != nil {
		return "", err
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	candidateID, err := r.Create(ctx)
	if err != nil {
		return "", fmt.Errorf("create restore target: %w", err)
	}

	keepContainer := false

	defer func() {
		if keepContainer {
			return
		}

		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		err := r.Remove(cleanupCtx, candidateID)
		if err != nil && !errors.Is(err, ErrSandboxNotFound) {
			runErr = errors.Join(
				runErr,
				fmt.Errorf("cleanup restore target %s: %w", candidateID, err),
			)
		}
	}()

	_, err = r.cli.CopyToContainer(
		ctx,
		candidateID,
		client.CopyToContainerOptions{
			DestinationPath:           "/",
			Content:                   bytes.NewReader(prepared),
			CopyUIDGID:                true,
			AllowOverwriteDirWithFile: false,
		},
	)
	if err != nil {
		return "", fmt.Errorf("restore workspace %s: %w", candidateID, err)
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	keepContainer = true
	return candidateID, nil
}
