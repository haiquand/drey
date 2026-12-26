package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

type yamlFileRequest struct {
	Path    string `json:"path,omitempty" doc:"Optional diagnostic file path"`
	Content string `json:"content" doc:"YAML document content"`
}

type planYAMLRequest struct {
	YAML  string            `json:"yaml,omitempty" doc:"Bundle or single-entity YAML document"`
	Files []yamlFileRequest `json:"files,omitempty" doc:"Multiple YAML files merged in order"`
}

type planYAMLInput struct{ Body planYAMLRequest }

type applyYAMLRequest struct {
	YAML             string            `json:"yaml,omitempty" doc:"Bundle or single-entity YAML document"`
	Files            []yamlFileRequest `json:"files,omitempty" doc:"Multiple YAML files merged in order"`
	ConfirmRepoNames []string          `json:"confirm_repo_names,omitempty" doc:"Repository names explicitly confirmed for init in non-empty directories"`
	ConfirmRepoName  string            `json:"confirm_repo_name,omitempty" doc:"Single repository name confirmation alias"`
}

type applyYAMLInput struct{ Body applyYAMLRequest }

type yamlPlanEntity struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type yamlPlanWarning struct {
	Kind                 string `json:"kind"`
	Entity               string `json:"entity"`
	Name                 string `json:"name"`
	Message              string `json:"message"`
	RequiresConfirmation bool   `json:"requires_confirmation"`
}

type yamlPlanResponse struct {
	Creates                   []yamlPlanEntity  `json:"creates"`
	Updates                   []yamlPlanEntity  `json:"updates"`
	Warnings                  []yamlPlanWarning `json:"warnings"`
	RequiresConfirmation      bool              `json:"requires_confirmation"`
	RequiresConfirmationRepos []string          `json:"requires_confirmation_repos"`
}

type yamlPlanOutput struct{ Body yamlPlanResponse }

type yamlApplyResponse struct {
	Created  []yamlPlanEntity  `json:"created"`
	Updated  []yamlPlanEntity  `json:"updated"`
	Warnings []yamlPlanWarning `json:"warnings"`
}

type yamlApplyOutput struct{ Body yamlApplyResponse }

