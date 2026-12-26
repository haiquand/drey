package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

const maxSyncLocationLength = 4096

func hasControlChars(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasParentSegment(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func validateRepoName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", fmt.Errorf("%w: repository name must not be empty", ErrValidation)
	}
	if !gitSyncRepositoryNameRE.MatchString(trimmed) {
		return "", fmt.Errorf("%w: repository name %q must match %s", ErrValidation, trimmed, gitSyncRepositoryNameRE.String())
	}
	return trimmed, nil
}

func validateRepoLocation(repoType store.RepoType, location string) (string, error) {
	trimmed := strings.TrimSpace(location)
	if trimmed == "" {
		return "", fmt.Errorf("%w: repository location must not be empty", ErrValidation)
	}
	if len(trimmed) > maxSyncLocationLength {
		return "", fmt.Errorf("%w: repository location is too long", ErrValidation)
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("%w: repository location must not contain control characters", ErrValidation)
	}
	switch repoType {
	case store.RepoTypeLocal:
		if !filepath.IsAbs(trimmed) {
			return "", fmt.Errorf("%w: local repository location must be an absolute path", ErrValidation)
		}
		if hasParentSegment(trimmed) {
			return "", fmt.Errorf("%w: local repository location must not contain \"..\" segments", ErrValidation)
		}
		return filepath.Clean(trimmed), nil
	case store.RepoTypeREST:
		raw := strings.TrimPrefix(trimmed, "rest:")
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", fmt.Errorf("%w: rest repository location is not a valid URL", ErrValidation)
		}
		if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return "", fmt.Errorf("%w: rest repository location must be an http:// or https:// URL", ErrValidation)
		}
		if parsed.Host == "" {
			return "", fmt.Errorf("%w: rest repository location must include a host", ErrValidation)
		}
		if parsed.User != nil {
			return "", fmt.Errorf("%w: rest repository location must not embed credentials", ErrValidation)
		}
		if hasControlChars(parsed.Path) {
			return "", fmt.Errorf("%w: rest repository location must not contain control characters", ErrValidation)
		}
		// Store restic 0.18 canonical form with the rest: scheme selector.
		return "rest:" + raw, nil
	default:
		return "", fmt.Errorf("%w: repository type %q must be local or rest", ErrValidation, string(repoType))
	}
}

func normalizeLocalRepositoryLocation(location string) string {
	return filepath.Clean(strings.TrimSpace(location))
}

func isWindowsAbsolutePath(value string) bool {
	if len(value) < 3 {
		return false
	}
	c := value[0]
	return ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) &&
		value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

func validateSourcePathValue(field, value string, remote bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", fmt.Errorf("%w: %s must not be empty", ErrValidation, field)
	}
	if len(trimmed) > maxSyncLocationLength {
		return "", fmt.Errorf("%w: %s is too long", ErrValidation, field)
	}
	if hasControlChars(trimmed) {
		return "", fmt.Errorf("%w: %s must not contain control characters", ErrValidation, field)
	}
	if hasParentSegment(trimmed) {
		return "", fmt.Errorf("%w: %s must not contain \"..\" segments", ErrValidation, field)
	}
	if remote {
		if !strings.HasPrefix(trimmed, "/") && !isWindowsAbsolutePath(trimmed) {
			return "", fmt.Errorf("%w: %s must be an absolute path", ErrValidation, field)
		}
		if isWindowsAbsolutePath(trimmed) {
			return trimmed, nil
		}
		return pathpkg.Clean(trimmed), nil
	}
	if !filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("%w: %s must be an absolute path", ErrValidation, field)
	}
	return filepath.Clean(trimmed), nil
}

func validateSourcePaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: source paths must not be empty", ErrValidation)
	}
	cleaned := make([]string, 0, len(paths))
	for i, raw := range paths {
		value, err := validateSourcePathValue(fmt.Sprintf("paths[%d]", i), raw, true)
		if err != nil {
			return nil, err
		}
		cleaned = append(cleaned, value)
	}
	return cleaned, nil
}

func validateBackupPaths(paths []string, remote bool) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: backup paths must not be empty", ErrValidation)
	}
	cleaned := make([]string, 0, len(paths))
	for i, raw := range paths {
		value, err := validateSourcePathValue(fmt.Sprintf("paths[%d]", i), raw, remote)
		if err != nil {
			return nil, err
		}
		cleaned = append(cleaned, value)
	}
	return cleaned, nil
}

