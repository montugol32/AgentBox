package dockerruntime

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/checkpoint"
)

func restoreTestArchive(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	for _, h := range []*tar.Header{
		{Name: "workspace/", Typeflag: tar.TypeDir, Mode: 0o1777},
		{Name: "workspace/demo.sh", Typeflag: tar.TypeReg, Mode: 0o6751, Size: int64(len("version-1\n"))},
	} {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := io.WriteString(w, "version-1\n"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestCreateFromCheckpointSuccess(t *testing.T) {
	archive := restoreTestArchive(t)
	original := bytes.Clone(archive)
	var calls []string
	responseBody := &workspaceStream{Reader: bytes.NewReader(nil)}
	runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		switch req.Method + " " + req.URL.Path {
		case "POST /v1.53/containers/create":
			return workspaceJSONResponse(http.StatusCreated, `{"Id":"restore-target"}`), nil
		case "PUT /v1.53/containers/restore-target/archive":
			q := req.URL.Query()
			if q.Get("path") != "/" || q.Get("copyUIDGID") != "true" || q.Get("noOverwriteDirNonDir") != "true" {
				t.Errorf("incorrect restore options: %v", q)
			}
			data, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkpoint.ValidateArchive(data); err != nil {
				t.Fatalf("uploaded archive is invalid: %v", err)
			}
			r := tar.NewReader(bytes.NewReader(data))
			var names []string
			for {
				h, err := r.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				names = append(names, h.Name)
				if h.Uid != 65534 || h.Gid != 65534 {
					t.Errorf("%s ownership = %d:%d", h.Name, h.Uid, h.Gid)
				}
				if h.Mode != 0o755 {
					t.Errorf("%s mode = %o, want 755", h.Name, h.Mode)
				}
				payload, err := io.ReadAll(r)
				if err != nil {
					t.Fatal(err)
				}
				if h.Name == "workspace/demo.sh" && string(payload) != "version-1\n" {
					t.Errorf("restored payload = %q", payload)
				}
			}
			if !reflect.DeepEqual(names, []string{"workspace/", "workspace/demo.sh"}) {
				t.Errorf("archive entries = %v", names)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: responseBody}, nil
		default:
			t.Errorf("unexpected Docker request: %s %s", req.Method, req.URL.Path)
			return nil, errors.New("unexpected request")
		}
	})
	id, err := runtime.CreateFromCheckpoint(context.Background(), archive)
	if err != nil || id != "restore-target" {
		t.Fatalf("result = %q, %v", id, err)
	}
	wantCalls := []string{"POST /v1.53/containers/create", "PUT /v1.53/containers/restore-target/archive"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("requests = %v; want %v (no startup or removal)", calls, wantCalls)
	}
	if !responseBody.closed {
		t.Error("copy response body was not closed")
	}
	if !bytes.Equal(archive, original) {
		t.Error("restore modified the source checkpoint")
	}
}

func TestCreateFromCheckpointRejectsBeforeDocker(t *testing.T) {
	for _, scenario := range []string{"invalid archive", "canceled context"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			archive := []byte("invalid archive")
			wantErr := checkpoint.ErrInvalidArchive
			if scenario == "canceled context" {
				archive = restoreTestArchive(t)
				cancel()
				wantErr = context.Canceled
			}
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				t.Errorf("unexpected Docker request: %s %s", req.Method, req.URL.Path)
				return nil, errors.New("unexpected request")
			})
			id, err := runtime.CreateFromCheckpoint(ctx, archive)
			if id != "" || !errors.Is(err, wantErr) {
				t.Errorf("result = %q, %v; want empty ID and %v", id, err, wantErr)
			}
		})
	}
}

func TestCreateFromCheckpointCreationFailure(t *testing.T) {
	createErr := errors.New("Docker unavailable")
	calls := 0
	runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.Path != "/v1.53/containers/create" {
			t.Errorf("unexpected request after failed creation: %s %s", req.Method, req.URL.Path)
		}
		return nil, createErr
	})
	id, err := runtime.CreateFromCheckpoint(context.Background(), restoreTestArchive(t))
	if id != "" || !errors.Is(err, createErr) || calls != 1 {
		t.Errorf("result = %q, %v; requests = %d; want creation error and one request", id, err, calls)
	}
}