func (s *Server) registerYAMLOperations(api huma.API) {
	// Entity YAML operations are registered from yaml_entities.go via this
	// shared method so the whole declarative API stays grouped in one contract.
	s.registerEntityYAMLOperations(api)
	huma.Register(api, huma.Operation{
		OperationID:  "planDeclarativeYAML",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/yaml/plan",
		Summary:      "Validate, probe and dry-run a declarative Bundle without mutating state",
		Tags:         []string{"yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.planDeclarativeYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "applyDeclarativeYAML",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/yaml/apply",
		Summary:      "Validate and apply a declarative Bundle in dependency order",
		Tags:         []string{"yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.applyDeclarativeYAML)
}

func parseBundleRequest(ctx context.Context, s *Server, raw string, files []yamlFileRequest) (*declarative.Bundle, error) {
	sources := make([]declarative.YAMLSource, 0, len(files)+1)
	if strings.TrimSpace(raw) != "" {
		sources = append(sources, declarative.YAMLSource{Path: "<request>", Content: []byte(raw)})
	}
	for i, file := range files {
		path := strings.TrimSpace(file.Path)
		if path == "" {
			path = fmt.Sprintf("<file:%d>", i)
		}
		sources = append(sources, declarative.YAMLSource{Path: path, Content: []byte(file.Content)})
	}
	if len(sources) == 0 {
		return nil, huma.Error400BadRequest("yaml or files must not be empty")
	}
	lookup := s.declarativeLookup(ctx)
	bundle, err := declarative.ParseFilesWithOptions(sources, declarative.ValidationOptions{Lookup: lookup})
	if err != nil {
		return nil, huma.Error400BadRequest("invalid declarative YAML: " + err.Error())
	}
	return bundle, nil
}

// bundlePreflightResolver resolves names in the bundle to placeholder ids so
// jobs referencing entities created in the same apply compile during preflight.
type bundlePreflightResolver struct {
	ctx     context.Context
	store   *store.Store
	repos   map[string]string
	backups map[string]string
	hooks   map[string]string
}

func newBundlePreflightResolver(ctx context.Context, st *store.Store, bundle *declarative.Bundle) *bundlePreflightResolver {
	r := &bundlePreflightResolver{
		ctx: ctx, store: st,
		repos:   make(map[string]string, len(bundle.Repositories)),
		backups: make(map[string]string, len(bundle.Backups)),
		hooks:   make(map[string]string, len(bundle.Hooks)),
	}
	for _, spec := range bundle.Repositories {
		r.repos[spec.Name] = "pending-repo:" + spec.Name
	}
	for _, spec := range bundle.Backups {
		r.backups[spec.Name] = "pending-backup:" + spec.Name
	}
	for _, spec := range bundle.Hooks {
		r.hooks[spec.Name] = "pending-hook:" + spec.Name
	}
	return r
}

func (r *bundlePreflightResolver) ResolveBackupByName(ctx context.Context, name string) (string, error) {
	if id, ok := r.backups[name]; ok {
		return id, nil
	}
	backup, err := r.store.GetBackupByName(ctx, name)
	if err != nil {
		return "", err
	}
	return backup.ID, nil
}

func (r *bundlePreflightResolver) ResolveHookByName(ctx context.Context, name string) (string, error) {
	if id, ok := r.hooks[name]; ok {
		return id, nil
	}
	hook, err := r.store.GetHookByName(ctx, name)
	if err != nil {
		return "", err
	}
	return hook.ID, nil
}

func (r *bundlePreflightResolver) ResolveBackupNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-backup:") {
		return strings.TrimPrefix(id, "pending-backup:"), nil
	}
	backup, err := r.store.GetBackup(ctx, id)
	if err != nil {
		return "", err
	}
	return backup.Name, nil
}

func (r *bundlePreflightResolver) ResolveHookNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-hook:") {
		return strings.TrimPrefix(id, "pending-hook:"), nil
	}
	hook, err := r.store.GetHook(ctx, id)
	if err != nil {
		return "", err
	}
	return hook.Name, nil
}

func (r *bundlePreflightResolver) ResolveRepoByName(ctx context.Context, name string) (string, error) {
	if id, ok := r.repos[name]; ok {
		return id, nil
	}
	repo, err := r.store.GetRepositoryByName(ctx, name)
	if err != nil {
		return "", err
	}
	return repo.ID, nil
}

func (r *bundlePreflightResolver) ResolveRepoNameByID(ctx context.Context, id string) (string, error) {
	if strings.HasPrefix(id, "pending-repo:") {
		return strings.TrimPrefix(id, "pending-repo:"), nil
	}
	repo, err := r.store.GetRepository(ctx, id)
	if err != nil {
		return "", err
	}
	return repo.Name, nil
}

var _ job.Resolver = (*bundlePreflightResolver)(nil)
var _ job.ReverseResolver = (*bundlePreflightResolver)(nil)

func (s *Server) preflightCompileJobs(ctx context.Context, bundle *declarative.Bundle) error {
	if len(bundle.Jobs) == 0 {
		return nil
	}
	resolver := newBundlePreflightResolver(ctx, s.store, bundle)
	for i := range bundle.Jobs {
		spec := bundle.Jobs[i]
		compiled, err := job.CompileJobYAML(ctx, &spec.JobYAML, resolver)
		if err != nil {
			return huma.Error400BadRequest("invalid job YAML for " + spec.Name + ": " + err.Error())
		}
		for _, step := range compiled.Steps {
			if id, ok := step.Params["backup_id"].(string); ok && strings.TrimSpace(id) != "" {
				if _, err := resolver.ResolveBackupNameByID(ctx, strings.TrimSpace(id)); err != nil {
					return huma.Error400BadRequest("invalid job YAML for " + spec.Name + ": step " + step.ID + " references unknown backup_id: " + err.Error())
				}
			}
			if id, ok := step.Params["repo_id"].(string); ok && strings.TrimSpace(id) != "" {
				if _, err := resolver.ResolveRepoNameByID(ctx, strings.TrimSpace(id)); err != nil {
					return huma.Error400BadRequest("invalid job YAML for " + spec.Name + ": step " + step.ID + " references unknown repo_id: " + err.Error())
				}
			}
		}
	}
	return nil
}

