package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
	"github.com/montugol32/rekiln/internal/checkpoint"
	"github.com/montugol32/rekiln/internal/pool"

	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type healthResponse struct {
	Status string `json:"status"`
}

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		err := json.NewEncoder(w).Encode(healthResponse{Status: "ok"})
		if err != nil {
			log.Printf("encode health response: %v", err)
		}
	})

	return mux
}

func runServer(signalCtx context.Context, mux *http.ServeMux) error {
	if err := signalCtx.Err(); err != nil {
		return err
	}
	server := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
	}

	serverErrors := make(chan error, 1)

	go func() {
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-signalCtx.Done():
		log.Print("Shutdown requested")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		if closeErr := server.Close(); closeErr != nil {
			log.Printf("force close server: %v", closeErr)
		}
		return fmt.Errorf("shutdown HTTP server: %w", err)
	}

	err := <-serverErrors
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve HTTP: %w", err)
	}

	log.Print("server stopped")
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (runErr error) {

	signalCtx, stopSignal := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignal()

	maxExecutions, err := loadExecutionLimit()
	if err != nil {
		return err
	}

	warmPoolSize, err := loadWarmPoolSize()
	if err != nil {
		return err
	}

	maxSandboxes, err := loadSandboxLimit()
	if err != nil {
		return err
	}
	if warmPoolSize > maxSandboxes {
		return fmt.Errorf(
			"REKILN_WARM_POOL_SIZE (%d) must not exceed REKILN_MAX_SANDBOXES (%d)",
			warmPoolSize,
			maxSandboxes,
		)
	}

	checkpointStore, err := checkpoint.NewStore("artifacts/checkpoints")
	if err != nil {
		return fmt.Errorf("initialize checkpoint store: %w", err)
	}

	runtime, err := dockerruntime.New()
	if err != nil {
		return err
	}
	defer runtime.Close()

	recoveryCtx, cancelRecovery := context.WithTimeout(
		signalCtx,
		15*time.Second,
	)

	removed, recoveryErr := runtime.RecoverCreated(
		recoveryCtx,
		3*time.Minute,
	)
	cancelRecovery()

	for _, id := range removed {
		log.Printf("recovered stale created sandbox: %s", id)
	}

	if recoveryErr != nil {
		return fmt.Errorf("startup recovery: %w", recoveryErr)
	}

	admissionCtx, cancelAdmission := context.WithTimeout(signalCtx, 15*time.Second)
	err = runtime.ConfigureAdmission(admissionCtx, maxSandboxes)
	cancelAdmission()
	if err != nil {
		return fmt.Errorf("initialize sandbox admission: %w", err)
	}

	stopRecovery := startRecoveryWorker(runtime)
	defer stopRecovery()

	var warmPool readyAcquirer

	if warmPoolSize > 0 {
		manager, err := pool.NewManager(runtime, warmPoolSize)
		if err != nil {
			return err
		}

		defer func() {
			cleanupCtx, cancel := context.WithTimeout(
				context.Background(),
				30*time.Second,
			)
			defer cancel()

			if err := manager.Close(cleanupCtx); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("close warm pool: %w", err))
			}
		}()

		warmCtx, cancelwarm := context.WithTimeout(signalCtx, 30*time.Second)
		err = manager.Refill(warmCtx)
		cancelwarm()

		if err != nil && !errors.Is(err, admission.ErrCapacityExceeded) {
			return fmt.Errorf("initial warm pool fill: %w", err)
		}

		stopPoolWorker := startPoolWorker(manager)
		defer stopPoolWorker()

		warmPool = manager
	}

	log.Printf("server configuration: max_executions=%d warm_pool_size=%d max_sandboxes=%d", maxExecutions, warmPoolSize, maxSandboxes)

	mux := newMux()
	gates := registerSandboxRoutesWithPool(mux, runtime, maxExecutions, warmPool)

	registerCheckpointRoutes(mux, runtime, checkpointStore, gates)
	registerRestoreRoute(mux, runtime, checkpointStore)

	return runServer(signalCtx, mux)
}
