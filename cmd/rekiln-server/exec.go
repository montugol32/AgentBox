package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type executeRequest struct {
	Argv []string `json:"argv"`
}

func registerExecRoute(
	mux *http.ServeMux,
	runtim sandboxRuntime,
	gates *sandboxGates,
	executionSlots chan struct{},
) {
	mux.HandleFunc("POST /sandboxes/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validSandboxID(id) {
			http.Error(w, "invalid sandbox ID", http.StatusBadRequest)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		defer r.Body.Close()

		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()

		var request executeRequest
		if err := decoder.Decode(&request); err != nil {
			http.Error(w, "invalid reques JSON", http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			http.Error(w, "expected one JSON object", http.StatusBadRequest)
			return
		}

		if len(request.Argv) == 0 || len(request.Argv) > 64 {
			http.Error(w, "argv must contain 1 to 64 argument", http.StatusBadRequest)
			return
		}

		if request.Argv[0] == "" {
			http.Error(w, "executable must not be empty", http.StatusBadRequest)
			return
		}

		for _, arg := range request.Argv {
			if strings.IndexByte(arg, 0) >= 0 {
				http.Error(w, "arguments must be not contain NUL byte", http.StatusBadRequest)
				return
			}
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		sandboxWaitStarted := time.Now()

		release, err := gates.acquire(ctx, id)
		if err != nil {
			http.Error(w, "operation wait canceles or wait timed out", http.StatusGatewayTimeout)
			return
		}
		defer release()

		sandboxWait := time.Since(sandboxWaitStarted)
		capacityWaitStarted := time.Now()

		select {
		case executionSlots <- struct{}{}:
			defer func() { <-executionSlots }()
		case <-ctx.Done():
			http.Error(w, "execution capacity wait canceled or timed out", http.StatusGatewayTimeout)
			return
		}

		// Cancellation and slot availability can happen together.
		if ctx.Err() != nil {
			http.Error(w, "execution canceled or timed out",
				http.StatusGatewayTimeout)
			return
		}

		capacityWait := time.Since(capacityWaitStarted)
		executionStarted := time.Now()

		result, err := runtim.Execute(ctx, id, request.Argv)

		log.Printf(
			"sandbox_exec sandbox_id=%s sandbox_wait_ms=%d "+
				"capacity_wait_ms=%d runtime_ms=%d exit_code=%d error=%v",
			id,
			sandboxWait.Milliseconds(),
			capacityWait.Milliseconds(),
			time.Since(executionStarted).Milliseconds(),
			result.ExitCode,
			err,
		)

		if err != nil {
			log.Printf("execute in sandbox %s: %v", id, err)

			switch {
			case errors.Is(err, dockerruntime.ErrSandboxNotFound):
				http.Error(w, "sandbox not found", http.StatusNotFound)
			case errors.Is(err, context.DeadlineExceeded):
				http.Error(w, "execution timed out", http.StatusGatewayTimeout)
			default:
				http.Error(w, "execution failed", http.StatusInternalServerError)
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")

		err = json.NewEncoder(w).Encode(map[string]any{
			"stdout":           result.Stdout,
			"stderr":           result.Stderr,
			"exit_code":        result.ExitCode,
			"stdout_truncated": result.StdoutTruncated,
			"stderr_truncated": result.StderrTruncated,
		})
		if err != nil {
			log.Printf("write execution response %s: %v", id, err)
		}
	})
}