func (s *Server) resolveActiveAgentByName(ctx context.Context, name, owner string) (*store.Agent, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, nil
	}
	agent, err := s.store.GetAgentByName(ctx, trimmed)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error400BadRequest(owner + " references unknown agent " + strconv.Quote(trimmed))
		}
		return nil, apiError(err)
	}
	if agent.Revoked() {
		return nil, huma.Error400BadRequest(owner + " references revoked agent " + strconv.Quote(trimmed))
	}
	return agent, nil
}

func (s *Server) resolveActiveAgentByID(ctx context.Context, agentID, owner string) (*store.Agent, error) {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return nil, nil
	}
	agent, err := s.store.GetAgentByID(ctx, trimmed)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error400BadRequest(owner + " references unknown agent " + strconv.Quote(trimmed))
		}
		return nil, apiError(err)
	}
	if agent.Revoked() {
		return nil, huma.Error400BadRequest(owner + " references revoked agent " + strconv.Quote(agent.Name))
	}
	return agent, nil
}

func (s *Server) backupGrantWarning(ctx context.Context, backupName, repoName, agentID, repoID string) (*yamlPlanWarning, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil, nil
	}
	if strings.TrimSpace(repoID) != "" {
		if _, err := s.store.GetGrant(ctx, agentID, repoID); err == nil {
			return nil, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
	}
	agentName := agentID
	if agent, err := s.store.GetAgentByID(ctx, agentID); err == nil && strings.TrimSpace(agent.Name) != "" {
		agentName = agent.Name
	}
	return &yamlPlanWarning{
		Kind:                 "agent_repo_grant_missing",
		Entity:               string(declarative.EntityBackups),
		Name:                 backupName,
		Message:              fmt.Sprintf("agent %q is not authorized for repository %q; grant append_only access before running", agentName, repoName),
		RequiresConfirmation: false,
	}, nil
}

