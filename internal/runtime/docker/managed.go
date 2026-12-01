package dockerruntime

import (
	"context"
	"fmt"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const managedLabel = "rekiln.managed"
const legacyManagedLabel = "agentbox.managed"

func managedContainer(labels map[string]string) bool {
	return labels[managedLabel] == "true" || labels[legacyManagedLabel] == "true"
}

// Docker combines label filters with AND, so query each ownership label
// separately and deduplicate containers carrying both during the rename.
func (r *Runtime) listManagedContainers(ctx context.Context, state string) ([]container.Summary, error) {
	seen := make(map[string]bool)
	var items []container.Summary
	for _, label := range []string{managedLabel, legacyManagedLabel} {
		filters := make(client.Filters).Add("label", label+"=true")
		if state != "" {
			filters.Add("status", state)
		}
		listed, err := r.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filters})
		if err != nil {
			return nil, fmt.Errorf("list managed containers (%s): %w", label, err)
		}
		for _, item := range listed.Items {
			if managedContainer(item.Labels) && !seen[item.ID] {
				seen[item.ID] = true
				items = append(items, item)
			}
		}
	}
	return items, nil
}
