package dockerruntime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

type ExecResult struct {
	Stdout          string
	Stderr          string
	ExitCode        int
	StdoutTruncated bool
	StderrTruncated bool
}

func (r *Runtime) Execute(
	ctx context.Context,
	containerID string,
	argv []string,
) (result ExecResult, runErr error) {
	result.ExitCode = -1

	ownedID, err := r.ownedContainerID(ctx, containerID)
	if err != nil {
		return result, err
	}
	containerID = ownedID

	defer func() {
		if runErr == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()
		err := r.Remove(cleanupCtx, containerID)
		if err != nil && !errors.Is(err, ErrSandboxNotFound) {
			runErr = errors.Join(
				runErr,
				fmt.Errorf("retire sandbox after excution failure:%w ", err),
			)
		}
	}()

	created, err := r.cli.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		Cmd:          argv,
		AttachStdout: true,
		AttachStderr: true,
		TTY:          false,
	})
	if err != nil {
		return ExecResult{ExitCode: -1}, fmt.Errorf("create exec: %w", err)
	}

	attached, err := r.cli.ExecAttach(
		ctx,
		created.ID,
		client.ExecAttachOptions{},
	)
	if err != nil {
		return ExecResult{ExitCode: -1}, fmt.Errorf("attach exec: %w", err)
	}
	defer attached.Close()

	// The attached connection needs explicit cancellation handling.
	stopClose := context.AfterFunc(ctx, func() {
		attached.Conn.Close()
	})
	defer stopClose()

	const outputLimit = 1 << 20 // 1 MiB per stream.
	stdout := cappedBuffer{limit: outputLimit}
	stderr := cappedBuffer{limit: outputLimit}

	_, copyErr := stdcopy.StdCopy(
		&stdout,
		&stderr,
		attached.Reader,
	)

	result = ExecResult{
		Stdout:          stdout.buffer.String(),
		Stderr:          stderr.buffer.String(),
		ExitCode:        -1, // Unknown until Docker confirms completion.
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
	}

	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("execute canceled: %w", err)
	}
	if copyErr != nil {
		return result, fmt.Errorf("read exec output: %w", copyErr)
	}

	// Output can close slightly before Docker reports the process stopped.
	for {
		inspected, err := r.cli.ExecInspect(
			ctx,
			created.ID,
			client.ExecInspectOptions{},
		)
		if err != nil {
			return result, fmt.Errorf("inspect exec: %w", err)
		}

		if !inspected.Running {
			result.ExitCode = inspected.ExitCode
			return result, nil
		}

		select {
		case <-ctx.Done():
			return result, fmt.Errorf("wait for exec: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
