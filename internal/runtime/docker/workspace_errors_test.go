package dockerruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

const ownedWorkspaceInspection = `{"Id":"canonical-id","Config":{"Labels":{"agentbox.managed":"true"}}}`

func workspaceTestRuntime(t *testing.T, transport workspaceTransport) *Runtime {
	t.Helper()
	cli, err := client.New(
		client.WithAPIVersion("1.53"),
		client.WithHTTPClient(&http.Client{Transport: transport}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cli.Close(); err != nil {
			t.Errorf("close Docker client: %v", err)
		}
	})
	return &Runtime{cli: cli}
}

func workspaceJSONResponse(status int, body string) *http.Response {
	headers := make(http.Header)
	headers.Set("Content-Type", "application/json")
	return &http.Response{
		StatusCode: status,
		Header:     headers,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func workspaceStatHeader() string {
	return base64.StdEncoding.EncodeToString([]byte(`{"name":"workspace"}`))
}

type workspaceStream struct {
	io.Reader
	closed bool
}

func (s *workspaceStream) Close() error {
	s.closed = true
	return nil
}

type workspaceReaderFunc func([]byte) (int, error)

func (f workspaceReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestExportWorkspaceOwnershipRejection(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		inspection  string
		wantMissing bool
	}{
		{name: "missing container", status: 404, inspection: `{"message":"not found"}`, wantMissing: true},
		{name: "unmanaged container", status: 200, inspection: `{"Id":"canonical-id","Config":{"Labels":{"agentbox.managed":"false"}}}`, wantMissing: true},
		{name: "missing managed label", status: 200, inspection: `{"Id":"canonical-id","Config":{"Labels":{}}}`, wantMissing: true},
		{name: "missing config", status: 200, inspection: `{"Id":"canonical-id","Config":null}`, wantMissing: true},
		{name: "inspection failure", status: 500, inspection: `{"message":"Docker failed"}`},
		{name: "malformed inspection", status: 200, inspection: `{`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archiveCalls := 0
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/archive") {
					archiveCalls++
					return nil, errors.New("archive must not be requested")
				}
				if req.Method != http.MethodGet || req.URL.Path != "/v1.53/containers/request-id/json" {
					t.Errorf("unexpected inspection: %s %s", req.Method, req.URL.Path)
				}
				return workspaceJSONResponse(tt.status, tt.inspection), nil
			})
			data, err := runtime.ExportWorkspace(context.Background(), "request-id")
			if err == nil || data != nil {
				t.Errorf("result = %v bytes, %v; want nil data and error", len(data), err)
			}
			if errors.Is(err, ErrSandboxNotFound) != tt.wantMissing {
				t.Errorf("error = %v, wantMissing = %t", err, tt.wantMissing)
			}
			if archiveCalls != 0 {
				t.Errorf("archive requests = %d, want 0", archiveCalls)
			}
		})
	}
}

func TestExportWorkspaceArchiveFailures(t *testing.T) {
	transportErr := errors.New("archive transport failed")
	tests := []struct {
		name      string
		status    int
		stat      string
		err       error
		wantCause error
	}{
		{name: "missing workspace path", status: 404},
		{name: "archive server failure", status: 500},
		{name: "transport failure", err: transportErr, wantCause: transportErr},
		{name: "missing stat header", status: 200},
		{name: "invalid stat encoding", status: 200, stat: "not-base64"},
		{name: "invalid stat JSON", status: 200, stat: base64.StdEncoding.EncodeToString([]byte("{"))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := &workspaceStream{Reader: strings.NewReader(`{"message":"archive failed"}`)}
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1.53/containers/request-id/json" {
					return workspaceJSONResponse(200, ownedWorkspaceInspection), nil
				}
				if req.URL.Path != "/v1.53/containers/canonical-id/archive" {
					t.Errorf("unexpected archive path: %s", req.URL.Path)
				}
				if tt.err != nil {
					return nil, tt.err
				}
				headers := make(http.Header)
				headers.Set("Content-Type", "application/json")
				if tt.stat != "" {
					headers.Set("X-Docker-Container-Path-Stat", tt.stat)
				}
				return &http.Response{StatusCode: tt.status, Header: headers, Body: body}, nil
			})
			data, err := runtime.ExportWorkspace(context.Background(), "request-id")
			if err == nil || data != nil {
				t.Errorf("result = %d bytes, %v; want nil data and error", len(data), err)
			}
			if tt.wantCause != nil && !errors.Is(err, tt.wantCause) {
				t.Errorf("error = %v, want cause %v", err, tt.wantCause)
			}
			// Archive 404 can mean a missing path, not a missing container.
			if errors.Is(err, ErrSandboxNotFound) {
				t.Errorf("archive error incorrectly classified as missing sandbox: %v", err)
			}
			if tt.err == nil && !body.closed {
				t.Error("failed archive response stream was not closed")
			}
		})
	}
}

