package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSandboxRoutesRejectInvalidID(t *testing.T) {
	ids := []struct {
		name string
		id   string
	}{
		{name: "container name", id: "agentbox-example"},
		{name: "short ID", id: testSandboxID[:12]},
		{name: "uppercase", id: strings.ToUpper(testSandboxID)},
		{name: "nonhex letter", id: strings.Repeat("a", 63) + "g"},
		{name: "too long", id: testSandboxID + "0"},
	}

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		for _, tt := range ids {
			t.Run(method+"/"+tt.name, func(t *testing.T) {
				runtime := &fakeRuntime{}
				mux := newMux()
				registerSandboxRoutes(mux, runtime, 2)

				path := "/sandboxes/" + tt.id
				if method == http.MethodPost {
					path += "/exec"
				}
				req := httptest.NewRequest(method, path,
					strings.NewReader(`{"argv":["true"]}`))
				recorder := httptest.NewRecorder()
				mux.ServeHTTP(recorder, req)

				if recorder.Code != http.StatusBadRequest {
					t.Errorf("status = %d, want 400", recorder.Code)
				}
				if len(runtime.calls) != 0 {
					t.Errorf("invalid ID reached runtime: %v", runtime.calls)
				}
			})
		}
	}
}

func TestSandboxRoutesCanceledRequestSkipsRuntime(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			runtime := &fakeRuntime{}
			mux := newMux()
			registerSandboxRoutes(mux, runtime, 2)

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			path := "/sandboxes/" + testSandboxID
			if method == http.MethodPost {
				path += "/exec"
			}
			req := httptest.NewRequest(method, path,
				strings.NewReader(`{"argv":["true"]}`)).WithContext(ctx)
			recorder := httptest.NewRecorder()

			// Serve directly so a nil release panic fails this test.
			mux.ServeHTTP(recorder, req)

			if recorder.Code != http.StatusGatewayTimeout {
				t.Errorf("status = %d, want 504", recorder.Code)
			}
			if len(runtime.calls) != 0 {
				t.Errorf("canceled request reached runtime: %v", runtime.calls)
			}
		})
	}
}