func validateExcludes(excludes []string) ([]string, error) {
	cleaned, err := core.ValidateBackupPatternList("excludes", excludes)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrValidation, err.Error())
	}
	return cleaned, nil
}

func validateAndNormalizeBackupOptions(spec *declarative.BackupSpec) error {
	var err error
	if spec.Excludes, err = core.ValidateBackupPatternList("excludes", spec.Excludes); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err.Error())
	}
	if spec.IExcludes, err = core.ValidateBackupPatternList("iexcludes", spec.IExcludes); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err.Error())
	}
	if spec.ExcludeFiles, err = core.ValidateBackupPatternList("exclude_files", spec.ExcludeFiles); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err.Error())
	}
	if spec.ExcludeIfPresent, err = core.ValidateBackupPatternList("exclude_if_present", spec.ExcludeIfPresent); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, err.Error())
	}
	spec.Host = strings.TrimSpace(spec.Host)
	if hasControlChars(spec.Host) {
		return fmt.Errorf("%w: host must not contain control characters", ErrValidation)
	}
	if spec.Compression, err = core.NormalizeCompression(spec.Compression); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, strings.TrimPrefix(err.Error(), "backup: "))
	}
	if spec.ExcludeLargerThan, err = core.NormalizeExcludeLargerThan(spec.ExcludeLargerThan); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, strings.TrimPrefix(err.Error(), "backup: "))
	}
	if err := core.ValidateBackupOptions(core.BackupOptions{
		ExcludeLargerThan: spec.ExcludeLargerThan,
		Host:              spec.Host,
		Compression:       spec.Compression,
		LimitUpload:       spec.LimitUpload,
		LimitDownload:     spec.LimitDownload,
		ReadConcurrency:   spec.ReadConcurrency,
	}); err != nil {
		return fmt.Errorf("%w: %s", ErrValidation, strings.TrimPrefix(err.Error(), "backup: "))
	}
	return nil
}

// hookConfigFromSpec normalises a declarative hook spec into the stored
// config_json shape using the shared hooks parser.
func hookConfigFromSpec(spec declarative.HookSpec) (map[string]any, error) {
	raw := map[string]any{"url": spec.HTTP.URL}
	if spec.HTTP.Method != "" {
		raw["method"] = spec.HTTP.Method
	}
	if len(spec.HTTP.Headers) > 0 {
		headers := make(map[string]any, len(spec.HTTP.Headers))
		for key, value := range spec.HTTP.Headers {
			headers[key] = value
		}
		raw["headers"] = headers
	}
	if spec.HTTP.BodyTemplate != "" {
		raw["body_template"] = spec.HTTP.BodyTemplate
	}
	if spec.HTTP.SecretHeader != "" {
		raw["secret_header"] = spec.HTTP.SecretHeader
	}
	if spec.HTTP.SecretPrefix != "" {
		raw["secret_prefix"] = spec.HTTP.SecretPrefix
	}
	parsed, err := hooks.ParseConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: hook %q invalid config: %v", ErrValidation, spec.Name, err)
	}
	return hookConfigMap(parsed), nil
}

func hookConfigFromStored(raw map[string]any) (map[string]any, error) {
	parsed, err := hooks.ParseConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: stored hook config is invalid: %v", ErrValidation, err)
	}
	return hookConfigMap(parsed), nil
}

func hookConfigMap(parsed hooks.Config) map[string]any {
	cfg := map[string]any{"url": parsed.URL, "method": parsed.Method}
	if len(parsed.Headers) > 0 {
		headers := make(map[string]any, len(parsed.Headers))
		keys := make([]string, 0, len(parsed.Headers))
		for key := range parsed.Headers {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			headers[key] = parsed.Headers[key]
		}
		cfg["headers"] = headers
	}
	if parsed.BodyTemplate != "" {
		cfg["body_template"] = parsed.BodyTemplate
	}
	if parsed.SecretHeader != "" {
		cfg["secret_header"] = parsed.SecretHeader
	}
	if parsed.SecretPrefix != "" {
		cfg["secret_prefix"] = parsed.SecretPrefix
	}
	return cfg
}

