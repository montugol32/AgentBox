package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/checkpoint"
	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

type checkpointExporterFunc func(context.Context, string) ([]byte, error)

func (f checkpointExporterFunc) ExportWorkspace(ctx context.Context, id string) ([]byte, error) {
	return f(ctx, id)
}

type checkpointSaverFunc func([]byte) (string, error)

func (f checkpointSaverFunc) Save(data []byte) (string, error) {
	return f(data)
}

func TestCheckpointGateHeldOnlyDuringExport(t *testing.T) {
	gates := &sandboxGates{}
	archive := []byte("captured workspace")
	exportCalled, saveCalled := false, false

	exporter := checkpointExporterFunc(func(ctx context.Context, id string) ([]byte, error) {
		exportCalled = true

		// Another operation on this sandbox must wait until export finishes.
		waitCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		release, err := gates.acquire(waitCtx, id)
		if err == nil {
			release()
			t.Fatal("another operation acquired the gate during export")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("gate wait error = %v, want deadline exceeded", err)
		}
		return archive, nil
	})

	saver := checkpointSaverFunc(func(data []byte) (string, error) {
		saveCalled = true
		if !bytes.Equal(data, archive) {
			t.Fatal("storage received different archive bytes")
		}

		// Storage uses captured bytes, so another operation can acquire the gate.
		waitCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		release, err := gates.acquire(waitCtx, testSandboxID)
		if err != nil {
			t.Fatalf("gate still held during storage: %v", err)
		}
		defer release()
		return strings.Repeat("a", 64), nil
	})

	mux := http.NewServeMux()
	registerCheckpointRoutes(mux, exporter, saver, gates)
	req := httptest.NewRequest(http.MethodPost,
		"/sandboxes/"+testSandboxID+"/checkpoints", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if !exportCalled || !saveCalled {
		t.Fatalf("export called=%t, save called=%t; want both true", exportCalled, saveCalled)
	}
}

func TestCheckpointCancellationAfterExport(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gates := &sandboxGates{}
	exportCalled, saveCalled := false, false

	exporter := checkpointExporterFunc(func(ctx context.Context, id string) ([]byte, error) {
		exportCalled = true
		cancel()
		return []byte("captured workspace"), nil
	})
	saver := checkpointSaverFunc(func(data []byte) (string, error) {
		saveCalled = true
		return strings.Repeat("a", 64), nil
	})

	mux := http.NewServeMux()
	registerCheckpointRoutes(mux, exporter, saver, gates)
	req := httptest.NewRequest(http.MethodPost,
		"/sandboxes/"+testSandboxID+"/checkpoints", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504; body=%s", rec.Code, rec.Body.String())
	}
	if !exportCalled {
		t.Fatal("export was not called")
	}
	if saveCalled {
		t.Fatal("canceled request saved a checkpoint")
	}

	// Cancellation must not leave the sandbox gate locked.
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	release, err := gates.acquire(waitCtx, testSandboxID)
	if err != nil {
		t.Fatalf("gate was not released after cancellation: %v", err)
	}
	release()
}

func TestCreateCheckpoint(t *testing.T) {
	tests := []struct {
		name       string
		exportErr  error
		saveErr    error
		wantStatus int
		wantSave   bool
	}{
		{
			name:       "success",
			wantStatus: http.StatusCreated,
			wantSave:   true,
		},
		{
			name:       "sandbox missing",
			exportErr:  fmt.Errorf("inspect: %w", dockerruntime.ErrSandboxNotFound),
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "export deadline",
			exportErr:  fmt.Errorf("export: %w", context.DeadlineExceeded),
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name:       "export canceled",
			exportErr:  fmt.Errorf("export: %w", context.Canceled),
			wantStatus: http.StatusGatewayTimeout,
		},
		{
			name:       "workspace too large",
			exportErr:  fmt.Errorf("export: %w", dockerruntime.ErrWorkspaceTooLarge),
			wantStatus: http.StatusRequestEntityTooLarge,
		},
		{
			name:       "Docker failure",
			exportErr:  errors.New("Docker unavailable"),
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "unsupported archive",
			saveErr:    fmt.Errorf("validate: %w", checkpoint.ErrInvalidArchive),
			wantStatus: http.StatusInternalServerError,
			wantSave:   true,
		},
		{
			name:       "storage failure",
			saveErr:    errors.New("disk full"),
			wantStatus: http.StatusInternalServerError,
			wantSave:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := []byte("exported archive bytes")
			checkpointID := strings.Repeat("a", 64)
			exportCalls, saveCalls := 0, 0

			exporter := checkpointExporterFunc(func(ctx context.Context, id string) ([]byte, error) {
				exportCalls++
				if id != testSandboxID {
					t.Errorf("export ID = %q, want %q", id, testSandboxID)
				}
				if err := ctx.Err(); err != nil {
					t.Errorf("export context already canceled: %v", err)
				}
				return archive, tt.exportErr
			})
			saver := checkpointSaverFunc(func(data []byte) (string, error) {
				saveCalls++
				if !bytes.Equal(data, archive) {
					t.Error("saved bytes differ from exported bytes")
				}
				return checkpointID, tt.saveErr
			})

			mux := http.NewServeMux()
			registerCheckpointRoutes(mux, exporter, saver, &sandboxGates{})
			req := httptest.NewRequest(http.MethodPost,
				"/sandboxes/"+testSandboxID+"/checkpoints", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s",
					rec.Code, tt.wantStatus, rec.Body.String())
			}
			if exportCalls != 1 {
				t.Errorf("export calls = %d, want 1", exportCalls)
			}
			wantSaveCalls := 0
			if tt.wantSave {
				wantSaveCalls = 1
			}
			if saveCalls != wantSaveCalls {
				t.Errorf("save calls = %d, want %d", saveCalls, wantSaveCalls)
			}

			if tt.wantStatus == http.StatusCreated {
				if got := rec.Header().Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", got)
				}
				var response struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				if response.ID != checkpointID {
					t.Errorf("checkpoint ID = %q, want %q", response.ID, checkpointID)
				}
			}
		})
	}
}
