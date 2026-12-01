package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/montugol32/rekiln/internal/checkpoint"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type workspaceExport interface {
	ExportWorkspace(context.Context, string) ([]byte, error)
}

type checkpointSaver interface {
	Save([]byte) (string, error)
}

func registerCheckpointRoutes(
	mux *http.ServeMux,
	runtime workspaceExport,
	store checkpointSaver,
	gates *sandboxGates,
) {
	mux.HandleFunc("POST /sandboxes/{id}/checkpoints", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validSandboxID(id) {
			http.Error(w, "invalid sandbox ID", http.StatusBadRequest)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		release, err := gates.acquire(ctx, id)
		if err != nil {
			http.Error(w, "checkpoint wait canceled or timed out",
				http.StatusGatewayTimeout)
			return
		}

		archive, err := func() ([]byte, error) {
			defer release()
			return runtime.ExportWorkspace(ctx, id)
		}()
		if err != nil {
			log.Printf("export checkpoint sandbox_id=%s: %v", id, err)

			switch {
			case errors.Is(err, dockerruntime.ErrSandboxNotFound):
				http.Error(w, "sandbox not found", http.StatusNotFound)
			case errors.Is(err, context.Canceled),
				errors.Is(err, context.DeadlineExceeded):
				http.Error(w, "checkpoint export canceled or timed out",
					http.StatusGatewayTimeout)
			case errors.Is(err, dockerruntime.ErrWorkspaceTooLarge):
				http.Error(w, "workspace exceeds checkpoint size limit",
					http.StatusRequestEntityTooLarge)
			default:
				http.Error(w, "could not export workspace",
					http.StatusInternalServerError)
			}
			return
		}
		if ctx.Err() != nil {
			http.Error(w, "checkpoint request canceled or timed out",
				http.StatusGatewayTimeout)
			return
		}

		checkpointID, err := store.Save(archive)
		if err != nil {
			log.Printf("save checkpoint sandbox_id=%s: %v", id, err)

			message := "could not save checkpoint"
			if errors.Is(err, checkpoint.ErrInvalidArchive) {
				message = "exported workspace is not a supported archive"
			}
			http.Error(w, message, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)

		if err := json.NewEncoder(w).Encode(struct {
			ID string `json:"id"`
		}{ID: checkpointID}); err != nil {
			log.Printf("write checkpoint response checkpoint_id=%s: %v",
				checkpointID, err)
		}
	})
}
