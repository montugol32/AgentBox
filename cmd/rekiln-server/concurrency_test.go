package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

// Override Execute while reusing the other fake runtime methods.
type executionRuntime struct {
	fakeRuntime
	executeFn func(context.Context, string, []string) (
		dockerruntime.ExecResult, error,
	)
}

func (f *executionRuntime) Execute(
	ctx context.Context,
	id string,
	argv []string,
) (dockerruntime.ExecResult, error) {
	return f.executeFn(ctx, id, argv)
}

func TestHTTPExecuteDifferentSandboxes(t *testing.T) {
	idA := testSandboxID
	idB := strings.Repeat("b", 64)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan struct{})

	runtime := &executionRuntime{
		executeFn: func(
			ctx context.Context,
			id string,
			argv []string,
		) (dockerruntime.ExecResult, error) {
			if id == idA {
				close(firstStarted)

				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return dockerruntime.ExecResult{}, ctx.Err()
				}
			}

			return dockerruntime.ExecResult{
				Stdout:   id,
				ExitCode: 0,
			}, nil
		},
	}

	mux := newMux()
	registerSandboxRoutes(mux, runtime, 2)

	firstCtx, cancelFirst := context.WithTimeout(
		context.Background(), 5*time.Second,
	)
	defer cancelFirst()

	firstRequest := httptest.NewRequest(
		http.MethodPost,
		"/sandboxes/"+idA+"/exec",
		strings.NewReader(`{"argv":["true"]}`),
	).WithContext(firstCtx)
	firstRecorder := httptest.NewRecorder()

	go func() {
		defer close(firstDone)
		mux.ServeHTTP(firstRecorder, firstRequest)
	}()

	defer func() {
		close(releaseFirst)
		<-firstDone

		if firstRecorder.Code != http.StatusOK {
			t.Errorf("sandbox A status = %d, want 200",
				firstRecorder.Code)
		}
	}()

	// Wait until A is executing and holding its gate.
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("sandbox A did not start")
	}

	secondCtx, cancelSecond := context.WithTimeout(
		context.Background(), time.Second,
	)
	defer cancelSecond()

	secondRequest := httptest.NewRequest(
		http.MethodPost,
		"/sandboxes/"+idB+"/exec",
		strings.NewReader(`{"argv":["true"]}`),
	).WithContext(secondCtx)
	secondRecorder := httptest.NewRecorder()

	// A stays blocked until this test's deferred cleanup.
	mux.ServeHTTP(secondRecorder, secondRequest)

	if secondRecorder.Code != http.StatusOK {
		t.Fatalf("sandbox B status = %d, want 200; body: %s",
			secondRecorder.Code, secondRecorder.Body.String())
	}
}

func TestHTTPExecutionCapacity(t *testing.T) {
	runtime := &fakeRuntime{}
	gates := &sandboxGates{}
	slots := make(chan struct{}, 2)

	// Simulate two executions already occupying capacity.
	slots <- struct{}{}
	slots <- struct{}{}

	mux := newMux()
	registerExecRoute(mux, runtime, gates, slots)

	ctx, cancel := context.WithTimeout(
		context.Background(), 50*time.Millisecond,
	)
	defer cancel()

	req := httptest.NewRequest(
		http.MethodPost,
		"/sandboxes/"+testSandboxID+"/exec",
		strings.NewReader(`{"argv":["true"]}`),
	).WithContext(ctx)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("full capacity status = %d, want 504",
			recorder.Code)
	}
	if len(runtime.calls) != 0 {
		t.Fatalf("request executed without capacity: %v",
			runtime.calls)
	}
	if len(slots) != 2 {
		t.Fatalf("occupied slots = %d, want 2", len(slots))
	}

	// Free one slot and retry the same sandbox.
	<-slots

	retryCtx, cancelRetry := context.WithTimeout(
		context.Background(), time.Second,
	)
	defer cancelRetry()

	retry := httptest.NewRequest(
		http.MethodPost,
		"/sandboxes/"+testSandboxID+"/exec",
		strings.NewReader(`{"argv":["true"]}`),
	).WithContext(retryCtx)
	retryRecorder := httptest.NewRecorder()

	mux.ServeHTTP(retryRecorder, retry)

	if retryRecorder.Code != http.StatusOK {
		t.Fatalf("retry status = %d, want 200; body: %s",
			retryRecorder.Code, retryRecorder.Body.String())
	}
	if len(runtime.calls) != 1 ||
		runtime.calls[0] != "execute:"+testSandboxID {
		t.Fatalf("unexpected runtime calls: %v", runtime.calls)
	}
	if len(slots) != 1 {
		t.Fatalf("occupied slots after retry = %d, want 1",
			len(slots))
	}
}

func TestHTTPDeleteWaitsForExecution(t *testing.T) {
	started := make(chan struct{})
	releaseExecution := make(chan struct{})
	executionDone := make(chan struct{})

	runtime := &executionRuntime{
		executeFn: func(
			ctx context.Context,
			id string,
			argv []string,
		) (dockerruntime.ExecResult, error) {
			close(started)

			select {
			case <-releaseExecution:
				return dockerruntime.ExecResult{ExitCode: 0}, nil
			case <-ctx.Done():
				return dockerruntime.ExecResult{}, ctx.Err()
			}
		},
	}

	mux := newMux()
	registerSandboxRoutes(mux, runtime, 2)

	execCtx, cancelExec := context.WithTimeout(
		context.Background(), 5*time.Second,
	)
	defer cancelExec()

	execRequest := httptest.NewRequest(
		http.MethodPost,
		"/sandboxes/"+testSandboxID+"/exec",
		strings.NewReader(`{"argv":["true"]}`),
	).WithContext(execCtx)
	execRecorder := httptest.NewRecorder()

	go func() {
		defer close(executionDone)
		mux.ServeHTTP(execRecorder, execRequest)
	}()

	defer func() {
		close(releaseExecution)
		<-executionDone

		if execRecorder.Code != http.StatusOK {
			t.Errorf("execution status = %d, want 200",
				execRecorder.Code)
		}
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("execution did not start")
	}

	// Execution remains blocked while deletion waits for its gate.
	deleteCtx, cancelDelete := context.WithTimeout(
		context.Background(), 50*time.Millisecond,
	)
	defer cancelDelete()

	deleteRequest := httptest.NewRequest(
		http.MethodDelete,
		"/sandboxes/"+testSandboxID,
		nil,
	).WithContext(deleteCtx)
	deleteRecorder := httptest.NewRecorder()

	mux.ServeHTTP(deleteRecorder, deleteRequest)

	if deleteRecorder.Code != http.StatusGatewayTimeout {
		t.Errorf("deletion status = %d, want 504",
			deleteRecorder.Code)
	}

	if len(runtime.calls) != 0 {
		t.Errorf("deletion reached runtime during execution: %v",
			runtime.calls)
	}
}