func scheduleFromOn(on *job.JobOn) *store.Schedule {
	if on == nil {
		return nil
	}
	overlap := store.ScheduleOverlapPolicy(strings.TrimSpace(on.Overlap))
	if overlap == "" {
		overlap = store.ScheduleOverlapSkip
	}
	timezone := strings.TrimSpace(on.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	return &store.Schedule{
		Enabled:       true,
		CronExpr:      strings.TrimSpace(on.Cron),
		Timezone:      timezone,
		OverlapPolicy: overlap,
	}
}

func scheduleConfig(schedule store.Schedule) map[string]any {
	if !schedule.Enabled && strings.TrimSpace(schedule.CronExpr) == "" {
		return map[string]any{"enabled": false}
	}
	overlap := string(schedule.OverlapPolicy)
	if overlap == "" {
		overlap = string(store.ScheduleOverlapSkip)
	}
	timezone := strings.TrimSpace(schedule.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	return map[string]any{
		"enabled":        schedule.Enabled,
		"cron":           strings.TrimSpace(schedule.CronExpr),
		"timezone":       timezone,
		"overlap_policy": overlap,
	}
}

func desiredScheduleConfig(on *job.JobOn) map[string]any {
	if on == nil {
		return map[string]any{"enabled": false}
	}
	return scheduleConfig(*scheduleFromOn(on))
}

func scheduleEqual(existing store.Schedule, on *job.JobOn) bool {
	return canonicalJSON(scheduleConfig(existing)) == canonicalJSON(desiredScheduleConfig(on))
}

func retentionMap(spec declarative.RetentionSpec) map[string]any {
	out := map[string]any{}
	if spec.KeepLast > 0 {
		out["keep_last"] = spec.KeepLast
	}
	if spec.KeepDaily > 0 {
		out["keep_daily"] = spec.KeepDaily
	}
	if spec.KeepWeekly > 0 {
		out["keep_weekly"] = spec.KeepWeekly
	}
	if spec.KeepMonthly > 0 {
		out["keep_monthly"] = spec.KeepMonthly
	}
	return out
}

func retentionSpecFromMap(raw map[string]any) declarative.RetentionSpec {
	return declarative.RetentionSpec{
		KeepLast:    intFromAny(raw["keep_last"]),
		KeepDaily:   intFromAny(raw["keep_daily"]),
		KeepWeekly:  intFromAny(raw["keep_weekly"]),
		KeepMonthly: intFromAny(raw["keep_monthly"]),
	}
}

func intFromAny(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return int(parsed)
		}
	}
	return 0
}

// bundleJobResolver adapts bundle declarations plus stored rows to the narrow
// core/job resolver port.
type bundleJobResolver struct {
	store  *store.Store
	bundle *declarative.Bundle
	repos  map[string]struct{}
	backs  map[string]struct{}
	hks    map[string]struct{}
}

func newBundleJobResolver(bundle *declarative.Bundle, st *store.Store) *bundleJobResolver {
	r := &bundleJobResolver{
		store:  st,
		bundle: bundle,
		repos:  make(map[string]struct{}),
		backs:  make(map[string]struct{}),
		hks:    make(map[string]struct{}),
	}
	if bundle != nil {
		for _, spec := range bundle.Repositories {
			r.repos[spec.Name] = struct{}{}
		}
		for _, spec := range bundle.Backups {
			r.backs[spec.Name] = struct{}{}
		}
		for _, spec := range bundle.Hooks {
			r.hks[spec.Name] = struct{}{}
		}
	}
	return r
}

func (r *bundleJobResolver) ResolveBackupByName(ctx context.Context, name string) (string, error) {
	if backup, err := r.store.GetBackupByName(ctx, name); err == nil {
		return backup.ID, nil
	} else if _, inBundle := r.backs[name]; !inBundle {
		return "", err
	}
	return "pending-backup:" + name, nil
}

func (r *bundleJobResolver) ResolveHookByName(ctx context.Context, name string) (string, error) {
	if hook, err := r.store.GetHookByName(ctx, name); err == nil {
		return hook.ID, nil
	} else if _, inBundle := r.hks[name]; !inBundle {
		return "", err
	}
	return "pending-hook:" + name, nil
}

