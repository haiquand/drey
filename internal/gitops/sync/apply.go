package sync

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

type applyRunner struct {
	engine        *Engine
	computed      *computedPlan
	plan          *SyncPlan
	confirmRepos  []string
	allowNonEmpty bool
	redactor      *redactor

	result              *ApplyResult
	scheduleChanged     bool
	repoChanged         []repoChange
	repoChangedSet      map[string]struct{}
	clearedSourceAgents map[string]bool
}

type repoChange struct {
	name string
	id   string
}

func (r *applyRunner) run(ctx context.Context) (*ApplyResult, error) {
	r.result = &ApplyResult{Plan: r.plan}
	r.repoChangedSet = make(map[string]struct{})
	defer r.flushCallbacks(context.WithoutCancel(ctx))

	// Forward topological order: repositories (sorted by copy_chunker_params_from)
	// -> sources -> hooks -> backups -> jobs.
	repoSpecsToApply := make([]declarative.RepositorySpec, 0)
	for _, item := range r.plan.Items {
		if item.EntityType != string(declarative.EntityRepositories) || !isUpsertAction(item.Action) {
			continue
		}
		spec, ok := r.findRepositorySpec(item.Name)
		if !ok {
			continue
		}
		repoSpecsToApply = append(repoSpecsToApply, spec)
	}
	orderedRepos, err := declarative.SortRepositoriesByChunkerDeps(repoSpecsToApply)
	if err != nil {
		return r.result, err
	}
	for _, spec := range orderedRepos {
		if err := r.applyRepository(ctx, spec); err != nil {
			return r.result, err
		}
	}
	for _, item := range r.plan.Items {
		if item.EntityType != string(declarative.EntitySources) || !isUpsertAction(item.Action) {
			continue
		}
		spec, ok := r.findSourceSpec(item.Name)
		if !ok {
			continue
		}
		if err := r.applySource(ctx, spec); err != nil {
			return r.result, err
		}
	}
	for _, item := range r.plan.Items {
		if item.EntityType != string(declarative.EntityHooks) || !isUpsertAction(item.Action) {
			continue
		}
		spec, ok := r.findHookSpec(item.Name)
		if !ok {
			continue
		}
		if err := r.applyHook(ctx, spec); err != nil {
			return r.result, err
		}
	}
	appliedBackups := make(map[string]bool)
	for _, item := range r.plan.Items {
		if item.EntityType != string(declarative.EntityBackups) || (item.Action != ActionCreate && item.Action != ActionUpdate) {
			continue
		}
		spec, ok := r.findBackupSpec(item.Name)
		if !ok {
			continue
		}
		if err := r.applyBackup(ctx, spec); err != nil {
			return r.result, err
		}
		appliedBackups[spec.Name] = true
	}
	if len(r.clearedSourceAgents) > 0 {
		for _, spec := range r.computed.bundle.Backups {
			if appliedBackups[spec.Name] || strings.TrimSpace(spec.AgentName) == "" {
				continue
			}
			if !r.clearedSourceAgents[strings.TrimSpace(spec.SourceName)] {
				continue
			}
			// Reconcile the legacy explicit backup agent_name after
			// store.UpdateSource cleared backups.agent_id in the source stage.
			// Do not count this compensation restore in ApplyResult/audit so
			// counts remain identical to the computed SyncPlan.
			if err := r.applyBackupWithOptions(ctx, spec, false); err != nil {
				return r.result, err
			}
			appliedBackups[spec.Name] = true
		}
	}
	for _, item := range r.plan.Items {
		if item.EntityType != string(declarative.EntityJobs) || !isUpsertAction(item.Action) {
			continue
		}
		spec, ok := r.findJobSpec(item.Name)
		if !ok {
			continue
		}
		if err := r.applyJob(ctx, spec); err != nil {
			return r.result, err
		}
	}

	// Reverse topological order: jobs -> backups -> hooks -> sources -> repositories.
	for _, entityType := range []string{
		string(declarative.EntityJobs),
		string(declarative.EntityBackups),
		string(declarative.EntityHooks),
		string(declarative.EntitySources),
		string(declarative.EntityRepositories),
	} {
		for _, item := range r.plan.Items {
			if item.EntityType != entityType || item.Action != ActionDelete {
				continue
			}
			if err := r.deleteItem(ctx, item); err != nil {
				return r.result, err
			}
		}
	}
	return r.result, nil
}

