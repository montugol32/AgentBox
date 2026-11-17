package dockerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func TestIsRunning(t *testing.T) {
	tests := []struct {
		name        string
		state       *container.State
		unmanaged   bool
		status      int
		wantRunning bool
		wantErr     bool
		wantMissing bool
	}{
		{
			name: "running",
			state: &container.State{
				Status: container.StateRunning, Running: true,
			},
			wantRunning: true,
		},
		{
			name: "exited",
			state: &container.State{
				Status: container.StateExited,
			},
		},
		{
			name: "paused",
			state: &container.State{
				Status:  container.StateRunning,
				Running: true, Paused: true,
			},
		},
		{
			name: "restarting",
			state: &container.State{
				Status:  container.StateRunning,
				Running: true, Restarting: true,
			},
		},
		{
			name: "dead",
			state: &container.State{
				Status:  container.StateRunning,
				Running: true, Dead: true,
			},
		},
		{
			name:    "missing state",
			wantErr: true,
		},
		{
			name: "unmanaged",
			state: &container.State{
				Status: container.StateRunning, Running: true,
			},
			unmanaged:   true,
			wantErr:     true,
			wantMissing: true,
		},
		{
			name:        "missing container",
			status:      http.StatusNotFound,
			wantErr:     true,
			wantMissing: true,
		},
		{
			name:    "Docker failure",
			status:  http.StatusInternalServerError,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, req *http.Request) {
					if req.Method != http.MethodGet ||
						req.URL.Path != "/v1.53/containers/candidate/json" {
						t.Errorf("unexpected request: %s %s",
							req.Method, req.URL.Path)
						http.NotFound(w, req)
						return
					}

					w.Header().Set("Content-Type", "application/json")

					if tt.status != 0 {
						w.WriteHeader(tt.status)
						if err := json.NewEncoder(w).Encode(
							map[string]string{"message": "simulated Docker error"},
						); err != nil {
							t.Errorf("encode error response: %v", err)
						}
						return
					}

					labels := map[string]string{}
					if !tt.unmanaged {
						labels["agentbox.managed"] = "true"
					}

					info := container.InspectResponse{
						ID:    "candidate",
						State: tt.state,
						Config: &container.Config{
							Labels: labels,
						},
					}
					if err := json.NewEncoder(w).Encode(info); err != nil {
						t.Errorf("encode inspection: %v", err)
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
				context.Background(), time.Second,
			)
			defer cancel()

			running, err := runtime.IsRunning(ctx, "candidate")

			if running != tt.wantRunning {
				t.Errorf("running = %t, want %t",
					running, tt.wantRunning)
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("error = %v, wantErr = %t", err, tt.wantErr)
			}
			if errors.Is(err, ErrSandboxNotFound) != tt.wantMissing {
				t.Errorf("error = %v, wantMissing = %t",
					err, tt.wantMissing)
			}
		})
	}
}
