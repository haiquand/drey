package job

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ResolvedStep is the outcome of ActionSpec.ResolveParams. It carries the
// resolved parameter map (for example backup_id in place of backup_name) and
// the already-validated step metadata needed by RenderParams later.
type ResolvedStep struct {
	ID         string
	Uses       string
	Action     Action
	Needs      []string
	With       map[string]any
	Params     map[string]any
	Timeout    time.Duration
	Retry      *RetryPolicy
	ContinueOn []ContinueCondition
}

// ResolvedParams returns the parameter map regardless of which alias the caller
// populated.
func (s ResolvedStep) ResolvedParams() map[string]any {
	if s.With != nil {
		return s.With
	}
	return s.Params
}

// Resolver is the narrow name-to-id port injected by the persistence layer.
// internal/core/job never imports storage or HTTP packages.
type Resolver interface {
	ResolveBackupByName(ctx context.Context, name string) (backupID string, err error)
	ResolveHookByName(ctx context.Context, name string) (hookID string, err error)
}

// ReverseResolver is the symmetric id-to-name port used when rendering a
// stored job definition back into canonical YAML.
type ReverseResolver interface {
	ResolveBackupNameByID(ctx context.Context, id string) (name string, err error)
	ResolveHookNameByID(ctx context.Context, id string) (name string, err error)
}

// ActionSpec defines the complete contract for one built-in step action.
// Adding a future action only requires implementing this interface and
// registering it; the YAML compiler and DAG engine do not change.
type ActionSpec interface {
	Name() string
	ValidateParams(with map[string]any) error
	ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error)
	RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error)
}

// BackupActionSpec implements the single built-in M3.7 action: backup.
type BackupActionSpec struct{}

// BackupAction is the name of the built-in backup action.
const BackupActionName = "backup"

func (BackupActionSpec) Name() string { return BackupActionName }

func (BackupActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		if key != "backup_name" && key != "backup_id" {
			return fmt.Errorf("%w: action backup has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	name, hasName, err := backupStringParam(with, "backup_name")
	if err != nil {
		return err
	}
	id, hasID, err := backupStringParam(with, "backup_id")
	if err != nil {
		return err
	}
	if (!hasName || name == "") && (!hasID || id == "") {
		return fmt.Errorf("%w: action backup requires with.backup_name or with.backup_id", ErrInvalidDefinition)
	}
	if hasName && name == "" {
		return fmt.Errorf("%w: with.backup_name must not be empty", ErrInvalidDefinition)
	}
	if hasID && id == "" {
		return fmt.Errorf("%w: with.backup_id must not be empty", ErrInvalidDefinition)
	}
	return nil
}

func backupStringParam(with map[string]any, key string) (string, bool, error) {
	if with == nil {
		return "", false, nil
	}
	raw, ok := with[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", true, fmt.Errorf("%w: with.%s must be a string", ErrInvalidDefinition, key)
	}
	return strings.TrimSpace(text), true, nil
}

func (BackupActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (BackupActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	name, hasName, _ := backupStringParam(with, "backup_name")
	id, hasID, _ := backupStringParam(with, "backup_id")
	switch {
	case hasName && name != "":
		if r == nil {
			return ResolvedStep{}, fmt.Errorf("%w: backup resolver is required for backup %q", ErrInvalidDefinition, name)
		}
		resolvedID, err := r.ResolveBackupByName(ctx, name)
		if err != nil {
			return ResolvedStep{}, fmt.Errorf("%w: resolve backup %q: %w", ErrInvalidDefinition, name, err)
		}
		resolvedID = strings.TrimSpace(resolvedID)
		if resolvedID == "" {
			return ResolvedStep{}, fmt.Errorf("%w: backup %q resolved to an empty id", ErrInvalidDefinition, name)
		}
		params := map[string]any{"backup_id": resolvedID}
		return ResolvedStep{Action: ActionBackup, With: params, Params: params}, nil
	case hasID && id != "":
		params := map[string]any{"backup_id": id}
		return ResolvedStep{Action: ActionBackup, With: params, Params: params}, nil
	default:
		return ResolvedStep{}, fmt.Errorf("%w: action backup requires with.backup_name or with.backup_id", ErrInvalidDefinition)
	}
}

func (BackupActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	id, hasID, err := backupStringParam(params, "backup_id")
	if err != nil {
		return nil, err
	}
	name, hasName, err := backupStringParam(params, "backup_name")
	if err != nil {
		return nil, err
	}
	if hasID && id != "" {
		if r == nil {
			return nil, fmt.Errorf("%w: reverse resolver is required for backup id %q", ErrInvalidDefinition, id)
		}
		currentName, err := r.ResolveBackupNameByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve backup id %q: %w", ErrInvalidDefinition, id, err)
		}
		currentName = strings.TrimSpace(currentName)
		if currentName == "" {
			return nil, fmt.Errorf("%w: backup id %q resolved to an empty name", ErrInvalidDefinition, id)
		}
		return map[string]any{"backup_name": currentName}, nil
	}
	if hasName && name != "" {
		return map[string]any{"backup_name": name}, nil
	}
	return nil, fmt.Errorf("%w: action backup requires with.backup_id or with.backup_name to render", ErrInvalidDefinition)
}

// Registry is a small name-indexed catalog of ActionSpec implementations.
type Registry struct {
	mu    sync.RWMutex
	specs map[string]ActionSpec
}

// NewRegistry returns an empty action registry.
func NewRegistry() *Registry {
	return &Registry{specs: make(map[string]ActionSpec)}
}

// DefaultRegistry returns a registry pre-populated with the single built-in
// M3.7 action: backup. Other historical actions (check/forget/approval) are
// deliberately not registered in YAML v1.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	_ = r.Register(BackupActionSpec{})
	return r
}

// BuiltinRegistry is an alias for DefaultRegistry.
func BuiltinRegistry() *Registry { return DefaultRegistry() }

// Register adds an ActionSpec. Duplicate or empty names are rejected.
func (r *Registry) Register(spec ActionSpec) error {
	if r == nil {
		return fmt.Errorf("%w: nil registry", ErrInvalidDefinition)
	}
	if spec == nil {
		return fmt.Errorf("%w: nil action spec", ErrInvalidDefinition)
	}
	name := strings.TrimSpace(spec.Name())
	if name == "" {
		return fmt.Errorf("%w: action name must not be empty", ErrInvalidDefinition)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.specs == nil {
		r.specs = make(map[string]ActionSpec)
	}
	if _, exists := r.specs[name]; exists {
		return fmt.Errorf("%w: action %q is already registered", ErrInvalidDefinition, name)
	}
	r.specs[name] = spec
	return nil
}

// MustRegister registers spec and panics on error. Intended for init/setup.
func (r *Registry) MustRegister(spec ActionSpec) {
	if err := r.Register(spec); err != nil {
		panic(err)
	}
}

// Get looks up an action by name.
func (r *Registry) Get(name string) (ActionSpec, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.specs[strings.TrimSpace(name)]
	return spec, ok
}

// Has reports whether an action is registered.
func (r *Registry) Has(name string) bool {
	_, ok := r.Get(name)
	return ok
}

// Names returns the registered action names in deterministic sorted order.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.specs))
	for name := range r.specs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
