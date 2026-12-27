package job

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// ResolvedStep is the outcome of ActionSpec.ResolveParams. It carries the
// resolved parameter map (for example backup_id in place of backup_name) and
// the already-validated step metadata needed by RenderParams later.
type ResolvedStep struct {
	ID              string
	Uses            string
	Action          Action
	Needs           []string
	With            map[string]any
	Params          map[string]any
	Timeout         time.Duration
	ApprovalTimeout time.Duration
	Retry           *RetryPolicy
	ContinueOn      []ContinueCondition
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
	ResolveRepoByName(ctx context.Context, name string) (repoID string, err error)
}

// ReverseResolver is the symmetric id-to-name port used when rendering a
// stored job definition back into canonical YAML.
type ReverseResolver interface {
	ResolveBackupNameByID(ctx context.Context, id string) (name string, err error)
	ResolveHookNameByID(ctx context.Context, id string) (name string, err error)
	ResolveRepoNameByID(ctx context.Context, id string) (name string, err error)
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
	name, hasName, err := stringParam(with, "backup_name")
	if err != nil {
		return err
	}
	id, hasID, err := stringParam(with, "backup_id")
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

// NormalizeParams trims backup_name and backup_id so formatted and rendered
// YAML agree byte-for-byte with name resolution.
func (BackupActionSpec) NormalizeParams(with map[string]any) (map[string]any, error) {
	return normalizeTrimmedStringParams(with, "backup_name", "backup_id")
}

func stringParam(with map[string]any, key string) (string, bool, error) {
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

func nonNegativeIntValue(raw any, key string) (int, error) {
	var value int64
	switch typed := raw.(type) {
	case int:
		value = int64(typed)
	case int8:
		value = int64(typed)
	case int16:
		value = int64(typed)
	case int32:
		value = int64(typed)
	case int64:
		value = typed
	case uint:
		value = int64(typed)
	case uint8:
		value = int64(typed)
	case uint16:
		value = int64(typed)
	case uint32:
		value = int64(typed)
	case uint64:
		if typed > uint64(^uint(0)>>1) {
			return 0, fmt.Errorf("%w: with.%s must be a non-negative integer", ErrInvalidDefinition, key)
		}
		value = int64(typed)
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed {
			return 0, fmt.Errorf("%w: with.%s must be a non-negative integer", ErrInvalidDefinition, key)
		}
		value = int64(typed)
	default:
		return 0, fmt.Errorf("%w: with.%s must be a non-negative integer", ErrInvalidDefinition, key)
	}
	if value < 0 {
		return 0, fmt.Errorf("%w: with.%s must be a non-negative integer", ErrInvalidDefinition, key)
	}
	return int(value), nil
}

func nonNegativeIntParam(with map[string]any, key string) (int, bool, error) {
	if with == nil {
		return 0, false, nil
	}
	raw, ok := with[key]
	if !ok {
		return 0, false, nil
	}
	if raw == nil {
		return 0, true, fmt.Errorf("%w: with.%s must be a non-negative integer", ErrInvalidDefinition, key)
	}
	value, err := nonNegativeIntValue(raw, key)
	if err != nil {
		return 0, true, err
	}
	return value, true, nil
}

func boolParam(with map[string]any, key string) (bool, bool, error) {
	if with == nil {
		return false, false, nil
	}
	raw, ok := with[key]
	if !ok {
		return false, false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, true, fmt.Errorf("%w: with.%s must be a boolean", ErrInvalidDefinition, key)
	}
	return value, true, nil
}

// normalizeTrimmedStringParams clones with and trims each present string key,
// matching stringParam's trimming. nil values for trimmed keys are treated as
// absent, exactly as stringParam does.
func normalizeTrimmedStringParams(with map[string]any, keys ...string) (map[string]any, error) {
	if with == nil {
		return nil, nil
	}
	out := cloneAnyMap(with)
	for _, key := range keys {
		raw, ok := out[key]
		if !ok {
			continue
		}
		if raw == nil {
			delete(out, key)
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: with.%s must be a string", ErrInvalidDefinition, key)
		}
		out[key] = strings.TrimSpace(text)
	}
	return out, nil
}

func approvalTimeoutValue(raw any, key string) (time.Duration, error) {
	text, ok := raw.(string)
	if !ok {
		return 0, fmt.Errorf("%w: with.%s must be a duration string", ErrInvalidDefinition, key)
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, fmt.Errorf("%w: with.%s must not be empty", ErrInvalidTimeout, key)
	}
	duration, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%w: with.%s %q: %v", ErrInvalidTimeout, key, text, err)
	}
	if duration <= 0 || duration%time.Second != 0 {
		return 0, fmt.Errorf("%w: with.%s %q must be a positive whole number of seconds", ErrInvalidTimeout, key, text)
	}
	return duration, nil
}

func validateRepoParams(with map[string]any, action string) (string, bool, string, bool, error) {
	name, hasName, err := stringParam(with, "repo_name")
	if err != nil {
		return "", false, "", false, err
	}
	id, hasID, err := stringParam(with, "repo_id")
	if err != nil {
		return "", false, "", false, err
	}
	if (!hasName || name == "") && (!hasID || id == "") {
		return "", false, "", false, fmt.Errorf("%w: action %s requires with.repo_name or with.repo_id", ErrInvalidDefinition, action)
	}
	if hasName && name == "" {
		return "", false, "", false, fmt.Errorf("%w: with.repo_name must not be empty", ErrInvalidDefinition)
	}
	if hasID && id == "" {
		return "", false, "", false, fmt.Errorf("%w: with.repo_id must not be empty", ErrInvalidDefinition)
	}
	return name, hasName, id, hasID, nil
}

func resolveRepoID(ctx context.Context, with map[string]any, r Resolver, action string) (string, error) {
	name, hasName, id, hasID, err := validateRepoParams(with, action)
	if err != nil {
		return "", err
	}
	if hasName && name != "" {
		if r == nil {
			return "", fmt.Errorf("%w: repository resolver is required for %s %q", ErrInvalidDefinition, action, name)
		}
		resolvedID, err := r.ResolveRepoByName(ctx, name)
		if err != nil {
			return "", fmt.Errorf("%w: resolve repository %q: %w", ErrInvalidDefinition, name, err)
		}
		resolvedID = strings.TrimSpace(resolvedID)
		if resolvedID == "" {
			return "", fmt.Errorf("%w: repository %q resolved to an empty id", ErrInvalidDefinition, name)
		}
		return resolvedID, nil
	}
	if hasID && id != "" {
		return id, nil
	}
	return "", fmt.Errorf("%w: action %s requires with.repo_name or with.repo_id", ErrInvalidDefinition, action)
}

func renderRepoName(ctx context.Context, params map[string]any, r ReverseResolver, action string) (string, error) {
	id, hasID, err := stringParam(params, "repo_id")
	if err != nil {
		return "", err
	}
	name, hasName, err := stringParam(params, "repo_name")
	if err != nil {
		return "", err
	}
	if hasID && id != "" {
		if r == nil {
			return "", fmt.Errorf("%w: reverse resolver is required for repository id %q", ErrInvalidDefinition, id)
		}
		currentName, err := r.ResolveRepoNameByID(ctx, id)
		if err != nil {
			return "", fmt.Errorf("%w: resolve repository id %q: %w", ErrInvalidDefinition, id, err)
		}
		currentName = strings.TrimSpace(currentName)
		if currentName == "" {
			return "", fmt.Errorf("%w: repository id %q resolved to an empty name", ErrInvalidDefinition, id)
		}
		return currentName, nil
	}
	if hasName && name != "" {
		return name, nil
	}
	return "", fmt.Errorf("%w: action %s requires with.repo_id or with.repo_name to render", ErrInvalidDefinition, action)
}

func (BackupActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (BackupActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	name, hasName, _ := stringParam(with, "backup_name")
	id, hasID, _ := stringParam(with, "backup_id")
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
	id, hasID, err := stringParam(params, "backup_id")
	if err != nil {
		return nil, err
	}
	name, hasName, err := stringParam(params, "backup_name")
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

// CheckActionSpec implements the built-in check action.
type CheckActionSpec struct{}

// CheckActionName is the name of the built-in check action.
const CheckActionName = "check"

func (CheckActionSpec) Name() string { return CheckActionName }

func (CheckActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		switch key {
		case "repo_name", "repo_id", "read_data_subset":
		default:
			return fmt.Errorf("%w: action check has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	if _, _, _, _, err := validateRepoParams(with, CheckActionName); err != nil {
		return err
	}
	if raw, ok := with["read_data_subset"]; ok {
		text, ok := raw.(string)
		if !ok {
			return fmt.Errorf("%w: with.read_data_subset must be a string", ErrInvalidDefinition)
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("%w: with.read_data_subset must not be empty", ErrInvalidDefinition)
		}
	}
	return nil
}

// NormalizeParams trims repo_name, repo_id and read_data_subset so formatted
// and rendered YAML agree byte-for-byte with name resolution.
func (CheckActionSpec) NormalizeParams(with map[string]any) (map[string]any, error) {
	return normalizeTrimmedStringParams(with, "repo_name", "repo_id", "read_data_subset")
}

func (CheckActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (CheckActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	repoID, err := resolveRepoID(ctx, with, r, CheckActionName)
	if err != nil {
		return ResolvedStep{}, err
	}
	params := map[string]any{"repo_id": repoID}
	if subset, hasSubset, _ := stringParam(with, "read_data_subset"); hasSubset && subset != "" {
		params["read_data_subset"] = subset
	}
	return ResolvedStep{Action: ActionCheck, With: params, Params: params}, nil
}

func (CheckActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	repoName, err := renderRepoName(ctx, params, r, CheckActionName)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"repo_name": repoName}
	if subset, hasSubset, err := stringParam(params, "read_data_subset"); err != nil {
		return nil, err
	} else if hasSubset && subset != "" {
		out["read_data_subset"] = subset
	}
	return out, nil
}

// ForgetActionSpec implements the built-in forget action.
type ForgetActionSpec struct{}

// ForgetActionName is the name of the built-in forget action.
const ForgetActionName = "forget"

var forgetRetentionKeys = []string{"keep_last", "keep_daily", "keep_weekly", "keep_monthly"}

func (ForgetActionSpec) Name() string { return ForgetActionName }

func (ForgetActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		switch key {
		case "repo_name", "repo_id", "prune", "keep_last", "keep_daily", "keep_weekly", "keep_monthly":
		default:
			return fmt.Errorf("%w: action forget has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	if _, _, _, _, err := validateRepoParams(with, ForgetActionName); err != nil {
		return err
	}
	for _, key := range forgetRetentionKeys {
		if _, _, err := nonNegativeIntParam(with, key); err != nil {
			return err
		}
	}
	if _, _, err := boolParam(with, "prune"); err != nil {
		return err
	}
	return nil
}

// NormalizeParams trims repo_name and repo_id so formatted and rendered YAML
// agree byte-for-byte with name resolution.
func (ForgetActionSpec) NormalizeParams(with map[string]any) (map[string]any, error) {
	return normalizeTrimmedStringParams(with, "repo_name", "repo_id")
}

func (ForgetActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (ForgetActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	repoID, err := resolveRepoID(ctx, with, r, ForgetActionName)
	if err != nil {
		return ResolvedStep{}, err
	}
	params := map[string]any{"repo_id": repoID}
	for _, key := range forgetRetentionKeys {
		if value, present, err := nonNegativeIntParam(with, key); err != nil {
			return ResolvedStep{}, err
		} else if present {
			params[key] = value
		}
	}
	if prune, present, err := boolParam(with, "prune"); err != nil {
		return ResolvedStep{}, err
	} else if present {
		params["prune"] = prune
	}
	return ResolvedStep{Action: ActionForget, With: params, Params: params}, nil
}

func (ForgetActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	repoName, err := renderRepoName(ctx, params, r, ForgetActionName)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"repo_name": repoName}
	for _, key := range forgetRetentionKeys {
		raw, ok := params[key]
		if !ok {
			continue
		}
		value, err := nonNegativeIntValue(raw, key)
		if err != nil {
			return nil, err
		}
		out[key] = value
	}
	if raw, ok := params["prune"]; ok {
		value, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: with.prune must be a boolean", ErrInvalidDefinition)
		}
		out["prune"] = value
	}
	return out, nil
}

// ApprovalActionSpec implements the built-in approval action.
type ApprovalActionSpec struct{}

// ApprovalActionName is the name of the built-in approval action.
const ApprovalActionName = "approval"

func (ApprovalActionSpec) Name() string { return ApprovalActionName }

func (ApprovalActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		switch key {
		case "timeout", "message":
		default:
			return fmt.Errorf("%w: action approval has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	if raw, ok := with["timeout"]; ok {
		if _, err := approvalTimeoutValue(raw, "timeout"); err != nil {
			return err
		}
	}
	if raw, ok := with["message"]; ok {
		if _, ok := raw.(string); !ok {
			return fmt.Errorf("%w: with.message must be a string", ErrInvalidDefinition)
		}
	}
	return nil
}

// NormalizeParams canonicalizes the optional timeout duration string (for
// example 90s -> 1m30s) so formatted and rendered YAML agree byte-for-byte.
func (ApprovalActionSpec) NormalizeParams(with map[string]any) (map[string]any, error) {
	if with == nil {
		return nil, nil
	}
	out := cloneAnyMap(with)
	if raw, ok := out["timeout"]; ok {
		duration, err := approvalTimeoutValue(raw, "timeout")
		if err != nil {
			return nil, err
		}
		out["timeout"] = formatCompactDuration(duration)
	}
	return out, nil
}

func (ApprovalActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (ApprovalActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	normalized, err := (ApprovalActionSpec{}).NormalizeParams(with)
	if err != nil {
		return ResolvedStep{}, err
	}
	params := cloneAnyMap(normalized)
	if params == nil {
		params = map[string]any{}
	}
	timeout := DefaultApprovalTimeout
	if raw, ok := params["timeout"]; ok {
		timeout, err = approvalTimeoutValue(raw, "timeout")
		if err != nil {
			return ResolvedStep{}, err
		}
	}
	if message, ok := params["message"]; ok {
		params["message"] = message
	}
	return ResolvedStep{
		Action:          ActionApproval,
		With:            params,
		Params:          params,
		ApprovalTimeout: timeout,
	}, nil
}

func (ApprovalActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	out := map[string]any{}
	if raw, ok := params["timeout"]; ok {
		duration, err := approvalTimeoutValue(raw, "timeout")
		if err != nil {
			return nil, err
		}
		out["timeout"] = formatCompactDuration(duration)
	} else if step.ApprovalTimeout > 0 && step.ApprovalTimeout != DefaultApprovalTimeout {
		out["timeout"] = formatCompactDuration(step.ApprovalTimeout)
	}
	if raw, ok := params["message"]; ok {
		message, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: with.message must be a string", ErrInvalidDefinition)
		}
		out["message"] = message
	}
	return out, nil
}

// HTTPActionSpec implements inline HTTP hook nodes attached to job steps.
type HTTPActionSpec struct{}

// HTTPActionName is the name of the inline HTTP action.
const HTTPActionName = "http"

func (HTTPActionSpec) Name() string { return HTTPActionName }

func (HTTPActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		if key != "http" {
			return fmt.Errorf("%w: action http has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	raw, ok := with["http"]
	if !ok {
		return fmt.Errorf("%w: action http requires with.http inline definition", ErrInvalidDefinition)
	}
	if _, err := parseHookHTTP(raw, "with.http"); err != nil {
		return err
	}
	return nil
}

func (HTTPActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (HTTPActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	params := cloneAnyMap(with)
	return ResolvedStep{Action: ActionHTTP, With: params, Params: params}, nil
}

func (HTTPActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	if err := (HTTPActionSpec{}).ValidateParams(params); err != nil {
		return nil, err
	}
	return cloneAnyMap(params), nil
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

// CopyActionSpec implements the built-in copy action (`uses: copy`).
type CopyActionSpec struct{}

// CopyActionName is the name of the built-in copy action.
const CopyActionName = "copy"

var copyFilterListKeys = []string{"tags", "hosts", "paths", "snapshot_ids"}

func (CopyActionSpec) Name() string { return CopyActionName }

func (CopyActionSpec) ValidateParams(with map[string]any) error {
	for key := range with {
		switch key {
		case "from_repo", "to_repo", "from_repo_id", "to_repo_id", "tags", "hosts", "paths", "snapshot_ids":
		default:
			return fmt.Errorf("%w: action copy has unknown with field %q", ErrInvalidDefinition, key)
		}
	}
	fromName, hasFromName, err := stringParam(with, "from_repo")
	if err != nil {
		return err
	}
	fromID, hasFromID, err := stringParam(with, "from_repo_id")
	if err != nil {
		return err
	}
	toName, hasToName, err := stringParam(with, "to_repo")
	if err != nil {
		return err
	}
	toID, hasToID, err := stringParam(with, "to_repo_id")
	if err != nil {
		return err
	}
	if hasFromName && fromName == "" {
		return fmt.Errorf("%w: with.from_repo must not be empty", ErrInvalidDefinition)
	}
	if hasFromID && fromID == "" {
		return fmt.Errorf("%w: with.from_repo_id must not be empty", ErrInvalidDefinition)
	}
	if (!hasFromName || fromName == "") && (!hasFromID || fromID == "") {
		return fmt.Errorf("%w: action copy requires with.from_repo or with.from_repo_id", ErrInvalidDefinition)
	}
	if hasToName && toName == "" {
		return fmt.Errorf("%w: with.to_repo must not be empty", ErrInvalidDefinition)
	}
	if hasToID && toID == "" {
		return fmt.Errorf("%w: with.to_repo_id must not be empty", ErrInvalidDefinition)
	}
	if (!hasToName || toName == "") && (!hasToID || toID == "") {
		return fmt.Errorf("%w: action copy requires with.to_repo or with.to_repo_id", ErrInvalidDefinition)
	}
	if fromName != "" && toName != "" && fromName == toName {
		return fmt.Errorf("%w: action copy from_repo and to_repo must differ", ErrInvalidDefinition)
	}
	if fromID != "" && toID != "" && fromID == toID {
		return fmt.Errorf("%w: action copy from_repo and to_repo must differ", ErrInvalidDefinition)
	}
	for _, key := range copyFilterListKeys {
		if _, err := optionalStringSliceParam(with, key); err != nil {
			return err
		}
	}
	return nil
}

// NormalizeParams trims repository names/IDs and optional filter lists so
// formatted and rendered YAML stay deterministic.
func (CopyActionSpec) NormalizeParams(with map[string]any) (map[string]any, error) {
	out, err := normalizeTrimmedStringParams(with, "from_repo", "to_repo", "from_repo_id", "to_repo_id")
	if err != nil {
		return nil, err
	}
	for _, key := range copyFilterListKeys {
		values, err := optionalStringSliceParam(with, key)
		if err != nil {
			return nil, err
		}
		if values != nil {
			out[key] = values
		}
	}
	return out, nil
}

func (CopyActionSpec) ResolveParams(ctx context.Context, with map[string]any, r Resolver) (ResolvedStep, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := (CopyActionSpec{}).ValidateParams(with); err != nil {
		return ResolvedStep{}, err
	}
	fromID, err := resolveNamedRepoID(ctx, with, "from_repo", "from_repo_id", r)
	if err != nil {
		return ResolvedStep{}, err
	}
	toID, err := resolveNamedRepoID(ctx, with, "to_repo", "to_repo_id", r)
	if err != nil {
		return ResolvedStep{}, err
	}
	if fromID == toID {
		return ResolvedStep{}, fmt.Errorf("%w: action copy from_repo and to_repo must differ", ErrInvalidDefinition)
	}
	params := map[string]any{
		"from_repo_id": fromID,
		"to_repo_id":   toID,
	}
	for _, key := range copyFilterListKeys {
		values, err := optionalStringSliceParam(with, key)
		if err != nil {
			return ResolvedStep{}, err
		}
		if len(values) > 0 {
			params[key] = values
		}
	}
	return ResolvedStep{Action: ActionCopy, With: params, Params: params}, nil
}

func (CopyActionSpec) RenderParams(ctx context.Context, step ResolvedStep, r ReverseResolver) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := step.ResolvedParams()
	fromName, err := renderNamedRepoName(ctx, params, "from_repo", "from_repo_id", r)
	if err != nil {
		return nil, err
	}
	toName, err := renderNamedRepoName(ctx, params, "to_repo", "to_repo_id", r)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"from_repo": fromName,
		"to_repo":   toName,
	}
	for _, key := range copyFilterListKeys {
		values, err := optionalStringSliceParam(params, key)
		if err != nil {
			return nil, err
		}
		if len(values) > 0 {
			out[key] = values
		}
	}
	return out, nil
}

func resolveNamedRepoID(ctx context.Context, with map[string]any, nameKey, idKey string, r Resolver) (string, error) {
	name, hasName, err := stringParam(with, nameKey)
	if err != nil {
		return "", err
	}
	id, hasID, err := stringParam(with, idKey)
	if err != nil {
		return "", err
	}
	if hasID && id != "" {
		return id, nil
	}
	if hasName && name != "" {
		if r == nil {
			return "", fmt.Errorf("%w: resolver is required to resolve %s %q", ErrInvalidDefinition, nameKey, name)
		}
		resolvedID, err := r.ResolveRepoByName(ctx, name)
		if err != nil {
			return "", err
		}
		resolvedID = strings.TrimSpace(resolvedID)
		if resolvedID == "" {
			return "", fmt.Errorf("%w: repository %q resolved to an empty id", ErrInvalidDefinition, name)
		}
		return resolvedID, nil
	}
	return "", fmt.Errorf("%w: action copy requires with.%s or with.%s", ErrInvalidDefinition, nameKey, idKey)
}

func renderNamedRepoName(ctx context.Context, params map[string]any, nameKey, idKey string, r ReverseResolver) (string, error) {
	id, hasID, err := stringParam(params, idKey)
	if err != nil {
		return "", err
	}
	if hasID && id != "" {
		if r == nil {
			return "", fmt.Errorf("%w: reverse resolver is required to render %s %q", ErrInvalidDefinition, idKey, id)
		}
		name, err := r.ResolveRepoNameByID(ctx, id)
		if err != nil {
			return "", err
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return "", fmt.Errorf("%w: repository id %q resolved to an empty name", ErrInvalidDefinition, id)
		}
		return name, nil
	}
	name, hasName, err := stringParam(params, nameKey)
	if err != nil {
		return "", err
	}
	if hasName && name != "" {
		return name, nil
	}
	return "", fmt.Errorf("%w: action copy requires with.%s or with.%s to render", ErrInvalidDefinition, idKey, nameKey)
}

func optionalStringSliceParam(with map[string]any, key string) ([]string, error) {
	if with == nil {
		return nil, nil
	}
	raw, ok := with[key]
	if !ok || raw == nil {
		return nil, nil
	}
	switch typed := raw.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				return nil, fmt.Errorf("%w: with.%s must not contain empty entries", ErrInvalidDefinition, key)
			}
			out = append(out, trimmed)
		}
		return out, nil
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			str, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%w: with.%s entries must be strings", ErrInvalidDefinition, key)
			}
			trimmed := strings.TrimSpace(str)
			if trimmed == "" {
				return nil, fmt.Errorf("%w: with.%s must not contain empty entries", ErrInvalidDefinition, key)
			}
			out = append(out, trimmed)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: with.%s must be a list of strings", ErrInvalidDefinition, key)
	}
}

// DefaultRegistry returns a registry pre-populated with the built-in actions:
// backup, check, forget, approval, http and copy.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	_ = r.Register(BackupActionSpec{})
	_ = r.Register(CheckActionSpec{})
	_ = r.Register(ForgetActionSpec{})
	_ = r.Register(ApprovalActionSpec{})
	_ = r.Register(HTTPActionSpec{})
	_ = r.Register(CopyActionSpec{})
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
