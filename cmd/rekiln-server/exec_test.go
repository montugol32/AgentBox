package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

func TestExecuteSandbox(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		execErr    error
		wantStatus int
		wantExec   bool
	}{
		{
			name:       "nonzero command exit is a result",
			body:       `{"argv":["echo","hello"]}`,
			wantStatus: http.StatusOK,
			wantExec:   true,
		},
		{
			name:       "sandbox missing",
			body:       `{"argv":["echo","hello"]}`,
			execErr:    dockerruntime.ErrSandboxNotFound,
			wantStatus: http.StatusNotFound,
			wantExec:   true,
		},
		{
			name:       "execution deadline",
			body:       `{"argv":["echo","hello"]}`,
			execErr:    context.DeadlineExceeded,
			wantStatus: http.StatusGatewayTimeout,
			wantExec:   true,
		},
		{
			name:       "empty arguments",
			body:       `{"argv":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "unknown field",
			body:       `{"argv":["echo"],"unexpected":true}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "multiple JSON values",
			body:       `{"argv":["echo"]} {}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "empty executable",
			body:       `{"argv":[""]}`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runtime := &fakeRuntime{
				execErr: tt.execErr,
				execResult: dockerruntime.ExecResult{
					Stdout:   "hello\n",
					Stderr:   "example error\n",
					ExitCode: 7,
				},
			}

			mux := newMux()
			registerSandboxRoutes(mux, runtime, 2)

			req := httptest.NewRequest(
				http.MethodPost,
				"/sandboxes/"+testSandboxID+"/exec",
				strings.NewReader(tt.body),
			)
			req.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()

			mux.ServeHTTP(recorder, req)

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d",
					recorder.Code, tt.wantStatus)
			}

			var wantCalls []string
			if tt.wantExec {
				wantCalls = []string{"execute:" + testSandboxID}

				if !slices.Equal(runtime.execArgv, []string{"echo", "hello"}) {
					t.Errorf("unexpected argv: %v", runtime.execArgv)
				}
			}

			if !slices.Equal(runtime.calls, wantCalls) {
				t.Errorf("calls = %v, want %v", runtime.calls, wantCalls)
			}

			if tt.wantStatus == http.StatusOK {
				if got := recorder.Header().Get("Content-Type"); got != "application/json" {
					t.Errorf("Content-Type = %q, want application/json", got)
				}

				var body struct {
					Stdout   string `json:"stdout"`
					Stderr   string `json:"stderr"`
					ExitCode int    `json:"exit_code"`
				}

				if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
					t.Fatalf("invalid response JSON: %v", err)
				}

				if body.Stdout != "hello\n" ||
					body.Stderr != "example error\n" ||
					body.ExitCode != 7 {
					t.Errorf("unexpected execution response: %+v", body)
				}
			}
		})
	}
}
