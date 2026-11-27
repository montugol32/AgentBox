package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunServerAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := runServer(ctx, newMux()); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled before serving", err)
	}
}

func TestStartupInventoryFailureStopsBeforeWarming(t *testing.T) {
	var inventoryRequests atomic.Int32
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/containers/json") {
			if strings.Contains(req.URL.Query().Get("filters"), `"status"`) {
				// Stale-created recovery succeeds before admission inventory fails.
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("[]"))
				return
			}
			inventoryRequests.Add(1)
			http.Error(w, "inventory unavailable", http.StatusInternalServerError)
			return
		}
		t.Errorf("unexpected Docker request before failed startup: %s %s", req.Method, req.URL.Path)
		http.NotFound(w, req)
	}))
	defer docker.Close()
	t.Chdir(t.TempDir())
	t.Setenv("AGENTBOX_MAX_EXECUTIONS", "1")
	t.Setenv("AGENTBOX_MAX_SANDBOXES", "2")
	t.Setenv("AGENTBOX_WARM_POOL_SIZE", "1")
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(docker.URL, "http://"))
	t.Setenv("DOCKER_API_VERSION", "1.53")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	if err := run(); err == nil || !strings.Contains(err.Error(), "initialize sandbox admission") {
		t.Fatalf("startup error = %v, want failed admission initialization", err)
	}
	if inventoryRequests.Load() != 1 {
		t.Fatalf("inventory requests = %d, want 1", inventoryRequests.Load())
	}
}

// Run in a separate process so the signal cannot interrupt the parent test suite.
func TestStartupSignalHelper(t *testing.T) {
	if os.Getenv("AGENTBOX_TEST_STARTUP_SIGNAL") != "1" {
		t.Skip("subprocess helper")
	}
	if err := run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup error = %v, want signal cancellation", err)
	}
}

func TestStartupSignalCleansPartiallyWarmedPool(t *testing.T) {
	firstID := strings.Repeat("a", 64)
	secondCreateStarted := make(chan struct{})
	releaseCreate := make(chan struct{})
	defer close(releaseCreate)
	var creates atomic.Int32
	var starts atomic.Int32
	var removals atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		encode := func(value any) {
			if err := json.NewEncoder(w).Encode(value); err != nil {
				t.Errorf("encode fake Docker response: %v", err)
			}
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.53")
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/containers/json"):
			encode([]any{})
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/containers/create"):
			if creates.Add(1) == 1 {
				w.WriteHeader(http.StatusCreated)
				encode(map[string]any{"Id": firstID, "Warnings": []string{}})
				return
			}
			// The first candidate is already queued; cancel during the next creation.
			close(secondCreateStarted)
			select {
			case <-req.Context().Done():
			case <-releaseCreate:
			}
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/containers/"+firstID+"/start"):
			starts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/containers/"+firstID+"/json"):
			encode(map[string]any{
				"Id":     firstID,
				"Config": map[string]any{"Labels": map[string]string{"agentbox.managed": "true"}},
				"State":  map[string]any{"Status": "running", "Running": true},
			})
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/containers/agentbox-") && strings.HasSuffix(req.URL.Path, "/json"):
			// Cancellation can lose a creation response. The runtime reconciles
			// its generated name using a fresh cleanup context.
			http.NotFound(w, req)
		case req.Method == http.MethodDelete && strings.HasSuffix(req.URL.Path, "/containers/"+firstID):
			removals.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Docker request: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	// Cleanup must release a blocked fake request before closing its server.
	t.Cleanup(server.Close)

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestStartupSignalHelper$")
	cmd.Env = append(os.Environ(),
		"AGENTBOX_TEST_STARTUP_SIGNAL=1",
		"AGENTBOX_MAX_EXECUTIONS=2",
		"AGENTBOX_WARM_POOL_SIZE=2",
		"AGENTBOX_MAX_SANDBOXES=2",
		"DOCKER_HOST=tcp://"+strings.TrimPrefix(server.URL, "http://"),
		"DOCKER_API_VERSION=1.53",
		"DOCKER_TLS_VERIFY=",
		"DOCKER_CERT_PATH=",
	)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var childErr error
	go func() {
		childErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	select {
	case <-secondCreateStarted:
	case <-done:
		t.Fatalf("startup exited before warming: %v\n%s", childErr, output.String())
	case <-ctx.Done():
		t.Fatal("startup never reached second container creation")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if childErr != nil {
			t.Fatalf("startup cancellation failed: %v\n%s", childErr, output.String())
		}
	case <-ctx.Done():
		t.Fatal("startup did not exit after interruption")
	}
	if creates.Load() != 2 || starts.Load() != 1 || removals.Load() != 1 {
		t.Errorf("creates=%d starts=%d removals=%d; want 2, 1, 1",
			creates.Load(), starts.Load(), removals.Load())
	}
}
