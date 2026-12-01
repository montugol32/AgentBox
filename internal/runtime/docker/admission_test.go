package dockerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
	"github.com/montugol32/rekiln/internal/pool"
)

type capacityContainer struct {
	id, name, state string
	managed         bool
	created         int64
}

// This fake models Docker inventory, not the admission implementation. Tests
// drive the real runtime, restore cleanup, recovery, and pool manager through it.
type capacityDocker struct {
	mu                 sync.Mutex
	items              map[string]*capacityContainer
	next               int
	createStatus       int
	deleteStatus       int
	copyStatus         int
	startStatus        int
	execStatus         int
	listStatus         int
	inspectStatus      int
	createLostResponse bool
	createDespiteError bool
	lastName           string
	beforeCreate       func(*http.Request)
	beforeExec         func()
	creates            atomic.Int32
}

func newCapacityDocker(t *testing.T) (*capacityDocker, *Runtime) {
	t.Helper()
	fake := &capacityDocker{items: make(map[string]*capacityContainer)}
	runtime := workspaceTestRuntime(t, fake.request)
	return fake, runtime
}

func (f *capacityDocker) add(state string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addLocked("existing", state)
}

func (f *capacityDocker) addLocked(name, state string) string {
	f.next++
	id := fmt.Sprintf("%064x", f.next)
	f.items[id] = &capacityContainer{
		id: id, name: name, state: state, managed: true,
		created: time.Now().Add(-5 * time.Minute).Unix(),
	}
	return id
}

func (f *capacityDocker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.items)
}