func TestCreateFromCheckpointFailureCleanup(t *testing.T) {
	copyErr := errors.New("copy transport failed")
	cleanupErr := errors.New("cleanup transport failed")
	for _, scenario := range []string{
		"copy HTTP failure", "copy transport failure", "canceled during copy",
		"canceled after successful copy", "cleanup inspection failure",
		"cleanup removal failure", "already absent at inspection", "already absent at removal",
	} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls []string
			var cleanupContexts []context.Context
			copyBody := &workspaceStream{Reader: bytes.NewBufferString(`{"message":"copy failed"}`)}
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.Method+" "+req.URL.Path)
				switch req.Method + " " + req.URL.Path {
				case "POST /v1.53/containers/create":
					return workspaceJSONResponse(201, `{"Id":"restore-target"}`), nil
				case "PUT /v1.53/containers/restore-target/archive":
					if scenario == "copy transport failure" {
						return nil, copyErr
					}
					if scenario == "canceled during copy" {
						cancel()
						return nil, req.Context().Err()
					}
					status := http.StatusInternalServerError
					if scenario == "canceled after successful copy" {
						cancel()
						status = http.StatusOK
					}
					return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: copyBody}, nil
				case "GET /v1.53/containers/restore-target/json", "DELETE /v1.53/containers/canonical-id":
					cleanupContexts = append(cleanupContexts, req.Context())
					if err := req.Context().Err(); err != nil {
						t.Errorf("cleanup inherited cancellation: %v", err)
					}
					deadline, ok := req.Context().Deadline()
					if remaining := time.Until(deadline); !ok || remaining <= 0 || remaining > 10*time.Second {
						t.Errorf("cleanup deadline missing or outside ten-second budget: %v", deadline)
					}
					if req.Method == http.MethodGet {
						if scenario == "cleanup inspection failure" {
							return nil, cleanupErr
						}
						if scenario == "already absent at inspection" {
							return workspaceJSONResponse(404, `{"message":"not found"}`), nil
						}
						return workspaceJSONResponse(200, ownedWorkspaceInspection), nil
					}
					if req.URL.Query().Get("force") != "1" && req.URL.Query().Get("force") != "true" {
						t.Error("cleanup did not request forced removal")
					}
					if scenario == "cleanup removal failure" {
						return nil, cleanupErr
					}
					if scenario == "already absent at removal" {
						return workspaceJSONResponse(404, `{"message":"not found"}`), nil
					}
					return workspaceJSONResponse(204, ""), nil
				default:
					t.Errorf("unexpected Docker request: %s %s", req.Method, req.URL.Path)
					return nil, errors.New("unexpected request")
				}
			})
			id, err := runtime.CreateFromCheckpoint(ctx, restoreTestArchive(t))
			if id != "" || err == nil {
				t.Fatalf("result = %q, %v; want empty ID and error", id, err)
			}
			if scenario == "copy transport failure" && !errors.Is(err, copyErr) {
				t.Errorf("copy error not preserved: %v", err)
			}
			if (scenario == "canceled during copy" || scenario == "canceled after successful copy") && !errors.Is(err, context.Canceled) {
				t.Errorf("cancellation not preserved: %v", err)
			}
			wantCleanupError := scenario == "cleanup inspection failure" || scenario == "cleanup removal failure"
			if errors.Is(err, cleanupErr) != wantCleanupError {
				t.Errorf("cleanup error preservation: %v", err)
			}
			if wantCleanupError && !bytes.Contains([]byte(err.Error()), []byte("copy failed")) {
				t.Errorf("original copy failure lost when joining cleanup error: %v", err)
			}
			if errors.Is(err, ErrSandboxNotFound) {
				t.Errorf("already-absent cleanup should not add an error: %v", err)
			}
			wantCalls := []string{"POST /v1.53/containers/create", "PUT /v1.53/containers/restore-target/archive", "GET /v1.53/containers/restore-target/json"}
			if scenario != "cleanup inspection failure" && scenario != "already absent at inspection" {
				wantCalls = append(wantCalls, "DELETE /v1.53/containers/canonical-id")
			}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Errorf("requests = %v; want %v", calls, wantCalls)
			}
			for _, cleanupCtx := range cleanupContexts {
				if !errors.Is(cleanupCtx.Err(), context.Canceled) {
					t.Error("cleanup context not released after return")
				}
			}
			if scenario != "copy transport failure" && scenario != "canceled during copy" && !copyBody.closed {
				t.Error("copy response body not closed")
			}
		})
	}
}