func (r *bundleJobResolver) ResolveRepoByName(ctx context.Context, name string) (string, error) {
	if repo, err := r.store.GetRepositoryByName(ctx, name); err == nil {
		return repo.ID, nil
	} else if _, inBundle := r.repos[name]; !inBundle {
		return "", err
	}
	return "pending-repo:" + name, nil
}

func (r *bundleJobResolver) ResolveBackupNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-backup:") {
		return strings.TrimPrefix(id, "pending-backup:"), nil
	}
	backup, err := r.store.GetBackup(ctx, id)
	if err != nil {
		return "", err
	}
	return backup.Name, nil
}

func (r *bundleJobResolver) ResolveHookNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-hook:") {
		return strings.TrimPrefix(id, "pending-hook:"), nil
	}
	hook, err := r.store.GetHook(ctx, id)
	if err != nil {
		return "", err
	}
	return hook.Name, nil
}

func (r *bundleJobResolver) ResolveRepoNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-repo:") {
		return strings.TrimPrefix(id, "pending-repo:"), nil
	}
	repo, err := r.store.GetRepository(ctx, id)
	if err != nil {
		return "", err
	}
	return repo.Name, nil
}

var _ job.Resolver = (*bundleJobResolver)(nil)
var _ job.ReverseResolver = (*bundleJobResolver)(nil)