func (f *capacityDocker) request(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	path := strings.TrimPrefix(req.URL.Path, "/v1.53")
	if req.Method == http.MethodPost && path == "/containers/create" {
		f.creates.Add(1)
		if f.beforeCreate != nil {
			f.beforeCreate(req)
		}
	}
	if req.Method == http.MethodPost && strings.HasSuffix(path, "/exec") && f.beforeExec != nil {
		f.beforeExec()
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	response := func(code int, data any) (*http.Response, error) {
		body, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		return workspaceJSONResponse(code, string(body)), nil
	}
	failure := func(code int) (*http.Response, error) {
		return response(code, map[string]string{"message": "injected Docker failure"})
	}
	if req.Method == http.MethodGet && path == "/containers/json" {
		if f.listStatus != 0 {
			return failure(f.listStatus)
		}
		var filters map[string]map[string]bool
		if err := json.Unmarshal([]byte(req.URL.Query().Get("filters")), &filters); err != nil {
			return nil, err
		}
		items := []any{}
		for _, item := range f.items {
			if req.URL.Query().Get("all") != "1" && item.state != "running" {
				continue
			}
			if len(filters["status"]) > 0 && !filters["status"][item.state] {
				continue
			}
			items = append(items, map[string]any{
				"Id": item.id, "Names": []string{"/" + item.name},
				"State": item.state, "Created": item.created,
				"Labels": map[string]string{"rekiln.managed": fmt.Sprint(item.managed)},
			})
		}
		return response(200, items)
	}
	if req.Method == http.MethodPost && path == "/containers/create" {
		f.lastName = req.URL.Query().Get("name")
		if f.createStatus != 0 && !f.createDespiteError {
			return failure(f.createStatus)
		}
		if f.createLostResponse && !f.createDespiteError {
			return nil, errors.New("connection lost during create")
		}
		id := f.addLocked(f.lastName, "created")
		f.items[id].created = time.Now().Unix()
		if f.createLostResponse {
			return nil, errors.New("connection lost after creation")
		}
		if f.createStatus != 0 {
			return failure(f.createStatus)
		}
		return response(201, map[string]string{"Id": id})
	}
	parts := strings.Split(strings.TrimPrefix(path, "/containers/"), "/")
	var item *capacityContainer
	for _, candidate := range f.items {
		if candidate.id == parts[0] || candidate.name == parts[0] {
			item = candidate
			break
		}
	}
	if len(parts) == 2 && parts[1] == "json" && f.inspectStatus != 0 {
		return failure(f.inspectStatus)
	}
	if item == nil {
		return failure(404)
	}
	switch {
	case req.Method == http.MethodGet && len(parts) == 2 && parts[1] == "json":
		return response(200, map[string]any{
			"Id": item.id, "Name": "/" + item.name,
			"Config": map[string]any{"Labels": map[string]string{"rekiln.managed": fmt.Sprint(item.managed)}},
			"State":  map[string]any{"Status": item.state, "Running": item.state == "running"},
		})
	case req.Method == http.MethodDelete && len(parts) == 1:
		if f.deleteStatus != 0 {
			if f.deleteStatus == 404 {
				delete(f.items, item.id)
			}
			return failure(f.deleteStatus)
		}
		delete(f.items, item.id)
		return response(204, nil)
	case req.Method == http.MethodPost && len(parts) == 2 && parts[1] == "start":
		if f.startStatus != 0 {
			return failure(f.startStatus)
		}
		item.state = "running"
		return response(204, nil)
	case req.Method == http.MethodPut && len(parts) == 2 && parts[1] == "archive":
		if f.copyStatus != 0 {
			return failure(f.copyStatus)
		}
		return response(200, nil)
	case req.Method == http.MethodPost && len(parts) == 2 && parts[1] == "exec":
		return failure(f.execStatus)
	default:
		return nil, fmt.Errorf("unexpected fake Docker request: %s %s", req.Method, path)
	}
}

func configureCapacity(t *testing.T, runtime *Runtime, limit int) {
	t.Helper()
	if err := runtime.ConfigureAdmission(context.Background(), limit); err != nil {
		t.Fatal(err)
	}
}

func createWithCapacity(t *testing.T, runtime *Runtime) string {
	t.Helper()
	id, err := runtime.Create(context.Background())
	if err != nil || id == "" {
		t.Fatalf("create = %q, %v", id, err)
	}
	return id
}

func assertRuntimeFull(t *testing.T, runtime *Runtime) {
	t.Helper()
	if id, err := runtime.Create(context.Background()); id != "" || !errors.Is(err, admission.ErrCapacityExceeded) {
		t.Fatalf("full create = %q, %v; want capacity error", id, err)
	}
}

func TestAdmissionAdoptsInventoryAndAllowsDrainingOverLimit(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	running := fake.add("running")
	stopped := fake.add("exited")
	fake.add("created")
	unmanaged := fake.add("running")
	fake.items[unmanaged].managed = false
	configureCapacity(t, runtime, 2)
	assertRuntimeFull(t, runtime)
	if err := runtime.Remove(context.Background(), running); err != nil {
		t.Fatal(err)
	}
	assertRuntimeFull(t, runtime) // Two managed containers still consume capacity.
	if err := runtime.Remove(context.Background(), stopped); err != nil {
		t.Fatal(err)
	}
	createWithCapacity(t, runtime)
	assertRuntimeFull(t, runtime)
	if fake.creates.Load() != 1 {
		t.Fatalf("Docker create calls = %d, want 1", fake.creates.Load())
	}
}

func TestAdmissionInitializationErrors(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	if err := runtime.ConfigureAdmission(context.Background(), 0); err == nil {
		t.Fatal("zero limit accepted")
	}
	fake.listStatus = 500
	if err := runtime.ConfigureAdmission(context.Background(), 1); err == nil {
		t.Fatal("inventory failure ignored")
	}
	fake.listStatus = 0
	configureCapacity(t, runtime, 1)
	if err := runtime.ConfigureAdmission(context.Background(), 2); err == nil {
		t.Fatal("reconfiguration accepted")
	}
}

func TestAdmissionRestartAdoptsPreviouslyAllocatedContainer(t *testing.T) {
	fake, original := newCapacityDocker(t)
	configureCapacity(t, original, 1)
	id := createWithCapacity(t, original)

	restarted := workspaceTestRuntime(t, fake.request)
	configureCapacity(t, restarted, 1)
	assertRuntimeFull(t, restarted)
	if err := restarted.Remove(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	createWithCapacity(t, restarted)
	assertRuntimeFull(t, restarted)
}

func TestAdmissionConcurrentCreationIncludesInFlightRequests(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	configureCapacity(t, runtime, 1)
	started, finish := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	unblock := func() { finishOnce.Do(func() { close(finish) }) }
	t.Cleanup(unblock)
	fake.beforeCreate = func(*http.Request) { close(started); <-finish }
	done := make(chan error, 1)
	go func() { _, err := runtime.Create(context.Background()); done <- err }()
	<-started
	var callers sync.WaitGroup
	for range 32 {
		callers.Add(1)
		go func() {
			defer callers.Done()
			assertRuntimeFull(t, runtime)
		}()
	}
	callers.Wait()
	if fake.creates.Load() != 1 {
		t.Errorf("Docker create calls = %d, want 1", fake.creates.Load())
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAdmissionRemovalOnlyReleasesConfirmedAbsence(t *testing.T) {
	for _, scenario := range []string{"success", "inspect missing", "delete missing", "delete failure", "inspect failure", "ownership changed"} {
		t.Run(scenario, func(t *testing.T) {
			fake, runtime := newCapacityDocker(t)
			configureCapacity(t, runtime, 1)
			id := createWithCapacity(t, runtime)
			wantReleased := false
			switch scenario {
			case "success":
				wantReleased = true
			case "inspect missing":
				delete(fake.items, id)
				wantReleased = true
			case "delete missing":
				fake.deleteStatus = 404
				wantReleased = true
			case "delete failure":
				fake.deleteStatus = 500
			case "inspect failure":
				fake.inspectStatus = 500
			case "ownership changed":
				fake.items[id].managed = false
			}
			err := runtime.Remove(context.Background(), id)
			if scenario == "success" && err != nil || scenario != "success" && err == nil {
				t.Fatalf("unexpected remove error: %v", err)
			}
			if wantReleased {
				fake.deleteStatus = 0
				// Duplicate absence checks must not release a newer reservation.
				createWithCapacity(t, runtime)
				_, _ = runtime.ownedContainerID(context.Background(), id)
				assertRuntimeFull(t, runtime)
			} else {
				assertRuntimeFull(t, runtime)
			}
		})
	}
}

func TestAdmissionCreationFailureReconciliation(t *testing.T) {
	for _, scenario := range []string{"rejected", "name conflict", "lost response cleaned", "cleanup failed", "unknown outcome", "late creation recovered"} {
		t.Run(scenario, func(t *testing.T) {
			fake, runtime := newCapacityDocker(t)
			configureCapacity(t, runtime, 1)
			switch scenario {
			case "rejected":
				fake.createStatus = 404 // Docker explicitly rejected a missing image.
			case "name conflict":
				fake.createStatus = 409
			case "lost response cleaned", "cleanup failed":
				fake.createLostResponse = true
				fake.createDespiteError = true
				if scenario == "cleanup failed" {
					fake.deleteStatus = 500
				}
			default:
				fake.createLostResponse = true
			}
			if id, err := runtime.Create(context.Background()); id != "" || err == nil {
				t.Fatalf("failed create = %q, %v", id, err)
			}
			fake.createLostResponse, fake.createDespiteError = false, false
			fake.createStatus = 0
			if scenario == "rejected" || scenario == "name conflict" || scenario == "lost response cleaned" {
				if fake.count() != 0 {
					t.Fatal("failed creation left a container")
				}
				createWithCapacity(t, runtime)
			} else {
				assertRuntimeFull(t, runtime)
				if scenario == "cleanup failed" {
					fake.deleteStatus = 0
					for id := range fake.items {
						if err := runtime.Remove(context.Background(), id); err != nil {
							t.Fatal(err)
						}
					}
					createWithCapacity(t, runtime)
				}
				if scenario == "late creation recovered" {
					fake.mu.Lock()
					fake.addLocked(fake.lastName, "created")
					fake.mu.Unlock()
					removed, err := runtime.RecoverCreated(context.Background(), time.Minute)
					if err != nil || len(removed) != 1 {
						t.Fatalf("recovery = %v, %v", removed, err)
					}
					createWithCapacity(t, runtime)
				}
			}
		})
	}
}

func TestAdmissionCanceledCreationSkipsDocker(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	configureCapacity(t, runtime, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runtime.Create(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled create error = %v", err)
	}
	if fake.creates.Load() != 0 {
		t.Fatal("canceled create reached Docker")
	}
	createWithCapacity(t, runtime)
}

func TestAdmissionRestoreRejectsAtCapacityBeforeCreatingTarget(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	configureCapacity(t, runtime, 1)
	createWithCapacity(t, runtime)
	if id, err := runtime.CreateFromCheckpoint(context.Background(), restoreTestArchive(t)); id != "" || !errors.Is(err, admission.ErrCapacityExceeded) {
		t.Fatalf("full restore = %q, %v", id, err)
	}
	if fake.creates.Load() != 1 || fake.count() != 1 {
		t.Fatal("full restore created another Docker container")
	}
}

func TestAdmissionWarmStartupFailureCleanup(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		t.Run(fmt.Sprint(cleanupFails), func(t *testing.T) {
			fake, runtime := newCapacityDocker(t)
			configureCapacity(t, runtime, 1)
			manager, err := pool.NewManager(runtime, 1)
			if err != nil {
				t.Fatal(err)
			}
			fake.startStatus = 500
			if cleanupFails {
				fake.deleteStatus = 500
			}
			if err := manager.Refill(context.Background()); err == nil {
				t.Fatal("warm startup failure ignored")
			}
			if cleanupFails {
				assertRuntimeFull(t, runtime)
			} else {
				createWithCapacity(t, runtime)
			}
		})
	}
}

func TestAdmissionWarmPoolTransfersReservation(t *testing.T) {
	fake, runtime := newCapacityDocker(t)
	configureCapacity(t, runtime, 2)
	manager, err := pool.NewManager(runtime, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Refill(context.Background()); err != nil {
		t.Fatal(err)
	}
	id, acquired, err := manager.AcquireReady(context.Background())
	if err != nil || !acquired {
		t.Fatalf("warm handoff = %q, %t, %v", id, acquired, err)
	}
	assertRuntimeFull(t, runtime)
	if err := manager.Refill(context.Background()); !errors.Is(err, admission.ErrCapacityExceeded) {
		t.Fatalf("refill while full = %v", err)
	}
	if err := runtime.Remove(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := manager.Refill(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.count() != 2 {
		t.Fatalf("Docker inventory = %d, want 2", fake.count())
	}
	if err := manager.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.count() != 0 {
		t.Fatal("idle pool containers survived shutdown")
	}
	createWithCapacity(t, runtime)
}

func TestAdmissionRestoreAndExecutionCleanup(t *testing.T) {
	for _, scenario := range []string{"restore success", "restore copy failure", "restore cleanup failure", "execution failure", "execution cancellation", "execution cleanup failure"} {
		t.Run(scenario, func(t *testing.T) {
			fake, runtime := newCapacityDocker(t)
			configureCapacity(t, runtime, 1)
			if strings.HasPrefix(scenario, "restore") {
				if scenario != "restore success" {
					fake.copyStatus = 500
				}
				if scenario == "restore cleanup failure" {
					fake.deleteStatus = 500
				}
				id, err := runtime.CreateFromCheckpoint(context.Background(), restoreTestArchive(t))
				if scenario == "restore success" {
					if err != nil || id == "" {
						t.Fatalf("restore = %q, %v", id, err)
					}
					assertRuntimeFull(t, runtime)
					if err := runtime.Remove(context.Background(), id); err != nil {
						t.Fatal(err)
					}
				} else if err == nil {
					t.Fatal("restore failure ignored")
				}
			} else {
				id := createWithCapacity(t, runtime)
				fake.execStatus = 500
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if scenario == "execution cancellation" {
					fake.beforeExec = cancel
				}
				if scenario == "execution cleanup failure" {
					fake.deleteStatus = 500
				}
				if _, err := runtime.Execute(ctx, id, []string{"true"}); err == nil {
					t.Fatal("execution failure ignored")
				} else if scenario == "execution cancellation" && !errors.Is(err, context.Canceled) {
					t.Fatalf("execution cancellation error = %v", err)
				}
			}
			if strings.Contains(scenario, "cleanup failure") {
				assertRuntimeFull(t, runtime)
			} else {
				createWithCapacity(t, runtime)
			}
		})
	}
}

func TestAdmissionRecoveryReleasesOnlyRemovedOrMissingContainers(t *testing.T) {
	for _, status := range []int{0, 404, 409, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fake, runtime := newCapacityDocker(t)
			fake.add("created")
			configureCapacity(t, runtime, 1)
			fake.deleteStatus = status
			_, err := runtime.RecoverCreated(context.Background(), time.Minute)
			if (err != nil) != (status == 500) {
				t.Fatalf("recovery error = %v", err)
			}
			if status == 0 || status == 404 {
				createWithCapacity(t, runtime)
			} else {
				assertRuntimeFull(t, runtime)
			}
		})
	}
}
