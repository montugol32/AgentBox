package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/montugol32/rekiln/internal/admission"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

const testSandboxID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type fakeRuntime struct {
	createErr  error
	startErr   error
	removeErr  error
	calls      []string
	execErr    error
	execResult dockerruntime.ExecResult
	execArgv   []string
}

func (f *fakeRuntime) Create(ctx context.Context) (string, error) {
	f.calls = append(f.calls, "create")
	if f.createErr != nil {
		return "", f.createErr
	}
	return testSandboxID, nil
}

func (f *fakeRuntime) Start(ctx context.Context, id string) error {
	f.calls = append(f.calls, "start:"+id)
	return f.startErr
}

func (f *fakeRuntime) Remove(ctx context.Context, id string) error {
	f.calls = append(f.calls, "remove:"+id)
	return f.removeErr
}
func (f *fakeRuntime) Execute(
	ctx context.Context,
	id string,
	argv []string,
) (dockerruntime.ExecResult, error) {
	f.calls = append(f.calls, "execute:"+id)
	f.execArgv = slices.Clone(argv)
	return f.execResult, f.execErr
}

func TestCreateSandbox(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		createErr  error
		startErr   error
		wantStatus int
		wantCalls  []string
	}{
		{
			name:       "success keeps sandbox",
			method:     http.MethodPost,
			wantStatus: http.StatusCreated,
			wantCalls: []string{
				"create",
				"start:" + testSandboxID,
			},
		},
		{
			name:       "capacity exhausted",
			method:     http.MethodPost,
			createErr:  fmt.Errorf("reserve: %w", admission.ErrCapacityExceeded),
			wantStatus: http.StatusServiceUnavailable,
			wantCalls:  []string{"create"},
		},
		{
			name:       "creation failure",
			method:     http.MethodPost,
			createErr:  errors.New("Docker unavailable"),
			wantStatus: http.StatusServiceUnavailable,
			wantCalls:  []string{"create"},
		},
		{
			name:       "startup failure removes sandbox",
			method:     http.MethodPost,
			startErr:   errors.New("container failed to start"),
			wantStatus: http.StatusInternalServerError,
			wantCalls: []string{
				"create",
				"start:" + testSandboxID,
				"remove:" + testSandboxID,
			},
		},
		{
			name:       "unsupported method",
			method:     http.MethodGet,
			wantStatus: http.StatusMethodNotAllowed,
			wantCalls:  nil,
		},
		{
			name:       "DELETE is rejected",
			method:     http.MethodDelete,
			wantStatus: http.StatusMethodNotAllowed,
			wantCalls:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &fakeRuntime{
				createErr: tt.createErr,
				startErr:  tt.startErr,
			}

			mux := newMux()
			registerSandboxRoutes(mux, runtime, 2)

			req := httptest.NewRequest(tt.method, "/sandboxes", nil)
			recorder := httptest.NewRecorder()

			mux.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d",
					recorder.Code, tt.wantStatus)
			}

			if !slices.Equal(runtime.calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v",
					runtime.calls, tt.wantCalls)
			}

			if tt.wantStatus == http.StatusMethodNotAllowed {
				if got := recorder.Header().Get("Allow"); got != http.MethodPost {
					t.Errorf("Allow = %q, want POST", got)
				}
			}

			if tt.wantStatus == http.StatusCreated {
				if got := recorder.Header().Get("X-AgentBox-Allocation-Source"); got != "cold" {
					t.Errorf("legacy allocation source = %q, want cold", got)
				}
				if got := recorder.Header().Get("X-Rekiln-Allocation-Source"); got != "cold" {
					t.Errorf("allocation source = %q, want cold with pool disabled", got)
				}
				if got := recorder.Header().Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", got)
				}

				var body struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				}

				if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
					t.Fatalf("invalid response JSON: %v", err)
				}

				if body.ID != testSandboxID || body.Status != "running" {
					t.Errorf("unexpected response: %+v", body)
				}
			}
		})
	}
}

func TestDeleteSandbox(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		removeErr  error
		wantStatus int
		wantCalls  []string
	}{
		{
			name:       "successful deletion",
			method:     http.MethodDelete,
			wantStatus: http.StatusNoContent,
			wantCalls:  []string{"remove:" + testSandboxID},
		},
		{
			name:   "sandbox not found",
			method: http.MethodDelete,
			// Wrapping checks that the handler uses errors.Is.
			removeErr: fmt.Errorf(
				"lookup failed: %w",
				dockerruntime.ErrSandboxNotFound,
			),
			wantStatus: http.StatusNotFound,
			wantCalls:  []string{"remove:" + testSandboxID},
		},
		{
			name:       "Docker failure",
			method:     http.MethodDelete,
			removeErr:  errors.New("Docker unavailable"),
			wantStatus: http.StatusInternalServerError,
			wantCalls:  []string{"remove:" + testSandboxID},
		},
		{
			name:       "deadline exceeded",
			method:     http.MethodDelete,
			removeErr:  context.DeadlineExceeded,
			wantStatus: http.StatusGatewayTimeout,
			wantCalls:  []string{"remove:" + testSandboxID},
		},
		{
			name:       "unsupported method",
			method:     http.MethodGet,
			wantStatus: http.StatusMethodNotAllowed,
			wantCalls:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &fakeRuntime{
				removeErr: tt.removeErr,
			}

			mux := newMux()
			registerSandboxRoutes(mux, runtime, 2)

			req := httptest.NewRequest(
				tt.method,
				"/sandboxes/"+testSandboxID,
				nil,
			)
			recorder := httptest.NewRecorder()

			mux.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d",
					recorder.Code, tt.wantStatus)
			}

			if !slices.Equal(runtime.calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v",
					runtime.calls, tt.wantCalls)
			}

			if tt.wantStatus == http.StatusNoContent {
				if recorder.Body.Len() != 0 {
					t.Errorf("body = %q, want empty body",
						recorder.Body.String())
				}
			}

			if tt.wantStatus == http.StatusMethodNotAllowed {
				if got := recorder.Header().Get("Allow"); got != http.MethodDelete {
					t.Errorf("Allow = %q, want DELETE", got)
				}
			}
		})
	}
}