// validateBundle performs semantic validation that sits on top of the shared
// declarative pipeline and normalises locations/paths in place so plan and
// apply operate on identical values.
func (e *Engine) validateBundle(ctx context.Context, cfg *store.GitSync, bundle *declarative.Bundle, resolver declarative.SecretValueResolver) error {
	own := managedByFor(cfg)

	for i := range bundle.Repositories {
		spec := &bundle.Repositories[i]
		if _, err := validateRepoName(spec.Name); err != nil {
			return err
		}
		repoType := store.RepoType(strings.TrimSpace(spec.Type))
		location, err := validateRepoLocation(repoType, spec.Location)
		if err != nil {
			return fmt.Errorf("repository %q: %w", spec.Name, err)
		}
		spec.Location = location

		existing, err := existingRepository(ctx, e.store, spec.Name)
		if err != nil {
			return err
		}
		if existing != nil && existing.ManagedBy == own && repoType != existing.Type {
			return fmt.Errorf("%w: repository %q type cannot be changed", ErrValidation, spec.Name)
		}
		if existing != nil && existing.ManagedBy == own && existing.Type == store.RepoTypeLocal &&
			normalizeLocalRepositoryLocation(existing.Location) != normalizeLocalRepositoryLocation(location) {
			return fmt.Errorf("%w: repository %q local repository location cannot be changed", ErrValidation, spec.Name)
		}
		if existing == nil {
			if spec.Password == "" {
				return fmt.Errorf("%w: repository %q password is required for a new repository", ErrValidation, spec.Name)
			}
		}
		if spec.Password != "" {
			resolved, err := declarative.ResolveSecret(ctx, spec.Password, resolver)
			if err != nil {
				return fmt.Errorf("repository %q password: %w", spec.Name, err)
			}
			if strings.TrimSpace(resolved) == "" {
				return fmt.Errorf("%w: repository %q password must not be empty", ErrValidation, spec.Name)
			}
		}
		if _, err := resolveRepositoryRestAuth(ctx, e.store, resolver, nil, *spec, repoType, existing); err != nil {
			return err
		}
		if existing == nil && strings.TrimSpace(spec.CopyChunkerParamsFrom) != "" {
			fromName := strings.TrimSpace(spec.CopyChunkerParamsFrom)
			foundInBundle := false
			for _, candidate := range bundle.Repositories {
				if candidate.Name == fromName {
					foundInBundle = true
					break
				}
			}
			if !foundInBundle {
				if _, err := existingRepository(ctx, e.store, fromName); err != nil {
					return err
				} else if _, err := e.store.GetRepositoryByName(ctx, fromName); err != nil {
					return fmt.Errorf("%w: repository %q copy_chunker_params_from references unknown repository %q", ErrValidation, spec.Name, fromName)
				}
			}
		}
	}

	for i := range bundle.Sources {
		spec := &bundle.Sources[i]
		paths, err := validateSourcePaths(spec.Paths)
		if err != nil {
			return fmt.Errorf("source %q: %w", spec.Name, err)
		}
		agent, err := e.resolveActiveAgentByName(ctx, spec.AgentName, fmt.Sprintf("source %q", spec.Name))
		if err != nil {
			return err
		}
		if agent == nil {
			if err := e.validateBundleSourceContainment(ctx, bundle, paths); err != nil {
				return fmt.Errorf("source %q: %w", spec.Name, err)
			}
		}
		excludes, err := validateExcludes(spec.Excludes)
		if err != nil {
			return fmt.Errorf("source %q: %w", spec.Name, err)
		}
		spec.Paths = paths
		spec.Excludes = excludes
	}

	for i := range bundle.Hooks {
		spec := &bundle.Hooks[i]
		if _, err := hookConfigFromSpec(*spec); err != nil {
			return err
		}
	}

	for i := range bundle.Backups {
		spec := &bundle.Backups[i]
		explicitAgentID := ""
		if agent, err := e.resolveActiveAgentByName(ctx, spec.AgentName, fmt.Sprintf("backup %q", spec.Name)); err != nil {
			return err
		} else if agent != nil {
			explicitAgentID = agent.ID
		}
		if spec.SourceName != "" {
			// Source paths were validated when declared in this bundle; for an
			// externally stored source still verify the paths are usable.
			source, sourceAgentID, err := e.lookupSourceSpecWithAgent(ctx, bundle, spec.SourceName)
			if err != nil {
				return fmt.Errorf("backup %q: %w", spec.Name, err)
			}
			agentID, err := resolveBackupAgentID(spec.Name, spec.SourceName, sourceAgentID, explicitAgentID)
			if err != nil {
				return err
			}
			remote := agentID != ""
			paths, err := validateBackupPaths(source.Paths, remote)
			if err != nil {
				return fmt.Errorf("backup %q source %q: %w", spec.Name, spec.SourceName, err)
			}
			if err := e.validateBackupContainment(ctx, bundle, *spec, paths, remote); err != nil {
				return fmt.Errorf("backup %q source %q: %w", spec.Name, spec.SourceName, err)
			}
			if err := validateAndNormalizeBackupOptions(spec); err != nil {
				return fmt.Errorf("backup %q: %w", spec.Name, err)
			}
		} else {
			remote := explicitAgentID != ""
			paths, err := validateBackupPaths(spec.Paths, remote)
			if err != nil {
				return fmt.Errorf("backup %q: %w", spec.Name, err)
			}
			if err := e.validateBackupContainment(ctx, bundle, *spec, paths, remote); err != nil {
				return err
			}
			if err := validateAndNormalizeBackupOptions(spec); err != nil {
				return fmt.Errorf("backup %q: %w", spec.Name, err)
			}
			spec.Paths = paths
		}
	}

	resolverJob := newBundleJobResolver(bundle, e.store)
	for i := range bundle.Jobs {
		spec := &bundle.Jobs[i]
		compiled, err := job.CompileJobYAML(ctx, &spec.JobYAML, resolverJob)
		if err != nil {
			return fmt.Errorf("%w: job %q: %v", ErrValidation, spec.Name, err)
		}
		for _, step := range compiled.Steps {
			if id, ok := step.Params["backup_id"].(string); ok && strings.TrimSpace(id) != "" {
				if _, err := resolverJob.ResolveBackupNameByID(ctx, strings.TrimSpace(id)); err != nil {
					return fmt.Errorf("%w: job %q step %q references unknown backup_id", ErrValidation, spec.Name, step.ID)
				}
			}
			if id, ok := step.Params["repo_id"].(string); ok && strings.TrimSpace(id) != "" {
				if _, err := resolverJob.ResolveRepoNameByID(ctx, strings.TrimSpace(id)); err != nil {
					return fmt.Errorf("%w: job %q step %q references unknown repo_id", ErrValidation, spec.Name, step.ID)
				}
			}
		}
	}
	return nil
}

func existingRepository(ctx context.Context, st *store.Store, name string) (*store.Repository, error) {
	repo, err := st.GetRepositoryByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return repo, nil
}

// resolveActiveAgentByName resolves an agent_name to a registered, non-revoked
// agent. Offline agents are allowed during Plan/Apply so one disconnected host
// does not block the entire GitOps sync batch.
func (e *Engine) resolveActiveAgentByName(ctx context.Context, name, owner string) (*store.Agent, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, nil
	}
	agent, err := e.store.GetAgentByName(ctx, trimmed)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: %s references unknown agent %q", ErrValidation, owner, trimmed)
		}
		return nil, err
	}
	if agent.Revoked() {
		return nil, fmt.Errorf("%w: %s references revoked agent %q", ErrValidation, owner, trimmed)
	}
	return agent, nil
}

