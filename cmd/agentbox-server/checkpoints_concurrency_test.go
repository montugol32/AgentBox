package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type checkpointRouteRuntime struct {
	fakeRuntime
	exportFn checkpointExporterFunc
}

func (f *checkpointRouteRuntime) ExportWorkspace(ctx context.Context, id string) ([]byte, error) {
	return f.exportFn(ctx, id)
}

func TestHTTPCheckpointCoordinatesSandboxOperations(t *testing.T) {
	for _, operation := range []struct {
		name       string
		method     string
		suffix     string
		body       string
		wantStatus int
		callPrefix string
	}{
		{
			name: "execution", method: http.MethodPost, suffix: "/exec",
			body: `{"argv":["true"]}`, wantStatus: http.StatusOK,
			callPrefix: "execute:",
		},
		{
			name: "deletion", method: http.MethodDelete,
			wantStatus: http.StatusNoContent, callPrefix: "remove:",
		},
	} {
		t.Run(operation.name, func(t *testing.T) {
			exportStarted := make(chan struct{})
			releaseExport := make(chan struct{})
			checkpointDone := make(chan struct{})
			var releaseOnce sync.Once
			finishExport := func() { releaseOnce.Do(func() { close(releaseExport) }) }
			archive := []byte("captured workspace")
			runtime := &checkpointRouteRuntime{
				exportFn: func(ctx context.Context, id string) ([]byte, error) {
					close(exportStarted)
					select {
					case <-releaseExport:
						return archive, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
			}
			saveCalls := 0
			saver := checkpointSaverFunc(func(data []byte) (string, error) {
				saveCalls++
				return strings.Repeat("a", 64), nil
			})

			// Use the same registration sequence as server startup.
			mux := newMux()
			gates := registerSandboxRoutesWithPool(mux, runtime, 2, nil)
			registerCheckpointRoutes(mux, runtime, saver, gates)

			checkpointCtx, cancelCheckpoint := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancelCheckpoint()
			checkpointRequest := httptest.NewRequest(http.MethodPost,
				"/sandboxes/"+testSandboxID+"/checkpoints", nil).WithContext(checkpointCtx)
			checkpointRecorder := httptest.NewRecorder()
			go func() {
				defer close(checkpointDone)
				mux.ServeHTTP(checkpointRecorder, checkpointRequest)
			}()
			defer func() {
				finishExport()
				cancelCheckpoint()
				select {
				case <-checkpointDone:
				case <-time.After(time.Second):
					t.Error("checkpoint handler did not stop")
				}
			}()

			select {
			case <-exportStarted:
			case <-checkpointCtx.Done():
				t.Fatal("checkpoint export did not start")
			}

			requestOperation := func(id string, budget time.Duration) *httptest.ResponseRecorder {
				ctx, cancel := context.WithTimeout(context.Background(), budget)
				defer cancel()
				req := httptest.NewRequest(operation.method,
					"/sandboxes/"+id+operation.suffix,
					strings.NewReader(operation.body)).WithContext(ctx)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				return rec
			}

			blocked := requestOperation(testSandboxID, 50*time.Millisecond)
			if blocked.Code != http.StatusGatewayTimeout {
				t.Fatalf("operation during export status = %d, want 504; body=%s",
					blocked.Code, blocked.Body.String())
			}
			if len(runtime.calls) != 0 {
				t.Fatalf("operation reached runtime during export: %v", runtime.calls)
			}

			// Exporting sandbox A must not block operations on sandbox B.
			otherID := strings.Repeat("b", 64)
			other := requestOperation(otherID, time.Second)
			if other.Code != operation.wantStatus {
				t.Fatalf("other sandbox status = %d, want %d; body=%s",
					other.Code, operation.wantStatus, other.Body.String())
			}
			if len(runtime.calls) != 1 || runtime.calls[0] != operation.callPrefix+otherID {
				t.Fatalf("unexpected runtime calls during export: %v", runtime.calls)
			}

			finishExport()
			select {
			case <-checkpointDone:
			case <-checkpointCtx.Done():
				t.Fatal("checkpoint did not finish after export was released")
			}
			if checkpointRecorder.Code != http.StatusCreated || saveCalls != 1 {
				t.Fatalf("checkpoint status = %d, saves = %d; want 201 and one save; body=%s",
					checkpointRecorder.Code, saveCalls, checkpointRecorder.Body.String())
			}

			// The timed-out waiter must not prevent a later successful operation.
			retry := requestOperation(testSandboxID, time.Second)
			if retry.Code != operation.wantStatus {
				t.Fatalf("retry status = %d, want %d; body=%s",
					retry.Code, operation.wantStatus, retry.Body.String())
			}
			if len(runtime.calls) != 2 || runtime.calls[1] != operation.callPrefix+testSandboxID {
				t.Errorf("unexpected runtime calls after retry: %v", runtime.calls)
			}
		})
	}
}
