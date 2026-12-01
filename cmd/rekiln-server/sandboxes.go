package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type readyAcquirer interface {
	AcquireReady(context.Context) (string, bool, error)
}

type sandboxRuntime interface {
	Create(context.Context) (string, error)
	Start(context.Context, string) error
	Remove(context.Context, string) error
	Execute(context.Context, string, []string) (dockerruntime.ExecResult, error)
}

type createSandboxResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func registerSandboxRoutes(
	mux *http.ServeMux,
	runtime sandboxRuntime,
	maxExecutions int,
) {
	registerSandboxRoutesWithPool(mux, runtime, maxExecutions, nil)
}

func registerSandboxRoutesWithPool(
	mux *http.ServeMux,
	runtime sandboxRuntime,
	maxExecutions int,
	warmPool readyAcquirer,
) *sandboxGates {
	//operationGate := make(chan struct{}, 1)
	gates := &sandboxGates{}
	executionSlots := make(chan struct{}, maxExecutions)

	registerExecRoute(mux, runtime, gates, executionSlots)
	mux.HandleFunc("/sandboxes", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		allocationStarted := time.Now()

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		var id string
		var err error
		var fromPool bool

		if warmPool != nil {
			id, fromPool, err = warmPool.AcquireReady(ctx)
			if err != nil {
				log.Printf("acquire warm sandbox: %v", err)
				http.Error(w, "could not acquire warm sandbox",
					http.StatusServiceUnavailable)
				return
			}
		}

		if !fromPool {
			id, err = runtime.Create(ctx)
			if err != nil {
				log.Printf("create sandbox: %v", err)
				if errors.Is(err, admission.ErrCapacityExceeded) {
					http.Error(w, "sandbox capacity exhausted", http.StatusServiceUnavailable)
					return
				}
				http.Error(w, "could not create sandbox", http.StatusServiceUnavailable)
				return
			}
		}

		keepSandbox := false

		defer func() {
			if keepSandbox {
				return
			}

			cleanupCtx, cleanupCancel := context.WithTimeout(
				context.Background(),
				10*time.Second,
			)
			defer cleanupCancel()

			if err := runtime.Remove(cleanupCtx, id); err != nil {
				log.Printf("cleanup sandbox %s: %v", id, err)
			}
		}()

		if !fromPool {
			if err := runtime.Start(ctx, id); err != nil {
				log.Printf("start sandbox %s: %v", id, err)
				http.Error(w, "could not start sandbox", http.StatusInternalServerError)
				return
			}
		}

		source := "cold"
		if fromPool {
			source = "warm"
		}

		w.Header().Set("X-Rekiln-Allocation-Source", source)
		w.Header().Set("X-AgentBox-Allocation-Source", source)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)

		err = json.NewEncoder(w).Encode(createSandboxResponse{
			ID:     id,
			Status: "running",
		})
		if err != nil {
			log.Printf("write sandbox response %s : %v", id, err)
			return
		}

		keepSandbox = true

		log.Printf(
			"sandbox_alloc sandbox_id=%s source=%s allocation_ms=%d",
			id,
			source,
			time.Since(allocationStarted).Milliseconds(),
		)
	})

	mux.HandleFunc("DELETE /sandboxes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validSandboxID(id) {
			http.Error(w, "invalid sandbox ID", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		release, err := gates.acquire(ctx, id)
		if err != nil {
			http.Error(w, "operation wait canceled or timeout", http.StatusGatewayTimeout)
			return
		}
		defer release()

		err = runtime.Remove(ctx, id)
		if err != nil {
			switch {
			case errors.Is(err, dockerruntime.ErrSandboxNotFound):
				http.Error(w, "sandbox not found", http.StatusNotFound)
			case errors.Is(err, context.DeadlineExceeded):
				http.Error(w, "sandbox removal time out", http.StatusGatewayTimeout)
			default:
				log.Printf("delete sandbox %s: %v", id, err)
				http.Error(w, "could not remove sandbox", http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	return gates
}