func isUpsertAction(action PlanAction) bool {
	return action == ActionCreate || action == ActionUpdate || action == ActionWarning
}

func (r *applyRunner) flushCallbacks(ctx context.Context) {
	if r.engine.onRepoChanged != nil {
		seen := make(map[string]struct{}, len(r.repoChanged))
		for _, change := range r.repoChanged {
			key := change.name + "\x00" + change.id
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			r.engine.onRepoChanged(ctx, change.name, change.id)
		}
	}
	if r.scheduleChanged && r.engine.onScheduleChanged != nil {
		r.engine.onScheduleChanged(ctx)
	}
}

func (r *applyRunner) markRepoChanged(name, id string) {
	if r.repoChangedSet == nil {
		r.repoChangedSet = make(map[string]struct{})
	}
	key := name + "\x00" + id
	if _, ok := r.repoChangedSet[key]; ok {
		return
	}
	r.repoChangedSet[key] = struct{}{}
	r.repoChanged = append(r.repoChanged, repoChange{name: name, id: id})
}

func (r *applyRunner) findRepositorySpec(name string) (declarative.RepositorySpec, bool) {
	for _, spec := range r.computed.bundle.Repositories {
		if spec.Name == name {
			return spec, true
		}
	}
	return declarative.RepositorySpec{}, false
}

func (r *applyRunner) findSourceSpec(name string) (declarative.SourceSpec, bool) {
	for _, spec := range r.computed.bundle.Sources {
		if spec.Name == name {
			return spec, true
		}
	}
	return declarative.SourceSpec{}, false
}

func (r *applyRunner) findHookSpec(name string) (declarative.HookSpec, bool) {
	for _, spec := range r.computed.bundle.Hooks {
		if spec.Name == name {
			return spec, true
		}
	}
	return declarative.HookSpec{}, false
}

func (r *applyRunner) findBackupSpec(name string) (declarative.BackupSpec, bool) {
	for _, spec := range r.computed.bundle.Backups {
		if spec.Name == name {
			return spec, true
		}
	}
	return declarative.BackupSpec{}, false
}

func (r *applyRunner) findJobSpec(name string) (declarative.JobSpec, bool) {
	for _, spec := range r.computed.bundle.Jobs {
		if spec.Name == name {
			return spec, true
		}
	}
	return declarative.JobSpec{}, false
}