func (s *Server) validateBundleForPlanApply(ctx context.Context, bundle *declarative.Bundle) error {
	repoSpecs := make(map[string]declarative.RepositorySpec, len(bundle.Repositories))
	for _, spec := range bundle.Repositories {
		repoType, location, err := s.validateDeclarativeRepository(spec)
		if err != nil {
			return err
		}
		spec.Type = string(repoType)
		spec.Location = location
		repoSpecs[spec.Name] = spec
	}
	bundleLocalRepos := make([]string, 0, len(repoSpecs))
	for _, spec := range repoSpecs {
		if store.RepoType(spec.Type) == store.RepoTypeLocal && strings.TrimSpace(spec.Location) != "" {
			bundleLocalRepos = append(bundleLocalRepos, spec.Location)
		}
	}
	sourcePathsByName := make(map[string][]string, len(bundle.Sources))
	sourceAgentByName := make(map[string]string, len(bundle.Sources))
	for _, spec := range bundle.Sources {
		paths, err := validateSourcePaths(spec.Paths)
		if err != nil {
			return huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
		}
		agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "source "+strconv.Quote(spec.Name))
		if err != nil {
			return err
		}
		agentID := ""
		if agent != nil {
			agentID = agent.ID
		} else {
			if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
				return huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
			}
			if err := validateSourceContainment(paths, bundleLocalRepos); err != nil {
				return huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
			}
		}
		if _, err := validateBackupExcludes(spec.Excludes); err != nil {
			return huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
		}
		sourcePathsByName[spec.Name] = paths
		sourceAgentByName[spec.Name] = agentID
	}
	for _, spec := range bundle.Hooks {
		if _, err := hookConfigFromSpec(spec); err != nil {
			return err
		}
	}
	for _, spec := range bundle.Backups {
		explicitAgentID := ""
		if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "backup "+strconv.Quote(spec.Name)); err != nil {
			return err
		} else if agent != nil {
			explicitAgentID = agent.ID
		}
		var (
			sourceAgentID  string
			backupPaths    []string
			backupExcludes []string
		)
		backupExcludes = spec.Excludes
		if name := strings.TrimSpace(spec.SourceName); name != "" {
			if paths, ok := sourcePathsByName[name]; ok {
				backupPaths = paths
				sourceAgentID = sourceAgentByName[name]
			} else if source, err := s.store.GetSourceByName(ctx, name); err == nil {
				sourceAgentID = strings.TrimSpace(source.AgentID)
				if _, err := s.resolveActiveAgentByID(ctx, sourceAgentID, "backup "+strconv.Quote(spec.Name)+" source "+strconv.Quote(source.Name)); err != nil {
					return err
				}
				backupPaths = source.Paths
			} else if !errors.Is(err, store.ErrNotFound) {
				return apiError(err)
			}
		} else {
			backupPaths = spec.Paths
		}
		// Validate source-inherited vs explicit backup agent conflicts for BOTH
		// plan and apply before any repository/source/hook mutations occur.
		effectiveAgentID, err := resolveBackupAgentID(sourceAgentID, explicitAgentID)
		if err != nil {
			return err
		}
		// Resolve the target repository from the bundle first, then stored rows.
		var repoType store.RepoType
		var repoLocation string
		if repoSpec, ok := repoSpecs[spec.RepoName]; ok {
			repoType = store.RepoType(repoSpec.Type)
			repoLocation = repoSpec.Location
		} else if repository, err := s.store.GetRepositoryByName(ctx, spec.RepoName); err == nil {
			repoType = repository.Type
			repoLocation = repository.Location
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
		if _, err := validateBackupSpecOptions(spec); err != nil {
			return huma.Error400BadRequest("backup " + spec.Name + ": " + err.Error())
		}
		if effectiveAgentID != "" {
			// Remote backups still validate path syntax before any Stage 1
			// writes; only server-local containment checks are skipped.
			if _, err := validateBackupSourcesMode(backupPaths, true); err != nil {
				return huma.Error400BadRequest("backup " + spec.Name + ": " + err.Error())
			}
			continue
		}
		_ = backupExcludes
		if strings.TrimSpace(spec.SourceName) == "" && len(spec.Paths) > 0 {
			paths, err := validateBackupSourcesMode(spec.Paths, false)
			if err != nil {
				return huma.Error400BadRequest("backup " + spec.Name + ": " + err.Error())
			}
			backupPaths = paths
		}
		protected := protectedDreyPaths(nil, s.dataDir, s.repoDir)
		protected = append(protected, bundleLocalRepos...)
		if repoType == store.RepoTypeLocal && strings.TrimSpace(repoLocation) != "" {
			protected = append(protected, repoLocation)
		}
		if err := validateSourceContainment(backupPaths, protected); err != nil {
			return huma.Error400BadRequest("backup " + spec.Name + ": " + err.Error())
		}
	}
	return s.preflightCompileJobs(ctx, bundle)
}

