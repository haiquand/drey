package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/store"
)

// Package errors. Callers branch with errors.Is while receiving sanitized
// human-readable details.
var (
	// ErrCommitMismatch reports that the expected commit SHA is no longer the
	// commit checked out from Git. No entities are mutated.
	ErrCommitMismatch = errors.New("gitops sync: expected commit does not match current commit")
	// ErrPlanHasConflicts reports that a manual apply was refused because the
	// plan contains managed_by conflicts.
	ErrPlanHasConflicts = errors.New("gitops sync: plan contains conflicts")
	// ErrDeleteConfirmationRequired reports that a manual apply was refused
	// because the plan contains deletes without ConfirmDeletes.
	ErrDeleteConfirmationRequired = errors.New("gitops sync: deletes require explicit confirmation")
	// ErrRepoConfirmationRequired reports that a non-empty non-restic
	// repository directory needs its exact repository name confirmed.
	ErrRepoConfirmationRequired = errors.New("gitops sync: repository confirmation required")
	// ErrNonEmptyDirDisallowed reports that non-empty directory initialization
	// is disabled by configuration.
	ErrNonEmptyDirDisallowed = errors.New("gitops sync: non-empty directory initialization is disabled")
	// ErrManagedByConflict reports that an entity changed ownership between
	// plan and apply and must not be overwritten or deleted.
	ErrManagedByConflict = errors.New("gitops sync: entity is not managed by this sync")
	// ErrValidation reports invalid declarative bundle content or semantic
	// validation failure.
	ErrValidation = errors.New("gitops sync: validation failed")
)

// PlanAction enumerates the outcome of diffing one declared entity.
type PlanAction string

const (
	ActionCreate   PlanAction = "create"
	ActionUpdate   PlanAction = "update"
	ActionDelete   PlanAction = "delete"
	ActionConflict PlanAction = "conflict"
	ActionWarning  PlanAction = "warning"
)

// FieldDiff describes one changed field between Git and the database.
type FieldDiff struct {
	Field  string `json:"field"`
	Old    any    `json:"old"`
	New    any    `json:"new"`
	Secret bool   `json:"secret,omitempty"`
}

// PlanItem is one entity-level diff entry.
type PlanItem struct {
	EntityType          string      `json:"entity_type"`
	Name                string      `json:"name"`
	ResourceID          string      `json:"resource_id"`
	Action              PlanAction  `json:"action"`
	Reason              string      `json:"reason"`
	Fields              []FieldDiff `json:"fields"`
	RequiresRepoConfirm bool        `json:"requires_repo_confirm"`
	// Source provenance for declarative entities, included on conflicts so
	// operators can jump directly to file:line.
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Location string `json:"location,omitempty"`

	// blockedDelete marks a conflict emitted because deleting an owned entity
	// would cascade to or break a foreign-managed dependent. It is internal
	// and never serialized.
	blockedDelete bool
}

// PlanCounts aggregates plan items by action plus unchanged entities.
type PlanCounts struct {
	Create    int `json:"create"`
	Update    int `json:"update"`
	Delete    int `json:"delete"`
	Conflict  int `json:"conflict"`
	Warning   int `json:"warning"`
	Unchanged int `json:"unchanged"`
}

// SyncPlan is the structured, secret-free diff between Git and SQLite.
type SyncPlan struct {
	SyncID          string     `json:"sync_id"`
	SyncName        string     `json:"sync_name"`
	ManagedBy       string     `json:"managed_by"`
	Description     string     `json:"description,omitempty"`
	AggregatedYAML  string     `json:"aggregated_yaml,omitempty"`
	CommitSHA       string     `json:"commit_sha"`
	GeneratedAt     time.Time  `json:"generated_at"`
	Items           []PlanItem `json:"items"`
	Counts          PlanCounts `json:"counts"`
	HasConflicts    bool       `json:"has_conflicts"`
	HasDeletes      bool       `json:"has_deletes"`
	HasRepoWarnings bool       `json:"has_repo_warnings"`
}

// HasChanges reports whether the plan contains create/update/delete work.
func (p *SyncPlan) HasChanges() bool {
	if p == nil {
		return false
	}
	return p.Counts.Create+p.Counts.Update+p.Counts.Delete > 0
}

// HasWork reports whether the plan contains changes, conflicts or warnings.
func (p *SyncPlan) HasWork() bool {
	if p == nil {
		return false
	}
	return p.HasChanges() || p.Counts.Conflict > 0 || p.Counts.Warning > 0
}

// PlanRequest configures a Plan call.
type PlanRequest struct {
	SyncID  string
	Trigger string
	Actor   string
}

// ApplyRequest configures an Apply call.
type ApplyRequest struct {
	SyncID            string
	ExpectedCommitSHA string
	ConfirmDeletes    bool
	ConfirmRepoNames  []string
	Trigger           string
	Actor             string
	AutoApply         bool

	// clearQueuedOnStart is set by the coalesced queued-webhook worker so
	// webhooks coalesced before this apply begins are not mistaken for
	// webhooks arriving while the apply is converging.
	clearQueuedOnStart bool
}

// ApplyResult summarizes an Apply call.
type ApplyResult struct {
	Plan       *SyncPlan `json:"plan"`
	Status     string    `json:"status"`
	Applied    int       `json:"applied"`
	Skipped    int       `json:"skipped"`
	Errors     int       `json:"errors"`
	Created    int       `json:"created"`
	Updated    int       `json:"updated"`
	Deleted    int       `json:"deleted"`
	CommitSHA  string    `json:"commit_sha"`
	HasChanges bool      `json:"has_changes"`
}

// MarshalPlanJSON returns the canonical JSON persisted in last_plan_json.
func MarshalPlanJSON(plan *SyncPlan) (json.RawMessage, error) {
	if plan == nil {
		return nil, errors.New("gitops sync: plan is nil")
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return nil, fmt.Errorf("gitops sync: encode plan: %w", err)
	}
	return json.RawMessage(raw), nil
}

var gitSyncRepositoryNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func normalizeTrigger(trigger string) (string, error) {
	trimmed := strings.TrimSpace(trigger)
	if trimmed == "" {
		return store.AuditTriggerManual, nil
	}
	switch trimmed {
	case store.AuditTriggerManual, store.AuditTriggerWebhook, store.AuditTriggerPoll:
		return trimmed, nil
	default:
		return "", fmt.Errorf("%w: trigger %q must be manual, webhook or poll", ErrValidation, trimmed)
	}
}

func defaultActor(actor string, cfg *store.GitSync) string {
	if value := strings.TrimSpace(actor); value != "" {
		return value
	}
	if cfg != nil && strings.TrimSpace(cfg.Name) != "" {
		return "gitops:" + strings.TrimSpace(cfg.Name)
	}
	return "gitops"
}

func managedByFor(cfg *store.GitSync) string {
	return "git:" + strings.TrimSpace(cfg.Name)
}

// pathWithinRoot reports whether target is inside root. When allowRoot is true
// the root directory itself is accepted.
func pathWithinRoot(root, target string, allowRoot bool) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return allowRoot
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func canonicalJSON(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(raw)
}

func normalizeStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func stringSlicesEqual(a, b []string) bool {
	return canonicalJSON(normalizeStrings(a)) == canonicalJSON(normalizeStrings(b))
}

func containsRepoConfirm(names []string, target string) bool {
	for _, candidate := range names {
		if strings.TrimSpace(candidate) == target {
			return true
		}
	}
	return false
}
