package dockerruntime

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/moby/moby/client"
)

var ErrWorkspaceTooLarge = errors.New("workspace archive exceed size limit")

const workspaceArchiveLimit = 10 << 20

func (r *Runtime) ExportWorkspace(
	ctx context.Context,
	id string,
) ([]byte, error) {
	ownedID, err := r.ownedContainerID(ctx, id)
	if err != nil {
		return nil, err
	}

	archive, err := r.cli.CopyFromContainer(ctx, ownedID, client.CopyFromContainerOptions{SourcePath: "/workspace"})
	if err != nil {
		return nil, fmt.Errorf("export workspace %s: %w", ownedID, err)
	}
	defer archive.Content.Close()

	data, err := io.ReadAll(io.LimitReader(archive.Content, workspaceArchiveLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read workspace archive %s: %w", ownedID, err)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if len(data) > workspaceArchiveLimit {
		return nil, fmt.Errorf("%w: maximum %d bytes", ErrWorkspaceTooLarge, workspaceArchiveLimit)
	}

	return data, nil
}