func (s *Server) planDeclarativeYAML(ctx context.Context, in *planYAMLInput) (*yamlPlanOutput, error) {
	bundle, err := parseBundleRequest(ctx, s, in.Body.YAML, in.Body.Files)
	if err != nil {
		return nil, err
	}
	if err := s.validateBundleForPlanApply(ctx, bundle); err != nil {
		return nil, err
	}

	plan := yamlPlanResponse{
		Creates:                   []yamlPlanEntity{},
		Updates:                   []yamlPlanEntity{},
		Warnings:                  []yamlPlanWarning{},
		RequiresConfirmationRepos: []string{},
	}
	addEntity := func(kind, name string, exists bool) {
		entry := yamlPlanEntity{Kind: kind, Name: name}
		if exists {
			plan.Updates = append(plan.Updates, entry)
		} else {
			plan.Creates = append(plan.Creates, entry)
		}
	}

	for _, spec := range bundle.Repositories {
		existing, err := existingRepositoryByName(ctx, s.store, spec.Name)
		if err != nil {
			return nil, apiError(err)
		}
		onboarding, err := s.probeRepositoryOnboarding(ctx, spec, existing, "", nil, false, true, false)
		if err != nil {
			return nil, err
		}
		if onboarding.warning != "" {
			message := onboarding.warning
			if onboarding.requiresName {
				message += "; confirmation required: confirm_repo_name must match repository name " + spec.Name
			}
			plan.Warnings = append(plan.Warnings, yamlPlanWarning{
				Kind:                 "non_empty_directory",
				Entity:               string(declarative.EntityRepositories),
				Name:                 spec.Name,
				Message:              message,
				RequiresConfirmation: onboarding.requiresName,
			})
		}
		if onboarding.requiresName {
			plan.RequiresConfirmationRepos = append(plan.RequiresConfirmationRepos, spec.Name)
		}
		addEntity(string(declarative.EntityRepositories), spec.Name, existing != nil)
	}
	bundleSourceAgentByName := make(map[string]string, len(bundle.Sources))
	for _, spec := range bundle.Sources {
		existing, err := s.store.GetSourceByName(ctx, spec.Name)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		_ = existing
		agentID := ""
		if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "source "+strconv.Quote(spec.Name)); err != nil {
			return nil, err
		} else if agent != nil {
			agentID = agent.ID
		}
		bundleSourceAgentByName[spec.Name] = agentID
		addEntity(string(declarative.EntitySources), spec.Name, exists)
	}
	for _, spec := range bundle.Hooks {
		existing, err := s.store.GetHookByName(ctx, spec.Name)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		_ = existing
		addEntity(string(declarative.EntityHooks), spec.Name, exists)
	}
	for _, spec := range bundle.Backups {
		_, err := s.store.GetBackupByName(ctx, spec.Name)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		explicitAgentID := ""
		if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "backup "+strconv.Quote(spec.Name)); err != nil {
			return nil, err
		} else if agent != nil {
			explicitAgentID = agent.ID
		}
		sourceAgentID := ""
		if name := strings.TrimSpace(spec.SourceName); name != "" {
			if plannedAgentID, ok := bundleSourceAgentByName[name]; ok {
				sourceAgentID = plannedAgentID
			} else if source, err := s.store.GetSourceByName(ctx, name); err == nil {
				sourceAgentID = strings.TrimSpace(source.AgentID)
				if _, err := s.resolveActiveAgentByID(ctx, sourceAgentID, "backup "+strconv.Quote(spec.Name)+" source "+strconv.Quote(source.Name)); err != nil {
					return nil, err
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, apiError(err)
			}
		}
		effectiveAgentID, err := resolveBackupAgentID(sourceAgentID, explicitAgentID)
		if err != nil {
			return nil, err
		}
		if effectiveAgentID != "" {
			repoID := ""
			if repo, err := s.store.GetRepositoryByName(ctx, spec.RepoName); err == nil {
				repoID = repo.ID
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, apiError(err)
			}
			if warning, err := s.backupGrantWarning(ctx, spec.Name, spec.RepoName, effectiveAgentID, repoID); err != nil {
				return nil, err
			} else if warning != nil {
				plan.Warnings = append(plan.Warnings, *warning)
			}
		}
		addEntity(string(declarative.EntityBackups), spec.Name, exists)
	}
	for _, spec := range bundle.Jobs {
		_, err := s.store.GetJobByName(ctx, spec.Name)
		exists := err == nil
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		addEntity(string(declarative.EntityJobs), spec.Name, exists)
	}
	plan.RequiresConfirmation = len(plan.RequiresConfirmationRepos) > 0
	return &yamlPlanOutput{Body: plan}, nil
}

