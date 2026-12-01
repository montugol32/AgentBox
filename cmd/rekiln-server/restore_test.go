package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
	"github.com/montugol32/rekiln/internal/checkpoint"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type checkpointLoaderFunc func(string) ([]byte, error)

func (f checkpointLoaderFunc) Load(id string) ([]byte, error) { return f(id) }

type restoreRuntimeFuncs struct {
	create func(context.Context, []byte) (string, error)
	start  func(context.Context, string) error
	remove func(context.Context, string) error
}

func (f restoreRuntimeFuncs) CreateFromCheckpoint(ctx context.Context, data []byte) (string, error) {
	return f.create(ctx, data)
}

func (f restoreRuntimeFuncs) Start(ctx context.Context, id string) error {
	return f.start(ctx, id)
}

func (f restoreRuntimeFuncs) Remove(ctx context.Context, id string) error {
	return f.remove(ctx, id)
}

func TestRestoreCheckpoint(t *testing.T) {
	for _, tt := range []struct {
		name        string
		loadErr     error
		createErr   error
		startErr    error
		removeErr   error
		cancelStage string
		failWrite   bool
		method      string
		wantStatus  int
		wantCalls   []string
	}{
		{name: "success keeps sandbox", wantStatus: 201, wantCalls: []string{"load", "create", "start"}},
		{name: "invalid checkpoint ID", loadErr: fmt.Errorf("load: %w", checkpoint.ErrInvalidCheckpointID), wantStatus: 400, wantCalls: []string{"load"}},
		{name: "missing checkpoint", loadErr: fmt.Errorf("load: %w", checkpoint.ErrCheckpointNotFound), wantStatus: 404, wantCalls: []string{"load"}},
		{name: "corrupt checkpoint", loadErr: checkpoint.ErrCheckpointCorrupt, wantStatus: 500, wantCalls: []string{"load"}},
		{name: "storage failure", loadErr: errors.New("disk unavailable"), wantStatus: 500, wantCalls: []string{"load"}},
		{name: "creation failure owned by runtime", createErr: errors.New("copy failed"), wantStatus: 500, wantCalls: []string{"load", "create"}},
		{name: "capacity exhausted", createErr: fmt.Errorf("restore: %w", admission.ErrCapacityExceeded), wantStatus: 503, wantCalls: []string{"load", "create"}},
		{name: "creation deadline", createErr: fmt.Errorf("copy: %w", context.DeadlineExceeded), wantStatus: 504, wantCalls: []string{"load", "create"}},
		{name: "creation canceled", createErr: fmt.Errorf("copy: %w", context.Canceled), wantStatus: 504, wantCalls: []string{"load", "create"}},
		{name: "startup failure removes sandbox", startErr: errors.New("start failed"), wantStatus: 500, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "startup deadline removes sandbox", startErr: fmt.Errorf("start: %w", context.DeadlineExceeded), wantStatus: 504, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "canceled before load", cancelStage: "before", wantStatus: 504},
		{name: "canceled after load skips creation", cancelStage: "load", wantStatus: 504, wantCalls: []string{"load"}},
		{name: "canceled during startup", cancelStage: "start failure", wantStatus: 504, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "canceled after successful startup", cancelStage: "start success", wantStatus: 504, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "response failure removes sandbox", failWrite: true, wantStatus: 201, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "cleanup failure preserves response", startErr: errors.New("start failed"), removeErr: errors.New("remove failed"), wantStatus: 500, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "already absent cleanup", startErr: errors.New("start failed"), removeErr: dockerruntime.ErrSandboxNotFound, wantStatus: 500, wantCalls: []string{"load", "create", "start", "remove"}},
		{name: "unsupported method", method: http.MethodGet, wantStatus: 405},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelStage == "before" {
				cancel()
			}
			var calls []string
			var cleanupCtx context.Context
			archive := []byte("loaded checkpoint archive")
			checkpointID := strings.Repeat("a", 64)
			store := checkpointLoaderFunc(func(id string) ([]byte, error) {
				calls = append(calls, "load")
				if id != checkpointID {
					t.Errorf("loaded checkpoint ID = %q, want %q", id, checkpointID)
				}
				if tt.cancelStage == "load" {
					cancel()
				}
				return archive, tt.loadErr
			})
			runtime := restoreRuntimeFuncs{
				create: func(ctx context.Context, data []byte) (string, error) {
					calls = append(calls, "create")
					if !bytes.Equal(data, archive) {
						t.Error("runtime did not receive the loaded archive bytes")
					}
					if err := ctx.Err(); err != nil {
						t.Errorf("creation received canceled context: %v", err)
					}
					if tt.createErr != nil {
						return "", tt.createErr
					}
					return testSandboxID, nil
				},
				start: func(ctx context.Context, id string) error {
					calls = append(calls, "start")
					if id != testSandboxID {
						t.Errorf("startup ID = %q, want %q", id, testSandboxID)
					}
					if tt.cancelStage == "start failure" || tt.cancelStage == "start success" {
						cancel()
						if tt.cancelStage == "start failure" {
							return ctx.Err()
						}
					}
					return tt.startErr
				},
				remove: func(ctx context.Context, id string) error {
					calls = append(calls, "remove")
					cleanupCtx = ctx
					if id != testSandboxID {
						t.Errorf("cleanup ID = %q, want %q", id, testSandboxID)
					}
					if err := ctx.Err(); err != nil {
						t.Errorf("cleanup inherited cancellation: %v", err)
					}
					deadline, ok := ctx.Deadline()
					if remaining := time.Until(deadline); !ok || remaining <= 0 || remaining > 10*time.Second {
						t.Errorf("cleanup deadline missing or outside ten-second budget: %v", deadline)
					}
					return tt.removeErr
				},
			}
			mux := http.NewServeMux()
			registerRestoreRoute(mux, runtime, store)
			method := tt.method
			if method == "" {
				method = http.MethodPost
			}
			req := httptest.NewRequest(method, "/checkpoints/"+checkpointID+"/restore", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			if tt.failWrite {
				// The header has been committed when the body write fails;
				// cleanup must happen without attempting a second response.
				writer := &failingSandboxResponse{header: make(http.Header), onWrite: cancel}
				mux.ServeHTTP(writer, req)
				if writer.status != tt.wantStatus || writer.writeCalls != 1 {
					t.Errorf("failed response status=%d writes=%d; want %d and one write",
						writer.status, writer.writeCalls, tt.wantStatus)
				}
			} else {
				mux.ServeHTTP(rec, req)
				if rec.Code != tt.wantStatus {
					t.Fatalf("status = %d, want %d; body=%s", rec.Code, tt.wantStatus, rec.Body.String())
				}
				if tt.wantStatus == http.StatusCreated {
					if rec.Header().Get("Content-Type") != "application/json" {
						t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
					}
					var response createSandboxResponse
					if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
						t.Fatal(err)
					}
					if response.ID != testSandboxID || response.Status != "running" {
						t.Errorf("unexpected restore response: %+v", response)
					}
				}
				if tt.wantStatus == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != http.MethodPost {
					t.Errorf("Allow = %q, want POST", rec.Header().Get("Allow"))
				}
			}
			if !slices.Equal(calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", calls, tt.wantCalls)
			}
			if cleanupCtx != nil && !errors.Is(cleanupCtx.Err(), context.Canceled) {
				t.Error("cleanup context was not released after handler returned")
			}
		})
	}
}
