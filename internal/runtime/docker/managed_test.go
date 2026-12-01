package dockerruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/montugol32/rekiln/internal/admission"
)

func TestManagedLabelRenameCompatibility(t *testing.T) {
	for _, labels := range []map[string]string{
		{managedLabel: "true"},
		{legacyManagedLabel: "true"},
		{managedLabel: "true", legacyManagedLabel: "true"},
	} {
		name, _ := json.Marshal(labels)
		t.Run(string(name), func(t *testing.T) {
			id := strings.Repeat("a", 64)
			newID := strings.Repeat("b", 64)
			removed := 0
			runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/containers/json"):
					var filters map[string]map[string]bool
					if err := json.Unmarshal([]byte(req.URL.Query().Get("filters")), &filters); err != nil {
						t.Fatal(err)
					}
					items := []any{}
					for key := range filters["label"] {
						if labels[strings.TrimSuffix(key, "=true")] == "true" {
							items = append(items, map[string]any{"Id": id, "Labels": labels, "State": "created", "Created": time.Now().Add(-5 * time.Minute).Unix()})
						}
					}
					body, _ := json.Marshal(items)
					return workspaceJSONResponse(200, string(body)), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/containers/"+id+"/json"):
					body, _ := json.Marshal(map[string]any{"Id": id, "Config": map[string]any{"Labels": labels}})
					return workspaceJSONResponse(200, string(body)), nil
				case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/containers/create"):
					var config struct{ Labels map[string]string }
					body, err := io.ReadAll(req.Body)
					if err != nil || json.Unmarshal(body, &config) != nil {
						t.Fatal("invalid creation request")
					}
					if config.Labels[managedLabel] != "true" || config.Labels[legacyManagedLabel] != "true" {
						t.Errorf("new containers must carry both ownership labels: %v", config.Labels)
					}
					return workspaceJSONResponse(201, `{"Id":"`+newID+`"}`), nil
				case req.Method == http.MethodDelete && strings.HasSuffix(req.URL.Path, "/containers/"+id):
					removed++
					return workspaceJSONResponse(204, ""), nil
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					return workspaceJSONResponse(500, `{"message":"unexpected request"}`), nil
				}
			})
			if err := runtime.ConfigureAdmission(context.Background(), 2); err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.ownedContainerID(context.Background(), id); err != nil {
				t.Fatalf("ownership rejected during rename: %v", err)
			}
			if _, err := runtime.Create(context.Background()); err != nil {
				t.Fatalf("inventory counted twice: %v", err)
			}
			if _, err := runtime.Create(context.Background()); !errors.Is(err, admission.ErrCapacityExceeded) {
				t.Fatalf("owned inventory was not counted: %v", err)
			}
			ids, err := runtime.RecoverCreated(context.Background(), time.Minute)
			if err != nil || len(ids) != 1 || removed != 1 {
				t.Fatalf("recovery = %v, %v, removals=%d; want one removal", ids, err, removed)
			}
		})
	}
}

func TestLegacyInventoryFailureDoesNotEnableAdmission(t *testing.T) {
	runtime := workspaceTestRuntime(t, func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Query().Get("filters"), legacyManagedLabel) {
			return workspaceJSONResponse(500, `{"message":"legacy inventory unavailable"}`), nil
		}
		return workspaceJSONResponse(200, "[]"), nil
	})
	if err := runtime.ConfigureAdmission(context.Background(), 10); err == nil || runtime.capacity != nil {
		t.Fatalf("failed inventory configured admission: %v", err)
	}
}
