package dockerruntime

import (
	"context"
	"fmt"

	"crypto/rand"
	"errors"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/containerd/errdefs"
)

var ErrSandboxNotFound = errors.New("sandbox not found")

type Runtime struct {
	cli      *client.Client
	capacity *containerCapacity
}

func New() (*Runtime, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("create Docker client: %w", err)
	}
	return &Runtime{cli: cli}, nil
}

func (r *Runtime) Close() error {
	return r.cli.Close()
}

func (r *Runtime) Create(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	name := "rekiln-" + rand.Text()
	if err := r.reserveCapacity(name); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		r.releaseCapacity("name:" + name)
		return "", err
	}
	pidsLimit := int64(64)

	created, err := r.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:      "rekiln-c:dev",
			Cmd:        []string{"sleep", "600"},
			User:       "65534:65534",
			WorkingDir: "/workspace",
			Labels: map[string]string{
				managedLabel:       "true",
				legacyManagedLabel: "true",
			},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: "none",
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges:true"},
			Resources: container.Resources{
				Memory:    128 * 1024 * 1024,
				NanoCPUs:  1_000_000_000,
				PidsLimit: &pidsLimit,
			},
		},
	})
	if err != nil {
		return "", fmt.Errorf("create sandbox %s: %w", name, r.failedCreation(name, err))
	}
	if err := r.bindCapacity(name, created.ID); err != nil {
		return "", r.failedCreation(name, err)
	}
	return created.ID, nil
}

func (r *Runtime) Start(ctx context.Context, id string) error {
	_, err := r.cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
	if err != nil {
		return fmt.Errorf("start sandbox %s: %w", id, err)
	}
	return nil
}

func (r *Runtime) Remove(ctx context.Context, id string) error {

	containerID, err := r.ownedContainerID(ctx, id)
	if err != nil {
		return err
	}

	_, err = r.cli.ContainerRemove(
		ctx,
		containerID,
		client.ContainerRemoveOptions{Force: true},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			r.releaseCapacity(containerID)
			return fmt.Errorf("%w: %s", ErrSandboxNotFound, id)
		}
		return fmt.Errorf("remove sandbox %s: %w", containerID, err)
	}

	r.releaseCapacity(containerID)
	return nil
}
