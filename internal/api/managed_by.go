package api

import (
	"fmt"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

const gitManagedPrefix = "git:"

func isGitManaged(managedBy string) bool {
	return strings.HasPrefix(strings.TrimSpace(managedBy), gitManagedPrefix)
}

// validateUICreateManagedBy rejects client-supplied managed_by ownership on UI
// create endpoints. Only the empty default and the UI owner are accepted;
// Git-owned entities are created exclusively by internal GitOps sync apply.
func validateUICreateManagedBy(raw string) (string, error) {
	managedBy := strings.TrimSpace(raw)
	if managedBy == "" || managedBy == store.DefaultManagedBy {
		return managedBy, nil
	}
	return "", huma.Error400BadRequest(fmt.Sprintf(
		"managed_by %q is not allowed; UI-created resources must be %q or omitted",
		managedBy, store.DefaultManagedBy,
	))
}

// validateUIUpdateManagedBy prevents UI updates from claiming Git ownership
// while preserving existing non-Git legacy managed_by values.
func validateUIUpdateManagedBy(raw string) (string, error) {
	managedBy := strings.TrimSpace(raw)
	if isGitManaged(managedBy) {
		return "", huma.Error400BadRequest(fmt.Sprintf(
			"managed_by %q is not allowed; UI resources cannot claim Git ownership", managedBy,
		))
	}
	return managedBy, nil
}

func gitSyncOwner(managedBy string) string {
	trimmed := strings.TrimSpace(managedBy)
	if !strings.HasPrefix(trimmed, gitManagedPrefix) {
		return trimmed
	}
	return strings.TrimSpace(strings.TrimPrefix(trimmed, gitManagedPrefix))
}

// gitManagedConflict reports the 409 read-only lock for a git:<sync> entity.
// The message names the owning Sync and directs callers to edit in Git or
// delete the sync; detach is retired.
func gitManagedConflict(kind, name, managedBy string) error {
	owner := gitSyncOwner(managedBy)
	if owner == "" {
		owner = "unknown"
	}
	return huma.Error409Conflict(fmt.Sprintf(
		"%s %q is read-only because it is managed by Git sync %q; edit it in Git or delete the sync",
		kind, name, owner,
	))
}

func rejectGitManaged(kind, name, managedBy string) error {
	if isGitManaged(managedBy) {
		return gitManagedConflict(kind, name, managedBy)
	}
	return nil
}
