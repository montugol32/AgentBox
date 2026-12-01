package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/montugol32/rekiln/internal/pool"
)

var _ readyAcquirer = (*pool.Manager)(nil)

type readyAcquirerFunc func(context.Context) (string, bool, error)

func (f readyAcquirerFunc) AcquireReady(ctx context.Context) (string, bool, error) {
	return f(ctx)
}

func TestCreateSandboxWithPool(t *testing.T) {
	warmID := strings.Repeat("b", 64)
	tests := []struct {
		name       string
		method     string
		acquired   bool
		acquireErr error
		createErr  error
		startErr   error
		wantStatus int
		wantID     string
		wantCalls  []string
	}{
		{
			name: "warm hit skips creation and startup", method: http.MethodPost,
			acquired:  true,
			createErr: errors.New("must not create"), startErr: errors.New("must not start"),
			wantStatus: http.StatusCreated, wantID: warmID,
			wantCalls: []string{"acquire"},
		},
		{
			name: "pool miss falls back to cold allocation", method: http.MethodPost,
			wantStatus: http.StatusCreated, wantID: testSandboxID,
			wantCalls: []string{"acquire", "create", "start:" + testSandboxID},
		},
		{
			name: "acquisition failure does not fall back", method: http.MethodPost,
			acquireErr: errors.New("pool inspection or cleanup failed"),
			wantStatus: http.StatusServiceUnavailable, wantCalls: []string{"acquire"},
		},
		{
			name: "cold creation failure", method: http.MethodPost,
			createErr:  errors.New("creation failed"),
			wantStatus: http.StatusServiceUnavailable, wantCalls: []string{"acquire", "create"},
		},
		{
			name: "cold startup failure cleans up", method: http.MethodPost,
			startErr: errors.New("startup failed"), wantStatus: http.StatusInternalServerError,
			wantCalls: []string{"acquire", "create", "start:" + testSandboxID, "remove:" + testSandboxID},
		},
		{
			name: "unsupported method never acquires", method: http.MethodGet,
			wantStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &fakeRuntime{createErr: tt.createErr, startErr: tt.startErr}
			warmPool := readyAcquirerFunc(func(ctx context.Context) (string, bool, error) {
				runtime.calls = append(runtime.calls, "acquire")
				if _, ok := ctx.Deadline(); !ok {
					t.Error("acquisition context has no deadline")
				}
				if tt.acquired {
					return warmID, true, tt.acquireErr
				}
				return "", false, tt.acquireErr
			})
			mux := newMux()
			registerSandboxRoutesWithPool(mux, runtime, 2, warmPool)
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, httptest.NewRequest(tt.method, "/sandboxes", nil))

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d; body: %s", recorder.Code, tt.wantStatus, recorder.Body.String())
			}
			if !slices.Equal(runtime.calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, tt.wantCalls)
			}
			wantSource := ""
			if tt.wantStatus == http.StatusCreated {
				wantSource = "cold"
				if tt.acquired {
					wantSource = "warm"
				}
			}
			if got := recorder.Header().Get("X-Rekiln-Allocation-Source"); got != wantSource {
				t.Errorf("allocation source = %q, want %q", got, wantSource)
			}
			if tt.wantStatus == http.StatusCreated {
				if got := recorder.Header().Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", got)
				}
				var body createSandboxResponse
				if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body.ID != tt.wantID || body.Status != "running" {
					t.Errorf("response = %+v, want ID %q and running", body, tt.wantID)
				}
			}
			if tt.wantStatus == http.StatusMethodNotAllowed && recorder.Header().Get("Allow") != http.MethodPost {
				t.Errorf("Allow = %q, want POST", recorder.Header().Get("Allow"))
			}
		})
	}
}

type failingSandboxResponse struct {
	header     http.Header
	status     int
	writeCalls int
	onWrite    func()
}

func (w *failingSandboxResponse) Header() http.Header    { return w.header }
func (w *failingSandboxResponse) WriteHeader(status int) { w.status = status }
func (w *failingSandboxResponse) Write([]byte) (int, error) {
	w.writeCalls++
	w.onWrite()
	return 0, errors.New("client disconnected")
}

type sandboxCleanupRuntime struct {
	*fakeRuntime
	t *testing.T
}

func (r *sandboxCleanupRuntime) Remove(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		r.t.Errorf("cleanup context already canceled: %v", err)
	}
	if _, ok := ctx.Deadline(); !ok {
		r.t.Error("cleanup context has no deadline")
	}
	return r.fakeRuntime.Remove(ctx, id)
}

func TestCreateSandboxResponseFailureCleansUp(t *testing.T) {
	for _, fromPool := range []bool{false, true} {
		name := "cold fallback"
		if fromPool {
			name = "warm hit"
		}
		t.Run(name, func(t *testing.T) {
			runtime := &sandboxCleanupRuntime{fakeRuntime: &fakeRuntime{}, t: t}
			warmID := strings.Repeat("b", 64)
			warmPool := readyAcquirerFunc(func(context.Context) (string, bool, error) {
				runtime.calls = append(runtime.calls, "acquire")
				if fromPool {
					return warmID, true, nil
				}
				return "", false, nil
			})
			mux := newMux()
			registerSandboxRoutesWithPool(mux, runtime, 2, warmPool)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			writer := &failingSandboxResponse{header: make(http.Header), onWrite: cancel}
			req := httptest.NewRequest(http.MethodPost, "/sandboxes", nil).WithContext(ctx)
			mux.ServeHTTP(writer, req)

			if writer.writeCalls != 1 || writer.status != http.StatusCreated {
				t.Errorf("write calls = %d, status = %d; want 1 and 201", writer.writeCalls, writer.status)
			}
			if ctx.Err() != context.Canceled {
				t.Error("test did not cancel request context during response writing")
			}
			wantCalls := []string{"acquire", "remove:" + warmID}
			if !fromPool {
				wantCalls = []string{"acquire", "create", "start:" + testSandboxID, "remove:" + testSandboxID}
			}
			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
			}
		})
	}
}
