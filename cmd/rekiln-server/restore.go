package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
	"github.com/montugol32/rekiln/internal/checkpoint"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type checkpointLoader interface {
	Load(string) ([]byte, error)
}

type checkpointRestorer interface {
	CreateFromCheckpoint(context.Context, []byte) (string, error)
	Start(context.Context, string) error
	Remove(context.Context, string) error
}

func registerRestoreRoute(
	mux *http.ServeMux,
	runtime checkpointRestorer,
	store checkpointLoader,
) {
	mux.HandleFunc(
		"POST /checkpoints/{id}/restore",
		func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()

			fail := func(stage string, err error) {
				log.Printf("%s: %v", stage, err)
				status := http.StatusInternalServerError
				if errors.Is(err, admission.ErrCapacityExceeded) {
					status = http.StatusServiceUnavailable
				} else if errors.Is(err, context.Canceled) ||
					errors.Is(err, context.DeadlineExceeded) {
					status = http.StatusGatewayTimeout
				}
				http.Error(w, stage, status)
			}

			if err := ctx.Err(); err != nil {
				fail("restore request canceled or timed out", err)
				return
			}

			// Load validates the ID, archive hash, and archive contents.
			archive, err := store.Load(r.PathValue("id"))
			if err != nil {
				switch {
				case errors.Is(err, checkpoint.ErrInvalidCheckpointID):
					http.Error(w, "invalid checkpoint ID",
						http.StatusBadRequest)
				case errors.Is(err, checkpoint.ErrCheckpointNotFound):
					http.Error(w, "checkpoint not found",
						http.StatusNotFound)
				default:
					fail("could not load checkpoint", err)
				}
				return
			}

			if err := ctx.Err(); err != nil {
				fail("restore request canceled or timed out", err)
				return
			}

			id, err := runtime.CreateFromCheckpoint(ctx, archive)
			if err != nil {
				fail("could not restore checkpoint", err)
				return
			}

			// The runtime cleans up failed copies. After successful
			// creation, this handler owns cleanup until handoff.
			keepSandbox := false
			defer func() {
				if keepSandbox {
					return
				}

				cleanupCtx, cleanupCancel := context.WithTimeout(
					context.Background(), 10*time.Second,
				)
				defer cleanupCancel()

				err := runtime.Remove(cleanupCtx, id)
				if err != nil &&
					!errors.Is(err, dockerruntime.ErrSandboxNotFound) {
					log.Printf("cleanup restored sandbox %s: %v", id, err)
				}
			}()

			if err := runtime.Start(ctx, id); err != nil {
				fail("could not start restored sandbox", err)
				return
			}

			if err := ctx.Err(); err != nil {
				fail("restore request canceled or timed out", err)
				return
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)

			err = json.NewEncoder(w).Encode(createSandboxResponse{
				ID:     id,
				Status: "running",
			})
			if err != nil {
				log.Printf("write restored sandbox response %s: %v", id, err)
				return
			}

			keepSandbox = true
		},
	)
}