func (s *Server) checkBundleGitLocks(ctx context.Context, bundle *declarative.Bundle) error {
	for _, spec := range bundle.Repositories {
		if existing, err := s.store.GetRepositoryByName(ctx, spec.Name); err == nil {
			if err := rejectGitManaged("repository", existing.Name, existing.ManagedBy); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
	}
	for _, spec := range bundle.Sources {
		if existing, err := s.store.GetSourceByName(ctx, spec.Name); err == nil {
			if err := rejectGitManaged("source", existing.Name, existing.ManagedBy); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
	}
	for _, spec := range bundle.Hooks {
		if existing, err := s.store.GetHookByName(ctx, spec.Name); err == nil {
			if err := rejectGitManaged("hook", existing.Name, existing.ManagedBy); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
	}
	for _, spec := range bundle.Backups {
		if existing, err := s.store.GetBackupByName(ctx, spec.Name); err == nil {
			if err := rejectGitManaged("backup", existing.Name, existing.ManagedBy); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
	}
	for _, spec := range bundle.Jobs {
		if existing, err := s.store.GetJobByName(ctx, spec.Name); err == nil {
			if err := rejectGitManaged("job", existing.Name, existing.ManagedBy); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return apiError(err)
		}
	}
	return nil
}

func (s *Server) applyDeclarativeYAML(ctx context.Context, in *applyYAMLInput) (*yamlApplyOutput, error) {
	bundle, err := parseBundleRequest(ctx, s, in.Body.YAML, in.Body.Files)
	if err != nil {
		return nil, err
	}
	if s.gitopsOnly && (len(bundle.Repositories) > 0 || len(bundle.Sources) > 0 || len(bundle.Backups) > 0 || len(bundle.Jobs) > 0) {
		return nil, gitopsOnlyError("declarative resources")
	}
	if err := s.validateBundleForPlanApply(ctx, bundle); err != nil {
		return nil, err
	}
	if err := s.checkBundleGitLocks(ctx, bundle); err != nil {
		return nil, err
	}

	// Full read-only preflight: resolve every repository branch, verify every
	// attach password and reject any unconfirmed non-empty directory BEFORE the
	// first database or restic mutation.
	type plannedRepo struct {
		onboarding *repositoryOnboarding
		exists     bool
	}
	orderedRepoSpecs, err := declarative.SortRepositoriesByChunkerDeps(bundle.Repositories)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	plannedRepos := make([]plannedRepo, 0, len(orderedRepoSpecs))
	for _, spec := range orderedRepoSpecs {
		existing, err := existingRepositoryByName(ctx, s.store, spec.Name)
		if err != nil {
			return nil, apiError(err)
		}
		onboarding, err := s.probeRepositoryOnboarding(ctx, spec, existing, in.Body.ConfirmRepoName, in.Body.ConfirmRepoNames, true, true, true)
		if err != nil {
			return nil, err
		}
		plannedRepos = append(plannedRepos, plannedRepo{onboarding: onboarding, exists: existing != nil})
	}

	result := yamlApplyResponse{
		Created:  []yamlPlanEntity{},
		Updated:  []yamlPlanEntity{},
		Warnings: []yamlPlanWarning{},
	}
	record := func(kind, name string, exists bool) {
		entry := yamlPlanEntity{Kind: kind, Name: name}
		if exists {
			result.Updated = append(result.Updated, entry)
		} else {
			result.Created = append(result.Created, entry)
		}
	}

	// Stage 1a: repositories.
	for _, planned := range plannedRepos {
		onboarding := planned.onboarding
		if onboarding.action == "init" {
			initOpts, extraSecrets, err := s.resolveInitOptions(ctx, onboarding.spec.Name, onboarding.spec.CopyChunkerParamsFrom)
			if err != nil {
				return nil, err
			}
			secrets := append([][]byte{[]byte(onboarding.password), []byte(onboarding.restAuth.password)}, extraSecrets...)
			if _, err := s.restic.Init(ctx, onboarding.resticTarget(), initOpts); err != nil {
				return nil, apiResticError(err, secrets...)
			}
		}
		if _, err := s.materializeRepository(ctx, onboarding); err != nil {
			return nil, err
		}
		if onboarding.warning != "" {
			result.Warnings = append(result.Warnings, yamlPlanWarning{
				Kind:    "non_empty_directory",
				Entity:  string(declarative.EntityRepositories),
				Name:    onboarding.spec.Name,
				Message: onboarding.warning,
			})
		}
		record(string(declarative.EntityRepositories), onboarding.spec.Name, planned.exists)
	}

	// Stage 1b: sources.
	for _, spec := range bundle.Sources {
		paths, err := validateSourcePaths(spec.Paths)
		if err != nil {
			return nil, huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
		}
		excludes, err := validateBackupExcludes(spec.Excludes)
		if err != nil {
			return nil, huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
		}
		agentID := ""
		if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "source "+strconv.Quote(spec.Name)); err != nil {
			return nil, err
		} else if agent != nil {
			agentID = agent.ID
		}
		existing, err := s.store.GetSourceByName(ctx, spec.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		if agentID == "" {
			if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
				return nil, huma.Error400BadRequest("source " + spec.Name + ": " + err.Error())
			}
		}
		if errors.Is(err, store.ErrNotFound) {
			if _, err := s.store.CreateSource(ctx, store.CreateSourceParams{
				Name: spec.Name, Paths: paths, Excludes: excludes, AgentID: agentID,
			}); err != nil {
				return nil, apiError(err)
			}
			record(string(declarative.EntitySources), spec.Name, false)
			continue
		}
		name := spec.Name
		if _, err := s.store.UpdateSource(ctx, existing.ID, store.UpdateSourceParams{
			Name: &name, Paths: &paths, Excludes: &excludes, AgentID: &agentID,
		}); err != nil {
			return nil, apiError(err)
		}
		record(string(declarative.EntitySources), spec.Name, true)
	}

	// Stage 1c: hooks.
	for _, spec := range bundle.Hooks {
		cfg, err := hookConfigFromSpec(spec)
		if err != nil {
			return nil, err
		}
		var secret []byte
		hasSecret := spec.HTTP.Secret != ""
		if hasSecret {
			resolved, err := declarative.ResolveSecret(ctx, spec.HTTP.Secret, nil)
			if err != nil {
				return nil, huma.Error400BadRequest("invalid hook secret: " + err.Error())
			}
			secret = []byte(resolved)
		}
		existing, err := s.store.GetHookByName(ctx, spec.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		if errors.Is(err, store.ErrNotFound) {
			if _, err := s.store.CreateHook(ctx, store.CreateHookParams{
				Name: spec.Name, Type: store.HookTypeHTTP, Config: cfg, Secret: secret, Enabled: spec.Enabled,
			}); err != nil {
				return nil, apiError(err)
			}
			record(string(declarative.EntityHooks), spec.Name, false)
			continue
		}
		name := spec.Name
		enabled := spec.Enabled
		hookType := store.HookTypeHTTP
		params := store.UpdateHookParams{Name: &name, Type: &hookType, Config: &cfg, Enabled: &enabled}
		if hasSecret {
			params.Secret = secret
		}
		if _, err := s.store.UpdateHook(ctx, existing.ID, params); err != nil {
			return nil, apiError(err)
		}
		record(string(declarative.EntityHooks), spec.Name, true)
	}

	// Stage 2: backups.
	for _, spec := range bundle.Backups {
		params, err := s.backupParamsFromSpec(ctx, spec)
		if err != nil {
			return nil, err
		}
		backupSchedule := schedulePointerFromOn(spec.On)
		explicitOverlap := ""
		if spec.On != nil {
			explicitOverlap = spec.On.Overlap
		}
		existing, err := s.store.GetBackupByName(ctx, spec.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		if errors.Is(err, store.ErrNotFound) {
			if err := s.applyDefaultOverlapPolicy(ctx, backupSchedule, explicitOverlap); err != nil {
				return nil, err
			}
			if _, err := s.store.CreateBackup(ctx, store.CreateBackupParams{
				Name: spec.Name, RepoID: params.repoID, SourceID: params.sourceID,
				AgentID: params.agentID, Sources: params.sources,
				Excludes: params.excludes, IExcludes: params.iexcludes,
				ExcludeFiles: params.excludeFiles, ExcludeCaches: params.excludeCaches,
				ExcludeIfPresent: params.excludeIfPresent, ExcludeLargerThan: params.excludeLargerThan,
				OneFileSystem: params.oneFileSystem, Host: params.host,
				Compression: params.compression, SkipIfUnchanged: params.skipIfUnchanged,
				LimitUpload: params.limitUpload, LimitDownload: params.limitDownload,
				ReadConcurrency: params.readConcurrency,
				Tags:            spec.Tags,
				Retention:       retentionMap(spec.Retention), Schedule: backupSchedule,
			}); err != nil {
				return nil, apiError(err)
			}
			if warning, err := s.backupGrantWarning(ctx, spec.Name, spec.RepoName, params.agentID, params.repoID); err != nil {
				return nil, err
			} else if warning != nil {
				result.Warnings = append(result.Warnings, *warning)
			}
			record(string(declarative.EntityBackups), spec.Name, false)
			continue
		}
		if err := s.applyDefaultOverlapPolicyOnUpdate(ctx, backupSchedule, explicitOverlap, &existing.Schedule); err != nil {
			return nil, err
		}
		name := spec.Name
		tags := append([]string{}, spec.Tags...)
		retention := retentionMap(spec.Retention)
		if _, err := s.store.UpdateBackup(ctx, existing.ID, store.UpdateBackupParams{
			Name: &name, RepoID: &params.repoID, SourceID: &params.sourceID,
			AgentID: &params.agentID, Sources: &params.sources,
			Excludes: &params.excludes, IExcludes: &params.iexcludes,
			ExcludeFiles: &params.excludeFiles, ExcludeCaches: &params.excludeCaches,
			ExcludeIfPresent: &params.excludeIfPresent, ExcludeLargerThan: &params.excludeLargerThan,
			OneFileSystem: &params.oneFileSystem, Host: &params.host,
			Compression: &params.compression, SkipIfUnchanged: &params.skipIfUnchanged,
			LimitUpload: &params.limitUpload, LimitDownload: &params.limitDownload,
			ReadConcurrency: &params.readConcurrency,
			Tags:            &tags,
			Retention:       &retention, Schedule: backupSchedule,
		}); err != nil {
			return nil, apiError(err)
		}
		if warning, err := s.backupGrantWarning(ctx, spec.Name, spec.RepoName, params.agentID, params.repoID); err != nil {
			return nil, err
		} else if warning != nil {
			result.Warnings = append(result.Warnings, *warning)
		}
		record(string(declarative.EntityBackups), spec.Name, true)
	}

	// Stage 3: jobs.
	for _, spec := range bundle.Jobs {
		compiled, err := job.CompileJobYAML(ctx, &spec.JobYAML, storeJobResolver{store: s.store})
		if err != nil {
			return nil, huma.Error400BadRequest("invalid job YAML for " + spec.Name + ": " + err.Error())
		}
		schedule := scheduleFromJobOn(compiled.On)
		if schedule == nil {
			schedule = &store.Schedule{Enabled: false}
		}
		existing, err := s.store.GetJobByName(ctx, spec.Name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, apiError(err)
		}
		if errors.Is(err, store.ErrNotFound) {
			if _, err := s.store.CreateJob(ctx, store.CreateJobParams{
				Name: spec.Name, Mode: store.JobModeGraph,
				Definition: compiled.DefinitionMap(), Hooks: compiled.HooksMap(), Schedule: schedule,
			}); err != nil {
				return nil, apiError(err)
			}
			record(string(declarative.EntityJobs), spec.Name, false)
			continue
		}
		name := spec.Name
		mode := store.JobModeGraph
		definition := compiled.DefinitionMap()
		hooksMap := compiled.HooksMap()
		if _, err := s.store.UpdateJob(ctx, existing.ID, store.UpdateJobParams{
			Name: &name, Mode: &mode, Definition: &definition, Hooks: &hooksMap, Schedule: schedule,
		}); err != nil {
			return nil, apiError(err)
		}
		record(string(declarative.EntityJobs), spec.Name, true)
	}

	if len(bundle.Backups) > 0 || len(bundle.Jobs) > 0 {
		s.notifyScheduleReload(ctx)
	}
	return &yamlApplyOutput{Body: result}, nil
}