func (r *applyRunner) applyRepository(ctx context.Context, spec declarative.RepositorySpec) error {
	own := r.computed.own()
	existing, err := existingRepository(ctx, r.engine.store, spec.Name)
	if err != nil {
		return err
	}
	if existing != nil && existing.ManagedBy != own {
		return fmt.Errorf("%w: repository %q is managed by %q", ErrManagedByConflict, spec.Name, existing.ManagedBy)
	}
	repoType := store.RepoType(spec.Type)
	location := spec.Location
	if existing != nil && existing.Type == store.RepoTypeLocal &&
		normalizeLocalRepositoryLocation(existing.Location) != normalizeLocalRepositoryLocation(location) {
		return fmt.Errorf("%w: repository %q local repository location cannot be changed", ErrValidation, spec.Name)
	}
	restAuth, err := resolveRepositoryRestAuth(ctx, r.engine.store, r.computed.resolver, r.redactor, spec, repoType, existing)
	if err != nil {
		return err
	}

	password := ""
	if spec.Password != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.Password, r.computed.resolver)
		if err != nil {
			return fmt.Errorf("repository %q password: %w", spec.Name, err)
		}
		r.redactor.add(resolved)
		if strings.TrimSpace(resolved) == "" {
			return fmt.Errorf("%w: repository %q password must not be empty", ErrValidation, spec.Name)
		}
		password = resolved
	} else if existing != nil {
		decrypted, err := r.engine.store.DecryptRepositoryPassword(existing)
		if err != nil {
			return fmt.Errorf("decrypt repository %q password: %w", spec.Name, err)
		}
		password = string(decrypted)
	} else {
		return fmt.Errorf("%w: repository %q password is required for a new repository", ErrValidation, spec.Name)
	}
	r.redactor.add(password)
	if restAuth.Enabled {
		r.redactor.add(restAuth.Password)
	}

	onboardingAction := "init"
	if repoType == store.RepoTypeLocal {
		confirmName := ""
		if containsRepoConfirm(r.confirmRepos, spec.Name) {
			confirmName = spec.Name
		}
		onboarding, err := core.PlanLocalRepositoryOnboarding(location, r.allowNonEmpty, confirmName, spec.Name)
		if err != nil {
			return fmt.Errorf("%w: cannot inspect repository %q location", ErrValidation, spec.Name)
		}
		switch onboarding.Action {
		case core.RepositoryOnboardingInit:
			onboardingAction = "init"
		case core.RepositoryOnboardingAttach:
			onboardingAction = "attach"
		case core.RepositoryOnboardingConfirm:
			return fmt.Errorf("%w: confirm_repo_names must include repository %q", ErrRepoConfirmationRequired, spec.Name)
		case core.RepositoryOnboardingBlocked:
			if onboarding.Info.State == core.RepositoryPathNonEmptyDir && !r.allowNonEmpty {
				return fmt.Errorf("%w: %s", ErrNonEmptyDirDisallowed, core.NonEmptyDirectoryWarning)
			}
			return fmt.Errorf("%w: %s", ErrValidation, onboarding.Message)
		default:
			return fmt.Errorf("%w: repository %q location is not safe for onboarding", ErrValidation, spec.Name)
		}
	}

	repoArg := core.Repository{Location: location, Password: password, Env: restAuth.env()}
	if onboardingAction == "init" {
		var initOpts core.InitOptions
		if fromName := strings.TrimSpace(spec.CopyChunkerParamsFrom); fromName != "" {
			srcRepo, err := r.engine.store.GetRepositoryByName(ctx, fromName)
			if err != nil {
				return fmt.Errorf("repository %q copy_chunker_params_from %q: %w", spec.Name, fromName, err)
			}
			srcPass, err := r.engine.store.DecryptRepositoryPassword(srcRepo)
			if err != nil {
				return fmt.Errorf("repository %q copy_chunker_params_from %q: cannot decrypt source password", spec.Name, fromName)
			}
			r.redactor.add(string(srcPass))
			srcArg := core.Repository{Location: srcRepo.Location, Password: string(srcPass)}
			if srcRepo.Type == store.RepoTypeREST && strings.TrimSpace(srcRepo.RestUsername) != "" && len(srcRepo.RestPassword) > 0 {
				srcRestPass, err := r.engine.store.DecryptRepositoryRestPassword(srcRepo)
				if err != nil {
					return fmt.Errorf("repository %q copy_chunker_params_from %q: cannot decrypt source REST credentials", spec.Name, fromName)
				}
				r.redactor.add(string(srcRestPass))
				srcArg.Env = []string{
					"RESTIC_REST_USERNAME=" + srcRepo.RestUsername,
					"RESTIC_REST_PASSWORD=" + string(srcRestPass),
				}
			}
			initOpts.CopyChunkerParamsFrom = &srcArg
		}
		if r.engine.repoInitializerWithOpts != nil {
			if err := r.engine.repoInitializerWithOpts(ctx, repoArg, initOpts); err != nil {
				return fmt.Errorf("initialize repository %q: %w", spec.Name, err)
			}
		} else if r.engine.repoInitializer != nil {
			if initOpts.CopyChunkerParamsFrom != nil {
				return fmt.Errorf("%w: repository %q copy_chunker_params_from is not supported by configured initializer", ErrValidation, spec.Name)
			}
			if err := r.engine.repoInitializer(ctx, repoArg); err != nil {
				return fmt.Errorf("initialize repository %q: %w", spec.Name, err)
			}
		}
	} else if onboardingAction == "attach" {
		if r.engine.repoVerifier != nil {
			if err := r.engine.repoVerifier(ctx, repoArg); err != nil {
				return fmt.Errorf("verify repository %q: %w", spec.Name, err)
			}
		}
	}

	repoID := ""
	if existing == nil {
		origin := store.RepoOriginInit
		if onboardingAction == "attach" {
			origin = store.RepoOriginAttach
		}
		createParams := store.CreateRepositoryParams{
			Name:      spec.Name,
			Type:      repoType,
			Location:  location,
			ManagedBy: own,
			Origin:    origin,
			Password:  []byte(password),
		}
		if restAuth.Enabled {
			createParams.RestUsername = restAuth.Username
			createParams.RestPassword = []byte(restAuth.Password)
		}
		created, err := r.engine.store.CreateRepository(ctx, createParams)
		if err != nil {
			return err
		}
		repoID = created.ID
		r.result.Created++
	} else {
		name := spec.Name
		params := store.UpdateRepositoryParams{
			Name:      &name,
			Location:  &location,
			ManagedBy: &own,
		}
		if spec.Password != "" {
			params.Password = []byte(password)
		}
		if repoType == store.RepoTypeREST {
			if restAuth.Enabled {
				username := restAuth.Username
				params.RestUsername = &username
				if restAuth.PasswordProvided {
					params.RestPassword = []byte(restAuth.Password)
				}
			} else {
				empty := ""
				params.RestUsername = &empty
				params.ClearRestPassword = true
			}
		}
		updated, err := r.engine.store.UpdateRepository(ctx, existing.ID, params)
		if err != nil {
			return err
		}
		repoID = updated.ID
		r.result.Updated++
		if updated.Name != existing.Name {
			r.markRepoChanged(existing.Name, existing.ID)
		}
	}
	r.markRepoChanged(spec.Name, repoID)
	r.result.Applied++
	return nil
}

