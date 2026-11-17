package dockerruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/moby/moby/client"
)

type trackedArchiveBody struct {
	*bytes.Reader
	closed bool
}

type workspaceTransport func(*http.Request) (*http.Response, error)

func (f workspaceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (b *trackedArchiveBody) Close() error {
	b.closed = true
	return nil
}

func TestExportWorkspaceSizeAndClosure(t *testing.T) {
	tests := []struct {
		name    string
		size    int
		wantErr bool
	}{
		{name: "empty stream", size: 0},
		{name: "small archive", size: 1024},
		{name: "below limit", size: workspaceArchiveLimit - 1},
		{name: "exact limit", size: workspaceArchiveLimit},
		{name: "one byte over limit", size: workspaceArchiveLimit + 1, wantErr: true},
		{name: "over limit", size: workspaceArchiveLimit + 100, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte("x"), tt.size)
			body := &trackedArchiveBody{
				Reader: bytes.NewReader(payload),
			}

			cli, err := client.New(
				client.WithAPIVersion("1.53"),
				client.WithHTTPClient(&http.Client{Transport: workspaceTransport(func(req *http.Request) (*http.Response, error) {
					if req.Method != http.MethodGet {
						t.Errorf("unexpected method: %s", req.Method)
					}

					switch req.URL.Path {
					case "/v1.53/containers/request-id/json":
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body: io.NopCloser(bytes.NewBufferString(
								`{"Id":"canonical-id","Config":{"Labels":{"agentbox.managed":"true"}}}`,
							)),
						}, nil

					case "/v1.53/containers/canonical-id/archive":
						if path := req.URL.Query().Get("path"); path != "/workspace" {
							t.Errorf("source path = %q, want /workspace", path)
						}

						headers := make(http.Header)
						headers.Set(
							"X-Docker-Container-Path-Stat",
							base64.StdEncoding.EncodeToString(
								[]byte(`{"name":"workspace"}`),
							),
						)

						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     headers,
							Body:       body,
						}, nil

					default:
						t.Errorf("unexpected path: %s", req.URL.Path)
						return nil, errors.New("unexpected Docker request")
					}
				})}),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()

			runtime := &Runtime{cli: cli}
			data, err := runtime.ExportWorkspace(
				context.Background(), "request-id",
			)

			if tt.wantErr {
				if !errors.Is(err, ErrWorkspaceTooLarge) {
					t.Errorf("error = %v, want ErrWorkspaceTooLarge", err)
				}
				if data != nil {
					t.Error("oversized export returned partial data")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(data, payload) {
					t.Error("exported bytes differ from Docker response")
				}
			}

			if !body.closed {
				t.Error("archive stream was not closed")
			}

			wantRead := min(tt.size, workspaceArchiveLimit+1)
			if consumed := tt.size - body.Len(); consumed != wantRead {
				t.Errorf("bytes consumed = %d, want %d",
					consumed, wantRead)
			}
		})
	}
}