// resolveActiveAgentByID checks an already-persisted agent_id referenced via a
// stored source. Missing or revoked agents block Plan/Apply; offline agents
// remain allowed.
func (e *Engine) resolveActiveAgentByID(ctx context.Context, agentID, owner string) (*store.Agent, error) {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return nil, nil
	}
	agent, err := e.store.GetAgentByID(ctx, trimmed)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: %s references unknown agent %q", ErrValidation, owner, trimmed)
		}
		return nil, err
	}
	if agent.Revoked() {
		return nil, fmt.Errorf("%w: %s references revoked agent %q", ErrValidation, owner, agent.Name)
	}
	return agent, nil
}

// resolveBackupAgentID merges the execution agent inherited from a bound source
// with an explicit backup agent_name. When both are non-empty and disagree it
// returns an explicit ErrValidation error.
func resolveBackupAgentID(backupName, sourceName, sourceAgentID, explicitAgentID string) (string, error) {
	src := strings.TrimSpace(sourceAgentID)
	exp := strings.TrimSpace(explicitAgentID)
	if src != "" && exp != "" && src != exp {
		return "", fmt.Errorf("%w: backup %q agent_name conflicts with bound source %q agent", ErrValidation, backupName, sourceName)
	}
	if src != "" {
		return src, nil
	}
	return exp, nil
}

func (e *Engine) lookupSourceSpec(ctx context.Context, bundle *declarative.Bundle, name string) (*declarative.SourceSpec, error) {
	spec, _, err := e.lookupSourceSpecWithAgent(ctx, bundle, name)
	return spec, err
}

func (e *Engine) lookupSourceSpecWithAgent(ctx context.Context, bundle *declarative.Bundle, name string) (*declarative.SourceSpec, string, error) {
	for i := range bundle.Sources {
		if bundle.Sources[i].Name == name {
			agentID := ""
			if agent, err := e.resolveActiveAgentByName(ctx, bundle.Sources[i].AgentName, fmt.Sprintf("source %q", bundle.Sources[i].Name)); err != nil {
				return nil, "", err
			} else if agent != nil {
				agentID = agent.ID
			}
			return &bundle.Sources[i], agentID, nil
		}
	}
	source, err := e.store.GetSourceByName(ctx, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, "", fmt.Errorf("%w: unknown source %q", ErrValidation, name)
		}
		return nil, "", err
	}
	sourceAgentID := strings.TrimSpace(source.AgentID)
	if _, err := e.resolveActiveAgentByID(ctx, sourceAgentID, fmt.Sprintf("source %q", source.Name)); err != nil {
		return nil, "", err
	}
	return &declarative.SourceSpec{Name: source.Name, Paths: source.Paths, Excludes: source.Excludes}, sourceAgentID, nil
}

func (e *Engine) desiredReferenceLookup(ctx context.Context, own string) declarative.ReferenceLookupFunc {
	return func(kind declarative.EntityKind, name string) bool {
		var managedBy string
		var err error
		switch kind {
		case declarative.EntityRepositories:
			var repo *store.Repository
			repo, err = e.store.GetRepositoryByName(ctx, name)
			if err == nil {
				managedBy = repo.ManagedBy
			}
		case declarative.EntitySources:
			var source *store.Source
			source, err = e.store.GetSourceByName(ctx, name)
			if err == nil {
				managedBy = source.ManagedBy
			}
		case declarative.EntityBackups:
			var backup *store.Backup
			backup, err = e.store.GetBackupByName(ctx, name)
			if err == nil {
				managedBy = backup.ManagedBy
			}
		case declarative.EntityHooks:
			var hook *store.Hook
			hook, err = e.store.GetHookByName(ctx, name)
			if err == nil {
				managedBy = hook.ManagedBy
			}
		default:
			return false
		}
		if err != nil {
			return false
		}
		// An entity owned by this sync but no longer declared in Git will be
		// deleted by this plan, so it must not satisfy a remaining reference.
		return managedBy != own
	}
}