func (r *applyRunner) applySource(ctx context.Context, spec declarative.SourceSpec) error {
	own := r.computed.own()
	existing, err := r.engine.store.GetSourceByName(ctx, spec.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if errors.Is(err, store.ErrNotFound) {
		existing = nil
	}
	if existing != nil && existing.ManagedBy != own {
		return fmt.Errorf("%w: source %q is managed by %q", ErrManagedByConflict, spec.Name, existing.ManagedBy)
	}
	paths := normalizeStrings(spec.Paths)
	excludes := normalizeStrings(spec.Excludes)
	agentID := ""
	if agent, err := r.engine.resolveActiveAgentByName(ctx, spec.AgentName, fmt.Sprintf("source %q", spec.Name)); err != nil {
		return err
	} else if agent != nil {
		agentID = agent.ID
	}
	if agentID == "" {
		if err := r.engine.validateBundleSourceContainment(ctx, r.computed.bundle, paths); err != nil {
			return fmt.Errorf("source %q: %w", spec.Name, err)
		}
	}
	if existing == nil {
		if _, err := r.engine.store.CreateSource(ctx, store.CreateSourceParams{
			Name:      spec.Name,
			Paths:     paths,
			Excludes:  excludes,
			AgentID:   agentID,
			ManagedBy: own,
		}); err != nil {
			return err
		}
		r.result.Created++
	} else {
		if strings.TrimSpace(existing.AgentID) != "" && agentID == "" {
			if r.clearedSourceAgents == nil {
				r.clearedSourceAgents = make(map[string]bool)
			}
			r.clearedSourceAgents[spec.Name] = true
		}
		name := spec.Name
		if _, err := r.engine.store.UpdateSource(ctx, existing.ID, store.UpdateSourceParams{
			Name:      &name,
			Paths:     &paths,
			Excludes:  &excludes,
			AgentID:   &agentID,
			ManagedBy: &own,
		}); err != nil {
			return err
		}
		r.result.Updated++
	}
	r.result.Applied++
	return nil
}

func (r *applyRunner) applyHook(ctx context.Context, spec declarative.HookSpec) error {
	own := r.computed.own()
	existing, err := r.engine.store.GetHookByName(ctx, spec.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if errors.Is(err, store.ErrNotFound) {
		existing = nil
	}
	if existing != nil && existing.ManagedBy != own {
		return fmt.Errorf("%w: hook %q is managed by %q", ErrManagedByConflict, spec.Name, existing.ManagedBy)
	}
	cfg, err := hookConfigFromSpec(spec)
	if err != nil {
		return err
	}
	var secret []byte
	hasSecret := spec.HTTP.Secret != ""
	if hasSecret {
		resolved, err := declarative.ResolveSecret(ctx, spec.HTTP.Secret, r.computed.resolver)
		if err != nil {
			return fmt.Errorf("hook %q secret: %w", spec.Name, err)
		}
		r.redactor.add(resolved)
		secret = []byte(resolved)
	}
	if existing == nil {
		if _, err := r.engine.store.CreateHook(ctx, store.CreateHookParams{
			Name:      spec.Name,
			Type:      store.HookTypeHTTP,
			Config:    cfg,
			Secret:    secret,
			Enabled:   spec.Enabled,
			ManagedBy: own,
		}); err != nil {
			return err
		}
		r.result.Created++
	} else {
		name := spec.Name
		enabled := spec.Enabled
		hookType := store.HookTypeHTTP
		params := store.UpdateHookParams{
			Name:      &name,
			Type:      &hookType,
			Config:    &cfg,
			Enabled:   &enabled,
			ManagedBy: &own,
		}
		if hasSecret {
			params.Secret = secret
		}
		if _, err := r.engine.store.UpdateHook(ctx, existing.ID, params); err != nil {
			return err
		}
		r.result.Updated++
	}
	r.result.Applied++
	return nil
}

func (r *applyRunner) applyBackup(ctx context.Context, spec declarative.BackupSpec) error {
	return r.applyBackupWithOptions(ctx, spec, true)
}

func (r *applyRunner) applyBackupWithOptions(ctx context.Context, spec declarative.BackupSpec, countInResult bool) error {
	own := r.computed.own()
	existing, err := r.engine.store.GetBackupByName(ctx, spec.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if errors.Is(err, store.ErrNotFound) {
		existing = nil
	}
	if existing != nil && existing.ManagedBy != own {
		return fmt.Errorf("%w: backup %q is managed by %q", ErrManagedByConflict, spec.Name, existing.ManagedBy)
	}
	repository, err := r.engine.store.GetRepositoryByName(ctx, spec.RepoName)
	if err != nil {
		return fmt.Errorf("backup %q references repository %q: %w", spec.Name, spec.RepoName, err)
	}
	var (
		sourceID      string
		sourceAgentID string
		sources       []string
		excludes      []string
	)
	if spec.SourceName != "" {
		source, err := r.engine.store.GetSourceByName(ctx, spec.SourceName)
		if err != nil {
			return fmt.Errorf("backup %q references source %q: %w", spec.Name, spec.SourceName, err)
		}
		sourceID = source.ID
		sourceAgentID = strings.TrimSpace(source.AgentID)
		if _, err := r.engine.resolveActiveAgentByID(ctx, sourceAgentID, fmt.Sprintf("backup %q source %q", spec.Name, source.Name)); err != nil {
			return err
		}
		sources = normalizeStrings(source.Paths)
		excludes = normalizeStrings(spec.Excludes)
	} else {
		sources = normalizeStrings(spec.Paths)
		excludes = normalizeStrings(spec.Excludes)
	}
	explicitAgentID := ""
	if agent, err := r.engine.resolveActiveAgentByName(ctx, spec.AgentName, fmt.Sprintf("backup %q", spec.Name)); err != nil {
		return err
	} else if agent != nil {
		explicitAgentID = agent.ID
	}
	agentID, err := resolveBackupAgentID(spec.Name, spec.SourceName, sourceAgentID, explicitAgentID)
	if err != nil {
		return err
	}
	if err := r.engine.validateAppliedBackupContainment(repository, sources, agentID != ""); err != nil {
		return fmt.Errorf("backup %q: %w", spec.Name, err)
	}
	tags := normalizeStrings(spec.Tags)
	retention := retentionMap(spec.Retention)
	schedule := scheduleFromOn(spec.On)
	if schedule == nil {
		schedule = &store.Schedule{Enabled: false}
	}
	iexcludes := normalizeStrings(spec.IExcludes)
	excludeFiles := normalizeStrings(spec.ExcludeFiles)
	excludeCaches := spec.ExcludeCaches
	excludeIfPresent := normalizeStrings(spec.ExcludeIfPresent)
	excludeLargerThan := strings.TrimSpace(spec.ExcludeLargerThan)
	oneFileSystem := spec.OneFileSystem
	host := strings.TrimSpace(spec.Host)
	compression := strings.TrimSpace(spec.Compression)
	if compression == "" {
		compression = core.DefaultCompression
	}
	skipIfUnchanged := spec.SkipIfUnchanged
	limitUpload := spec.LimitUpload
	limitDownload := spec.LimitDownload
	readConcurrency := spec.ReadConcurrency
	if existing == nil {
		if _, err := r.engine.store.CreateBackup(ctx, store.CreateBackupParams{
			Name:              spec.Name,
			RepoID:            repository.ID,
			SourceID:          sourceID,
			AgentID:           agentID,
			ManagedBy:         own,
			Sources:           sources,
			Excludes:          excludes,
			IExcludes:         iexcludes,
			ExcludeFiles:      excludeFiles,
			ExcludeCaches:     excludeCaches,
			ExcludeIfPresent:  excludeIfPresent,
			ExcludeLargerThan: excludeLargerThan,
			OneFileSystem:     oneFileSystem,
			Host:              host,
			Compression:       compression,
			SkipIfUnchanged:   skipIfUnchanged,
			LimitUpload:       limitUpload,
			LimitDownload:     limitDownload,
			ReadConcurrency:   readConcurrency,
			Tags:              tags,
			Retention:         retention,
			Schedule:          schedule,
		}); err != nil {
			return err
		}
		if countInResult {
			r.result.Created++
		}
	} else {
		name := spec.Name
		if _, err := r.engine.store.UpdateBackup(ctx, existing.ID, store.UpdateBackupParams{
			Name:              &name,
			RepoID:            &repository.ID,
			SourceID:          &sourceID,
			AgentID:           &agentID,
			ManagedBy:         &own,
			Sources:           &sources,
			Excludes:          &excludes,
			IExcludes:         &iexcludes,
			ExcludeFiles:      &excludeFiles,
			ExcludeCaches:     &excludeCaches,
			ExcludeIfPresent:  &excludeIfPresent,
			ExcludeLargerThan: &excludeLargerThan,
			OneFileSystem:     &oneFileSystem,
			Host:              &host,
			Compression:       &compression,
			SkipIfUnchanged:   &skipIfUnchanged,
			LimitUpload:       &limitUpload,
			LimitDownload:     &limitDownload,
			ReadConcurrency:   &readConcurrency,
			Tags:              &tags,
			Retention:         &retention,
			Schedule:          schedule,
		}); err != nil {
			return err
		}
		if countInResult {
			r.result.Updated++
		}
	}
	r.scheduleChanged = true
	if countInResult {
		r.result.Applied++
	}
	return nil
}

func (r *applyRunner) applyJob(ctx context.Context, spec declarative.JobSpec) error {
	own := r.computed.own()
	existing, err := r.engine.store.GetJobByName(ctx, spec.Name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if errors.Is(err, store.ErrNotFound) {
		existing = nil
	}
	if existing != nil && existing.ManagedBy != own {
		return fmt.Errorf("%w: job %q is managed by %q", ErrManagedByConflict, spec.Name, existing.ManagedBy)
	}
	compiled, err := job.CompileJobYAML(ctx, &spec.JobYAML, newBundleJobResolver(r.computed.bundle, r.engine.store))
	if err != nil {
		return fmt.Errorf("job %q: %w", spec.Name, err)
	}
	definition := compiled.DefinitionMap()
	hooksMap := compiled.HooksMap()
	schedule := scheduleFromOn(compiled.On)
	if schedule == nil {
		schedule = &store.Schedule{Enabled: false}
	}
	if existing == nil {
		if _, err := r.engine.store.CreateJob(ctx, store.CreateJobParams{
			Name:       spec.Name,
			Mode:       store.JobModeGraph,
			Definition: definition,
			Hooks:      hooksMap,
			Schedule:   schedule,
			ManagedBy:  own,
		}); err != nil {
			return err
		}
		r.result.Created++
	} else {
		name := spec.Name
		mode := store.JobModeGraph
		if _, err := r.engine.store.UpdateJob(ctx, existing.ID, store.UpdateJobParams{
			Name:       &name,
			Mode:       &mode,
			Definition: &definition,
			Hooks:      &hooksMap,
			Schedule:   schedule,
			ManagedBy:  &own,
		}); err != nil {
			return err
		}
		r.result.Updated++
	}
	r.scheduleChanged = true
	r.result.Applied++
	return nil
}

func (r *applyRunner) deleteItem(ctx context.Context, item PlanItem) error {
	own := r.computed.own()
	managedBy, exists, err := r.engine.lookupManagedBy(ctx, item.EntityType, item.ResourceID)
	if err != nil {
		return err
	}
	if !exists {
		r.result.Skipped++
		return nil
	}
	if managedBy != own {
		return fmt.Errorf("%w: %s %q is managed by %q", ErrManagedByConflict, item.EntityType, item.Name, managedBy)
	}
	switch item.EntityType {
	case string(declarative.EntityJobs):
		if err := r.engine.store.DeleteJob(ctx, item.ResourceID); err != nil {
			return r.handleDeleteError(err)
		}
		r.scheduleChanged = true
	case string(declarative.EntityBackups):
		if err := r.engine.store.DeleteBackup(ctx, item.ResourceID); err != nil {
			return r.handleDeleteError(err)
		}
		r.scheduleChanged = true
	case string(declarative.EntityHooks):
		if err := r.engine.store.DeleteHook(ctx, item.ResourceID); err != nil {
			return r.handleDeleteError(err)
		}
	case string(declarative.EntitySources):
		foreign, err := r.engine.foreignBackupsForSource(ctx, item.ResourceID, own)
		if err != nil {
			return err
		}
		if len(foreign) > 0 {
			return fmt.Errorf("%w: source %q is referenced by foreign-managed backup(s) %s",
				ErrManagedByConflict, item.Name, foreignBackupSummary(foreign))
		}
		if err := r.engine.store.DeleteSource(ctx, item.ResourceID); err != nil {
			return r.handleDeleteError(err)
		}
	case string(declarative.EntityRepositories):
		// Never let SQLite ON DELETE CASCADE destroy a foreign-managed backup.
		foreign, err := r.engine.foreignBackupsForRepo(ctx, item.ResourceID, own)
		if err != nil {
			return err
		}
		if len(foreign) > 0 {
			return fmt.Errorf("%w: repository %q is referenced by foreign-managed backup(s) %s",
				ErrManagedByConflict, item.Name, foreignBackupSummary(foreign))
		}
		// Repository deletion is SQLite detach ONLY. Disk restic data is never
		// removed by GitOps sync.
		if err := r.engine.store.DeleteRepository(ctx, item.ResourceID); err != nil {
			return r.handleDeleteError(err)
		}
		r.markRepoChanged(item.Name, item.ResourceID)
	default:
		return fmt.Errorf("%w: unknown entity type %q", ErrValidation, item.EntityType)
	}
	r.result.Deleted++
	r.result.Applied++
	return nil
}

func (r *applyRunner) handleDeleteError(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		r.result.Skipped++
		return nil
	}
	return err
}