func TestExportWorkspaceReadFailureAndCancellation(t *testing.T) {
	readErr := errors.New("archive read failed")
	for _, scenario := range []string{"read failure", "canceled during read", "canceled at end of read"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			payload := bytes.NewReader([]byte("partial archive"))
			body := &workspaceStream{Reader: workspaceReaderFunc(func(p []byte) (int, error) {
				if scenario == "canceled during read" {
					cancel()
					return 0, ctx.Err()
				}
				n, err := payload.Read(p)
				if err == io.EOF {
					if scenario == "canceled at end of read" {
						cancel()
						return n, io.EOF
					}
					return n, readErr
				}
				return n, err
			})}
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1.53/containers/request-id/json" {
					return workspaceJSONResponse(200, ownedWorkspaceInspection), nil
				}
				if req.URL.Path != "/v1.53/containers/canonical-id/archive" {
					t.Errorf("unexpected archive path: %s", req.URL.Path)
				}
				headers := make(http.Header)
				headers.Set("X-Docker-Container-Path-Stat", workspaceStatHeader())
				return &http.Response{StatusCode: 200, Header: headers, Body: body}, nil
			})
			data, err := runtime.ExportWorkspace(ctx, "request-id")
			wantErr := readErr
			if scenario != "read failure" {
				wantErr = context.Canceled
			}
			if !errors.Is(err, wantErr) || data != nil {
				t.Errorf("result = %d bytes, %v; want nil data and %v", len(data), err, wantErr)
			}
			if !body.closed {
				t.Error("archive stream was not closed")
			}
		})
	}
}

func TestExportWorkspaceCanceledBeforeInspection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	archiveCalls := 0
	runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/archive") {
			archiveCalls++
		}
		return nil, req.Context().Err()
	})
	data, err := runtime.ExportWorkspace(ctx, "request-id")
	if !errors.Is(err, context.Canceled) || data != nil {
		t.Errorf("result = %d bytes, %v; want nil data and canceled", len(data), err)
	}
	if archiveCalls != 0 {
		t.Errorf("canceled export requested archive %d times", archiveCalls)
	}
}

func TestExportWorkspaceHTTPStreamCancellation(t *testing.T) {
	streamStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1.53/containers/request-id/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, ownedWorkspaceInspection)
		case "/v1.53/containers/canonical-id/archive":
			w.Header().Set("X-Docker-Container-Path-Stat", workspaceStatHeader())
			_, _ = io.WriteString(w, "partial archive")
			w.(http.Flusher).Flush()
			close(streamStarted)
			<-req.Context().Done()
		default:
			t.Errorf("unexpected request: %s", req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	cli, err := client.New(client.WithHost(server.URL), client.WithAPIVersion("1.53"))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := (&Runtime{cli: cli}).ExportWorkspace(ctx, "request-id")
		done <- result{data: data, err: err}
	}()
	select {
	case <-streamStarted:
	case <-ctx.Done():
		t.Fatal("archive streaming did not start")
	}
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || got.data != nil {
			t.Errorf("result = %d bytes, %v; want nil data and canceled", len(got.data), got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("export did not stop after stream cancellation")
	}
}
