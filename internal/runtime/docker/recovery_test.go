package dockerruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestRecoverCreated(t *testing.T) {
	tests := []struct {
		name         string
		owned        bool
		state        container.ContainerState
		age          time.Duration
		deleteStatus int
		wantDelete   bool
		wantRemoved  bool
		wantError    bool
	}{
		{
			name:        "old managed creation is removed",
			owned:       true,
			state:       container.StateCreated,
			age:         5 * time.Minute,
			wantDelete:  true,
			wantRemoved: true,
		},
		{
			name:  "recent creation is preserved",
			owned: true,
			state: container.StateCreated,
			age:   time.Minute,
		},
		{
			name:  "unmanaged container is preserved",
			state: container.StateCreated,
			age:   5 * time.Minute,
		},
		{
			name:  "running container is preserved",
			owned: true,
			state: container.StateRunning,
			age:   5 * time.Minute,
		},
		{
			name:         "container starts before deletion",
			owned:        true,
			state:        container.StateCreated,
			age:          5 * time.Minute,
			deleteStatus: http.StatusConflict,
			wantDelete:   true,
		},
		{
			name:         "container already disappeared",
			owned:        true,
			state:        container.StateCreated,
			age:          5 * time.Minute,
			deleteStatus: http.StatusNotFound,
			wantDelete:   true,
		},
		{
			name:         "unexpected removal error is reported",
			owned:        true,
			state:        container.StateCreated,
			age:          5 * time.Minute,
			deleteStatus: http.StatusInternalServerError,
			wantDelete:   true,
			wantError:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			labels := map[string]string{}
			if tt.owned {
				labels["agentbox.managed"] = "true"
			}

			candidate := container.Summary{
				ID:      "candidate",
				Labels:  labels,
				State:   tt.state,
				Created: time.Now().Add(-tt.age).Unix(),
			}

			var deleteCalls atomic.Int32

			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, req *http.Request) {
					w.Header().Set("Content-Type", "application/json")

					switch {
					case req.Method == http.MethodGet &&
						strings.HasSuffix(req.URL.Path, "/containers/json"):

						// Exercise our eligibility checks even if the daemon
						// returns a candidate outside the requested filters.
						if err := json.NewEncoder(w).Encode(
							[]container.Summary{candidate},
						); err != nil {
							t.Errorf("encode container list: %v", err)
						}

					case req.Method == http.MethodDelete &&
						strings.HasSuffix(req.URL.Path, "/containers/candidate"):

						deleteCalls.Add(1)

						force := req.URL.Query().Get("force")
						if force == "1" || force == "true" {
							t.Error("recovery must not force removal")
						}

						status := tt.deleteStatus
						if status == 0 {
							status = http.StatusNoContent
						}

						w.WriteHeader(status)

						if status != http.StatusNoContent {
							if err := json.NewEncoder(w).Encode(
								map[string]string{"message": "simulated Docker error"},
							); err != nil {
								t.Errorf("encode Docker error: %v", err)
							}
						}

					default:
						t.Errorf("unexpected Docker request: %s %s",
							req.Method, req.URL.Path)
						http.NotFound(w, req)
					}
				},
			))
			defer server.Close()

			cli, err := client.New(
				client.WithHost(server.URL),
				client.WithAPIVersion("1.53"),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()

			runtime := &Runtime{cli: cli}

			ctx, cancel := context.WithTimeout(
				context.Background(),
				5*time.Second,
			)
			defer cancel()

			removed, err := runtime.RecoverCreated(ctx, 3*time.Minute)

			if (err != nil) != tt.wantError {
				t.Errorf("error = %v, wantError = %t", err, tt.wantError)
			}

			var wantCalls int32
			if tt.wantDelete {
				wantCalls = 1
			}
			if got := deleteCalls.Load(); got != wantCalls {
				t.Errorf("DELETE calls = %d, want %d", got, wantCalls)
			}

			if tt.wantRemoved {
				if len(removed) != 1 || removed[0] != "candidate" {
					t.Errorf("removed = %v, want [candidate]", removed)
				}
			} else if len(removed) != 0 {
				t.Errorf("removed = %v, want none", removed)
			}
		})
	}
}
