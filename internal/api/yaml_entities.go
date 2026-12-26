package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

// --- shared YAML API types --------------------------------------------------

type yamlDocumentResponse struct {
	YAML string `json:"yaml"`
}

type yamlDocumentOutput struct{ Body yamlDocumentResponse }

type entityYAMLRequest struct {
	YAML string `json:"yaml" doc:"Single entity YAML document or a bundle containing one entity"`
	// ConfirmRepoName is the explicit confirmation required when a declarative
	// repository targets a non-empty non-restic directory and the server allows
	// it (DREY_ALLOW_INIT_NONEMPTY_DIR=true).
	ConfirmRepoName  string   `json:"confirm_repo_name,omitempty" doc:"Repository name confirmation for non-empty directory init"`
	ConfirmRepoNames []string `json:"confirm_repo_names,omitempty" doc:"Alias list of repository name confirmations"`
}

type entityYAMLIDOnlyInput struct {
	ID string `path:"id" doc:"Entity id"`
}

type entityYAMLIDInput struct {
	ID   string `path:"id" doc:"Entity id"`
	Body entityYAMLRequest
}

type entityYAMLBodyInput struct {
	Body entityYAMLRequest
}

type formatDeclarativeYAMLRequest struct {
	YAML string `json:"yaml" doc:"Bundle, single-entity or legacy single-Job YAML document"`
}

type formatDeclarativeYAMLInput struct{ Body formatDeclarativeYAMLRequest }

// --- entity YAML operations registration -----------------------------------

func (s *Server) registerEntityYAMLOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "importRepositoryYAML",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/repos/yaml",
		Summary:       "Declaratively import (init or idempotently attach) a repository from YAML",
		Tags:          []string{"repositories", "yaml"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.importRepositoryYAML)
	huma.Register(api, huma.Operation{
		OperationID: "getRepositoryYAML",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/repos/{id}/yaml",
		Summary:     "Render a stored repository as canonical YAML (never includes the password)",
		Tags:        []string{"repositories", "yaml"},
	}, s.getRepositoryYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "updateRepositoryYAML",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/repos/{id}/yaml",
		Summary:      "Update a stored repository from YAML (omitted password preserves the sealed secret)",
		Tags:         []string{"repositories", "yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateRepositoryYAML)

	huma.Register(api, huma.Operation{
		OperationID:   "importSourceYAML",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/sources/yaml",
		Summary:       "Import a source from YAML",
		Tags:          []string{"sources", "yaml"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.importSourceYAML)
	huma.Register(api, huma.Operation{
		OperationID: "getSourceYAML",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/sources/{id}/yaml",
		Summary:     "Render a stored source as canonical YAML",
		Tags:        []string{"sources", "yaml"},
	}, s.getSourceYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "updateSourceYAML",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/sources/{id}/yaml",
		Summary:      "Update a stored source from YAML",
		Tags:         []string{"sources", "yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateSourceYAML)

	huma.Register(api, huma.Operation{
		OperationID:   "importBackupYAML",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/backups/yaml",
		Summary:       "Import a backup from YAML",
		Tags:          []string{"backups", "yaml"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.importBackupYAML)
	huma.Register(api, huma.Operation{
		OperationID: "getBackupYAML",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/backups/{id}/yaml",
		Summary:     "Render a stored backup as canonical YAML",
		Tags:        []string{"backups", "yaml"},
	}, s.getBackupYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "updateBackupYAML",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/backups/{id}/yaml",
		Summary:      "Update a stored backup from YAML",
		Tags:         []string{"backups", "yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateBackupYAML)

	huma.Register(api, huma.Operation{
		OperationID:   "importHookYAML",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/hooks/yaml",
		Summary:       "Import a hook from YAML",
		Tags:          []string{"hooks", "yaml"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.importHookYAML)
	huma.Register(api, huma.Operation{
		OperationID: "getHookYAML",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/hooks/{id}/yaml",
		Summary:     "Render a stored hook as canonical YAML (never includes the secret)",
		Tags:        []string{"hooks", "yaml"},
	}, s.getHookYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "updateHookYAML",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/hooks/{id}/yaml",
		Summary:      "Update a stored hook from YAML (omitted secret preserves the sealed secret)",
		Tags:         []string{"hooks", "yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateHookYAML)

	huma.Register(api, huma.Operation{
		OperationID:  "formatDeclarativeYAML",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/yaml/format",
		Summary:      "Validate and canonically format a Bundle, single-entity or legacy Job YAML document offline",
		Tags:         []string{"yaml"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.formatDeclarativeYAML)
}

// --- parsing helpers --------------------------------------------------------

func (s *Server) declarativeLookup(ctx context.Context) declarative.ReferenceLookupFunc {
	return func(kind declarative.EntityKind, name string) bool {
		var err error
		switch kind {
		case declarative.EntityRepositories:
			_, err = s.store.GetRepositoryByName(ctx, name)
		case declarative.EntitySources:
			_, err = s.store.GetSourceByName(ctx, name)
		case declarative.EntityBackups:
			_, err = s.store.GetBackupByName(ctx, name)
		case declarative.EntityHooks:
			_, err = s.store.GetHookByName(ctx, name)
		default:
			return false
		}
		return err == nil
	}
}

func parseEntityYAML(ctx context.Context, s *Server, kind declarative.EntityKind, raw string) (*declarative.Bundle, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	bundle, docKind, err := declarative.ParseDocumentWithOptions("<request>", []byte(raw), declarative.ValidationOptions{
		Lookup: s.declarativeLookup(ctx),
	})
	if err != nil {
		return nil, huma.Error400BadRequest("invalid entity YAML: " + err.Error())
	}
	if docKind != "" && docKind != kind {
		return nil, huma.Error400BadRequest("YAML document declares " + string(docKind) + ", expected " + string(kind))
	}
	total := len(bundle.Repositories) + len(bundle.Sources) + len(bundle.Backups) + len(bundle.Hooks) + len(bundle.Jobs)
	if total != 1 {
		return nil, huma.Error400BadRequest("YAML document must declare exactly one " + strings.TrimSuffix(string(kind), "s"))
	}
	switch kind {
	case declarative.EntityRepositories:
		if len(bundle.Repositories) != 1 {
			return nil, huma.Error400BadRequest("YAML document must declare exactly one repository")
		}
	case declarative.EntitySources:
		if len(bundle.Sources) != 1 {
			return nil, huma.Error400BadRequest("YAML document must declare exactly one source")
		}
	case declarative.EntityBackups:
		if len(bundle.Backups) != 1 {
			return nil, huma.Error400BadRequest("YAML document must declare exactly one backup")
		}
	case declarative.EntityHooks:
		if len(bundle.Hooks) != 1 {
			return nil, huma.Error400BadRequest("YAML document must declare exactly one hook")
		}
	default:
		return nil, huma.Error400BadRequest("unsupported entity kind")
	}
	return bundle, nil
}

// --- repository YAML --------------------------------------------------------

func (s *Server) getRepositoryYAML(ctx context.Context, in *entityYAMLIDOnlyInput) (*yamlDocumentOutput, error) {
	repository, err := s.store.GetRepository(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	spec := declarative.RepositorySpec{
		Name:            repository.Name,
		Type:            string(repository.Type),
		Location:        repository.Location,
		RestAuthEnabled: restAuthEnabled(repository),
		RestUsername:    "",
		// Password and RestPassword are intentionally omitted: DB -> YAML never
		// exports secrets.
	}
	if restAuthEnabled(repository) {
		spec.RestUsername = repository.RestUsername
	}
	rendered, err := declarative.FormatRepositoryYAML(&spec)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("repository cannot be rendered as YAML: " + err.Error())
	}
	return &yamlDocumentOutput{Body: yamlDocumentResponse{YAML: string(rendered)}}, nil
}

func (s *Server) importRepositoryYAML(ctx context.Context, in *entityYAMLBodyInput) (*repositoryOutput, error) {
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityRepositories, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Repositories[0]
	existing, err := existingRepositoryByName(ctx, s.store, spec.Name)
	if err != nil {
		return nil, apiError(err)
	}
	if existing != nil {
		if err := rejectGitManaged("repository", existing.Name, existing.ManagedBy); err != nil {
			return nil, err
		}
	}
	if _, _, err := s.validateDeclarativeRepository(spec); err != nil {
		return nil, err
	}
	onboarding, err := s.onboardRepository(ctx, spec, existing, in.Body.ConfirmRepoName, in.Body.ConfirmRepoNames, true, true)
	if err != nil {
		return nil, err
	}
	repository, err := s.materializeRepository(ctx, onboarding)
	if err != nil {
		return nil, err
	}
	return &repositoryOutput{Body: toRepositoryResponse(repository)}, nil
}

func (s *Server) updateRepositoryYAML(ctx context.Context, in *entityYAMLIDInput) (*repositoryOutput, error) {
	existing, err := s.store.GetRepository(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("repository", existing.Name, existing.ManagedBy); err != nil {
		return nil, err
	}
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityRepositories, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Repositories[0]
	repoType, location, err := s.validateDeclarativeRepository(spec)
	if err != nil {
		return nil, err
	}
	if repoType != existing.Type {
		return nil, huma.Error400BadRequest("repository type cannot be changed")
	}
	if existing.Type == store.RepoTypeLocal && localRepositoryLocationChanged(existing.Location, location) {
		return nil, huma.Error400BadRequest("local repository location cannot be changed")
	}
	restAuth, err := resolveRepositoryRestAuth(ctx, spec, repoType, existing)
	if err != nil {
		return nil, err
	}
	params := store.UpdateRepositoryParams{Name: &spec.Name, Location: &location}
	applyDeclarativeRestAuth(&params, repoType, restAuth)
	if spec.Password != "" {
		password, err := declarative.ResolveSecret(ctx, spec.Password, nil)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid repository password: " + err.Error())
		}
		if strings.TrimSpace(password) == "" {
			return nil, huma.Error400BadRequest("password must not be empty")
		}
		params.Password = []byte(password)
	}
	updated, err := s.updateRepositoryRecord(ctx, existing, params, params.Password)
	if err != nil {
		return nil, err
	}
	s.invalidateRepo(existing.Name)
	if updated.Name != existing.Name {
		s.invalidateRepo(updated.Name)
	}
	s.invalidateSnapshots(updated.ID)
	return &repositoryOutput{Body: toRepositoryResponse(updated)}, nil
}

// --- source YAML ------------------------------------------------------------

func (s *Server) getSourceYAML(ctx context.Context, in *entityYAMLIDOnlyInput) (*yamlDocumentOutput, error) {
	source, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	agentName := ""
	if strings.TrimSpace(source.AgentID) != "" {
		agent, err := s.store.GetAgentByID(ctx, source.AgentID)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("source references an unknown agent")
		}
		agentName = agent.Name
	}
	spec := declarative.SourceSpec{Name: source.Name, Paths: source.Paths, Excludes: source.Excludes, AgentName: agentName}
	rendered, err := declarative.FormatSourceYAML(&spec)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("source cannot be rendered as YAML: " + err.Error())
	}
	return &yamlDocumentOutput{Body: yamlDocumentResponse{YAML: string(rendered)}}, nil
}

func (s *Server) importSourceYAML(ctx context.Context, in *entityYAMLBodyInput) (*sourceOutput, error) {
	bundle, err := parseEntityYAML(ctx, s, declarative.EntitySources, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Sources[0]
	agentID := ""
	if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "source "+strconv.Quote(spec.Name)); err != nil {
		return nil, err
	} else if agent != nil {
		agentID = agent.ID
	}
	paths, err := validateSourcePaths(spec.Paths)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if agentID == "" {
		if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	excludes, err := validateBackupExcludes(spec.Excludes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	created, err := s.store.CreateSource(ctx, store.CreateSourceParams{
		Name: spec.Name, Paths: paths, Excludes: excludes, AgentID: agentID,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &sourceOutput{Body: toSourceResponse(created)}, nil
}

func (s *Server) updateSourceYAML(ctx context.Context, in *entityYAMLIDInput) (*sourceOutput, error) {
	current, err := s.store.GetSource(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("source", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	bundle, err := parseEntityYAML(ctx, s, declarative.EntitySources, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Sources[0]
	agentID := ""
	if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "source "+strconv.Quote(spec.Name)); err != nil {
		return nil, err
	} else if agent != nil {
		agentID = agent.ID
	}
	paths, err := validateSourcePaths(spec.Paths)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if agentID == "" {
		if err := s.validateSourcePathsAgainstDreyState(ctx, paths); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
	}
	excludes, err := validateBackupExcludes(spec.Excludes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	updated, err := s.store.UpdateSource(ctx, in.ID, store.UpdateSourceParams{
		Name: &spec.Name, Paths: &paths, Excludes: &excludes, AgentID: &agentID,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &sourceOutput{Body: toSourceResponse(updated)}, nil
}

// --- backup YAML ------------------------------------------------------------

func (s *Server) getBackupYAML(ctx context.Context, in *entityYAMLIDOnlyInput) (*yamlDocumentOutput, error) {
	backup, err := s.store.GetBackup(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	spec, err := backupSpecFromStored(ctx, s.store, backup)
	if err != nil {
		return nil, err
	}
	rendered, err := declarative.FormatBackupYAML(spec)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("backup cannot be rendered as YAML: " + err.Error())
	}
	return &yamlDocumentOutput{Body: yamlDocumentResponse{YAML: string(rendered)}}, nil
}

func backupSpecFromStored(ctx context.Context, st *store.Store, backup *store.Backup) (*declarative.BackupSpec, error) {
	repository, err := st.GetRepository(ctx, backup.RepoID)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("backup references an unknown repository")
	}
	on := scheduleOnFromStored(&backup.Schedule)
	agentName := ""
	if strings.TrimSpace(backup.AgentID) != "" {
		agent, err := st.GetAgentByID(ctx, backup.AgentID)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("backup references an unknown agent")
		}
		agentName = agent.Name
	}
	compression := strings.TrimSpace(backup.Compression)
	if compression == core.DefaultCompression {
		compression = ""
	}
	if strings.TrimSpace(backup.SourceID) != "" {
		source, err := st.GetSource(ctx, backup.SourceID)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("backup references an unknown source")
		}
		// Omit redundant agent_name when it mirrors the bound source's execution
		// agent so re-importing the backup after switching the source's agent
		// inherits the updated agent instead of failing with a conflict.
		boundAgentName := agentName
		if strings.TrimSpace(backup.AgentID) == strings.TrimSpace(source.AgentID) {
			boundAgentName = ""
		}
		return &declarative.BackupSpec{
			Name:              backup.Name,
			RepoName:          repository.Name,
			SourceName:        source.Name,
			Excludes:          append([]string(nil), backup.Excludes...),
			IExcludes:         append([]string(nil), backup.IExcludes...),
			ExcludeFiles:      append([]string(nil), backup.ExcludeFiles...),
			ExcludeCaches:     backup.ExcludeCaches,
			ExcludeIfPresent:  append([]string(nil), backup.ExcludeIfPresent...),
			ExcludeLargerThan: backup.ExcludeLargerThan,
			OneFileSystem:     backup.OneFileSystem,
			Host:              backup.Host,
			Compression:       compression,
			SkipIfUnchanged:   backup.SkipIfUnchanged,
			LimitUpload:       backup.LimitUpload,
			LimitDownload:     backup.LimitDownload,
			ReadConcurrency:   backup.ReadConcurrency,
			AgentName:         boundAgentName,
			Tags:              append([]string(nil), backup.Tags...),
			Retention:         retentionSpecFromMap(backup.Retention),
			On:                on,
		}, nil
	}
	// Local backups without a bound source keep the historical error. Remote
	// backups may be created from manual paths in the UI, so render those paths
	// inline instead of rejecting them.
	if strings.TrimSpace(backup.AgentID) == "" {
		return nil, huma.Error422UnprocessableEntity("backup has no bound source and cannot be rendered as declarative YAML")
	}
	if len(backup.Sources) == 0 {
		return nil, huma.Error422UnprocessableEntity("backup has no source paths to render as declarative YAML")
	}
	return &declarative.BackupSpec{
		Name:              backup.Name,
		RepoName:          repository.Name,
		Paths:             append([]string(nil), backup.Sources...),
		Excludes:          append([]string(nil), backup.Excludes...),
		IExcludes:         append([]string(nil), backup.IExcludes...),
		ExcludeFiles:      append([]string(nil), backup.ExcludeFiles...),
		ExcludeCaches:     backup.ExcludeCaches,
		ExcludeIfPresent:  append([]string(nil), backup.ExcludeIfPresent...),
		ExcludeLargerThan: backup.ExcludeLargerThan,
		OneFileSystem:     backup.OneFileSystem,
		Host:              backup.Host,
		Compression:       compression,
		SkipIfUnchanged:   backup.SkipIfUnchanged,
		LimitUpload:       backup.LimitUpload,
		LimitDownload:     backup.LimitDownload,
		ReadConcurrency:   backup.ReadConcurrency,
		AgentName:         agentName,
		Tags:              append([]string(nil), backup.Tags...),
		Retention:         retentionSpecFromMap(backup.Retention),
		On:                on,
	}, nil
}

func (s *Server) importBackupYAML(ctx context.Context, in *entityYAMLBodyInput) (*backupOutput, error) {
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityBackups, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Backups[0]
	params, err := s.backupParamsFromSpec(ctx, spec)
	if err != nil {
		return nil, err
	}
	schedule := schedulePointerFromOn(spec.On)
	explicitOverlap := ""
	if spec.On != nil {
		explicitOverlap = spec.On.Overlap
	}
	if err := s.applyDefaultOverlapPolicy(ctx, schedule, explicitOverlap); err != nil {
		return nil, err
	}
	created, err := s.store.CreateBackup(ctx, store.CreateBackupParams{
		Name:              spec.Name,
		RepoID:            params.repoID,
		SourceID:          params.sourceID,
		AgentID:           params.agentID,
		Sources:           params.sources,
		Excludes:          params.excludes,
		IExcludes:         params.iexcludes,
		ExcludeFiles:      params.excludeFiles,
		ExcludeCaches:     params.excludeCaches,
		ExcludeIfPresent:  params.excludeIfPresent,
		ExcludeLargerThan: params.excludeLargerThan,
		OneFileSystem:     params.oneFileSystem,
		Host:              params.host,
		Compression:       params.compression,
		SkipIfUnchanged:   params.skipIfUnchanged,
		LimitUpload:       params.limitUpload,
		LimitDownload:     params.limitDownload,
		ReadConcurrency:   params.readConcurrency,
		Tags:              spec.Tags,
		Retention:         retentionMap(spec.Retention),
		Schedule:          schedule,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &backupOutput{Body: toBackupResponse(created)}, nil
}

func (s *Server) updateBackupYAML(ctx context.Context, in *entityYAMLIDInput) (*backupOutput, error) {
	current, err := s.store.GetBackup(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("backup", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityBackups, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Backups[0]
	params, err := s.backupParamsFromSpec(ctx, spec)
	if err != nil {
		return nil, err
	}
	name := spec.Name
	tags := append([]string{}, spec.Tags...)
	retention := retentionMap(spec.Retention)
	schedule := schedulePointerFromOn(spec.On)
	explicitOverlap := ""
	if spec.On != nil {
		explicitOverlap = spec.On.Overlap
	}
	if err := s.applyDefaultOverlapPolicyOnUpdate(ctx, schedule, explicitOverlap, &current.Schedule); err != nil {
		return nil, err
	}
	updated, err := s.store.UpdateBackup(ctx, in.ID, store.UpdateBackupParams{
		Name:              &name,
		RepoID:            &params.repoID,
		SourceID:          &params.sourceID,
		AgentID:           &params.agentID,
		Sources:           &params.sources,
		Excludes:          &params.excludes,
		IExcludes:         &params.iexcludes,
		ExcludeFiles:      &params.excludeFiles,
		ExcludeCaches:     &params.excludeCaches,
		ExcludeIfPresent:  &params.excludeIfPresent,
		ExcludeLargerThan: &params.excludeLargerThan,
		OneFileSystem:     &params.oneFileSystem,
		Host:              &params.host,
		Compression:       &params.compression,
		SkipIfUnchanged:   &params.skipIfUnchanged,
		LimitUpload:       &params.limitUpload,
		LimitDownload:     &params.limitDownload,
		ReadConcurrency:   &params.readConcurrency,
		Tags:              &tags,
		Retention:         &retention,
		Schedule:          schedule,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &backupOutput{Body: toBackupResponse(updated)}, nil
}

type resolvedBackupParams struct {
	repoID            string
	sourceID          string
	agentID           string
	sources           []string
	excludes          []string
	iexcludes         []string
	excludeFiles      []string
	excludeCaches     bool
	excludeIfPresent  []string
	excludeLargerThan string
	oneFileSystem     bool
	host              string
	compression       string
	skipIfUnchanged   bool
	limitUpload       int
	limitDownload     int
	readConcurrency   int
}

func validateBackupSpecOptions(spec declarative.BackupSpec) (resolvedBackupParams, error) {
	excludes, err := core.ValidateBackupPatternList("excludes", spec.Excludes)
	if err != nil {
		return resolvedBackupParams{}, err
	}
	iexcludes, err := core.ValidateBackupPatternList("iexcludes", spec.IExcludes)
	if err != nil {
		return resolvedBackupParams{}, err
	}
	excludeFiles, err := core.ValidateBackupPatternList("exclude_files", spec.ExcludeFiles)
	if err != nil {
		return resolvedBackupParams{}, err
	}
	excludeIfPresent, err := core.ValidateBackupPatternList("exclude_if_present", spec.ExcludeIfPresent)
	if err != nil {
		return resolvedBackupParams{}, err
	}
	host := strings.TrimSpace(spec.Host)
	if hasControlChars(host) {
		return resolvedBackupParams{}, errors.New("host must not contain control characters")
	}
	compression, err := core.NormalizeCompression(spec.Compression)
	if err != nil {
		return resolvedBackupParams{}, errors.New(strings.TrimPrefix(err.Error(), "backup: "))
	}
	excludeLargerThan, err := core.NormalizeExcludeLargerThan(spec.ExcludeLargerThan)
	if err != nil {
		return resolvedBackupParams{}, errors.New(strings.TrimPrefix(err.Error(), "backup: "))
	}
	if err := core.ValidateBackupOptions(core.BackupOptions{
		ExcludeLargerThan: excludeLargerThan,
		Host:              host,
		Compression:       compression,
		LimitUpload:       spec.LimitUpload,
		LimitDownload:     spec.LimitDownload,
		ReadConcurrency:   spec.ReadConcurrency,
	}); err != nil {
		return resolvedBackupParams{}, errors.New(strings.TrimPrefix(err.Error(), "backup: "))
	}
	return resolvedBackupParams{
		excludes:          excludes,
		iexcludes:         iexcludes,
		excludeFiles:      excludeFiles,
		excludeCaches:     spec.ExcludeCaches,
		excludeIfPresent:  excludeIfPresent,
		excludeLargerThan: excludeLargerThan,
		oneFileSystem:     spec.OneFileSystem,
		host:              host,
		compression:       compression,
		skipIfUnchanged:   spec.SkipIfUnchanged,
		limitUpload:       spec.LimitUpload,
		limitDownload:     spec.LimitDownload,
		readConcurrency:   spec.ReadConcurrency,
	}, nil
}

func (s *Server) backupParamsFromSpec(ctx context.Context, spec declarative.BackupSpec) (resolvedBackupParams, error) {
	repository, err := s.store.GetRepositoryByName(ctx, spec.RepoName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return resolvedBackupParams{}, huma.Error400BadRequest("backup references unknown repository " + strconv.Quote(spec.RepoName))
		}
		return resolvedBackupParams{}, apiError(err)
	}
	// Resolve the agent before validating source paths: a remote backup must be
	// validated with the OS-agnostic remote path rules, regardless of Server OS.
	explicitAgentID := ""
	if agent, err := s.resolveActiveAgentByName(ctx, spec.AgentName, "backup "+strconv.Quote(spec.Name)); err != nil {
		return resolvedBackupParams{}, err
	} else if agent != nil {
		explicitAgentID = agent.ID
	}
	var (
		sourceID      string
		sourceAgentID string
		rawSources    []string
		rawExcludes   []string
		sourceBound   bool
	)
	if name := strings.TrimSpace(spec.SourceName); name != "" {
		source, err := s.store.GetSourceByName(ctx, name)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return resolvedBackupParams{}, huma.Error400BadRequest("backup references unknown source " + strconv.Quote(name))
			}
			return resolvedBackupParams{}, apiError(err)
		}
		sourceID = source.ID
		sourceAgentID = source.AgentID
		if _, err := s.resolveActiveAgentByID(ctx, sourceAgentID, "backup "+strconv.Quote(spec.Name)+" source "+strconv.Quote(source.Name)); err != nil {
			return resolvedBackupParams{}, err
		}
		rawSources = source.Paths
		rawExcludes = spec.Excludes
		sourceBound = true
	} else if len(spec.Paths) > 0 {
		rawSources = spec.Paths
		rawExcludes = spec.Excludes
	} else {
		return resolvedBackupParams{}, huma.Error400BadRequest("backup must reference a source_name or declare paths")
	}
	agentID, err := resolveBackupAgentID(sourceAgentID, explicitAgentID)
	if err != nil {
		return resolvedBackupParams{}, err
	}
	sources, err := validateBackupSourcesForAgent(rawSources, agentID)
	if err != nil {
		if sourceBound {
			return resolvedBackupParams{}, huma.Error400BadRequest("stored source has invalid paths: " + err.Error())
		}
		return resolvedBackupParams{}, huma.Error400BadRequest("backup has invalid paths: " + err.Error())
	}
	if err := s.validateBackupSourcesNotSelf(repository, agentID, sources); err != nil {
		if sourceBound {
			return resolvedBackupParams{}, huma.Error400BadRequest("stored source conflicts with protected Drey state: " + err.Error())
		}
		return resolvedBackupParams{}, huma.Error400BadRequest("backup sources conflict with protected Drey state: " + err.Error())
	}
	opts, err := validateBackupSpecOptions(spec)
	if err != nil {
		return resolvedBackupParams{}, huma.Error400BadRequest("backup has invalid options: " + err.Error())
	}
	_ = rawExcludes
	opts.repoID = repository.ID
	opts.sourceID = sourceID
	opts.agentID = agentID
	opts.sources = sources
	return opts, nil
}

// --- hook YAML --------------------------------------------------------------

func (s *Server) getHookYAML(ctx context.Context, in *entityYAMLIDOnlyInput) (*yamlDocumentOutput, error) {
	hook, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	spec, err := hookSpecFromStored(hook)
	if err != nil {
		return nil, err
	}
	rendered, err := declarative.FormatHookYAML(spec)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("hook cannot be rendered as YAML: " + err.Error())
	}
	return &yamlDocumentOutput{Body: yamlDocumentResponse{YAML: string(rendered)}}, nil
}

func hookSpecFromStored(hook *store.Hook) (*declarative.HookSpec, error) {
	parsed, err := hooks.ParseConfig(hook.Config)
	if err != nil {
		return nil, huma.Error422UnprocessableEntity("hook config is invalid: " + err.Error())
	}
	spec := &declarative.HookSpec{
		Name:    hook.Name,
		Enabled: hook.Enabled,
		HTTP: declarative.HookHTTPSpec{
			URL:          parsed.URL,
			Method:       parsed.Method,
			Headers:      parsed.Headers,
			BodyTemplate: parsed.BodyTemplate,
			SecretHeader: parsed.SecretHeader,
			SecretPrefix: parsed.SecretPrefix,
			// Secret is intentionally omitted: DB -> YAML never exports secrets.
		},
	}
	return spec, nil
}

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
		return nil, huma.Error400BadRequest("invalid hook config: " + err.Error())
	}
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
	return cfg, nil
}

func (s *Server) importHookYAML(ctx context.Context, in *entityYAMLBodyInput) (*hookOutput, error) {
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityHooks, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Hooks[0]
	cfg, err := hookConfigFromSpec(spec)
	if err != nil {
		return nil, err
	}
	var secret []byte
	if spec.HTTP.Secret != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.HTTP.Secret, nil)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid hook secret: " + err.Error())
		}
		secret = []byte(resolved)
	}
	created, err := s.store.CreateHook(ctx, store.CreateHookParams{
		Name: spec.Name, Type: store.HookTypeHTTP, Config: cfg, Secret: secret, Enabled: spec.Enabled,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(created)}, nil
}

func (s *Server) updateHookYAML(ctx context.Context, in *entityYAMLIDInput) (*hookOutput, error) {
	current, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("hook", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	bundle, err := parseEntityYAML(ctx, s, declarative.EntityHooks, in.Body.YAML)
	if err != nil {
		return nil, err
	}
	spec := bundle.Hooks[0]
	cfg, err := hookConfigFromSpec(spec)
	if err != nil {
		return nil, err
	}
	name := spec.Name
	enabled := spec.Enabled
	hookType := store.HookTypeHTTP
	params := store.UpdateHookParams{Name: &name, Type: &hookType, Config: &cfg, Enabled: &enabled}
	if spec.HTTP.Secret != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.HTTP.Secret, nil)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid hook secret: " + err.Error())
		}
		params.Secret = []byte(resolved)
	}
	updated, err := s.store.UpdateHook(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(updated)}, nil
}

// --- offline format ---------------------------------------------------------

func (s *Server) formatDeclarativeYAML(_ context.Context, in *formatDeclarativeYAMLInput) (*yamlDocumentOutput, error) {
	if strings.TrimSpace(in.Body.YAML) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	formatted, err := declarative.FormatYAML(in.Body.YAML)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid YAML: " + err.Error())
	}
	return &yamlDocumentOutput{Body: yamlDocumentResponse{YAML: string(formatted)}}, nil
}

// --- conversion helpers -----------------------------------------------------

func existingRepositoryByName(ctx context.Context, st *store.Store, name string) (*store.Repository, error) {
	repository, err := st.GetRepositoryByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return repository, nil
}

func schedulePointerFromOn(on *job.JobOn) *store.Schedule {
	schedule := scheduleFromJobOn(on)
	if schedule == nil {
		schedule = &store.Schedule{Enabled: false}
	}
	return schedule
}

func scheduleOnFromStored(schedule *store.Schedule) *job.JobOn {
	if schedule == nil || strings.TrimSpace(schedule.CronExpr) == "" {
		return nil
	}
	return &job.JobOn{
		Cron:     strings.TrimSpace(schedule.CronExpr),
		Timezone: strings.TrimSpace(schedule.Timezone),
		Overlap:  strings.TrimSpace(string(schedule.OverlapPolicy)),
	}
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
		parsed, err := typed.Int64()
		if err == nil {
			return int(parsed)
		}
	}
	return 0
}

// --- repository onboarding --------------------------------------------------

type repositoryOnboarding struct {
	spec         declarative.RepositorySpec
	repoType     store.RepoType
	location     string
	existing     *store.Repository
	action       string // init | attach | update
	password     string // transient plaintext, never logged or returned
	provided     bool
	restAuth     repositoryRestAuth // transient REST Basic Auth, never logged or returned
	warning      string
	requiresName bool
}

func (o *repositoryOnboarding) resticTarget() core.Repository {
	return resticRepositoryWithAuth(o.location, o.password, o.repoType, o.restAuth.username, o.restAuth.password)
}

func (s *Server) validateDeclarativeRepository(spec declarative.RepositorySpec) (store.RepoType, string, error) {
	if _, err := validateRepositoryName(spec.Name); err != nil {
		return "", "", huma.Error400BadRequest(err.Error())
	}
	repoType := store.RepoType(strings.TrimSpace(spec.Type))
	if repoType != store.RepoTypeLocal && repoType != store.RepoTypeREST {
		return "", "", huma.Error400BadRequest(`type must be "local" or "rest"`)
	}
	location, err := validateRepositoryLocation(repoType, spec.Location)
	if err != nil {
		return "", "", huma.Error400BadRequest(err.Error())
	}
	if repoType == store.RepoTypeLocal && (spec.RestAuthEnabled || strings.TrimSpace(spec.RestUsername) != "" || spec.RestPassword != "") {
		return "", "", huma.Error400BadRequest("REST auth can only be configured for rest repositories")
	}
	return repoType, location, nil
}

func confirmRepositoryName(repoName, confirmName string, confirmNames []string) bool {
	if strings.TrimSpace(confirmName) == repoName {
		return true
	}
	for _, candidate := range confirmNames {
		if strings.TrimSpace(candidate) == repoName {
			return true
		}
	}
	return false
}

func (s *Server) resolveOnboardingPassword(ctx context.Context, spec declarative.RepositorySpec, existing *store.Repository) (string, bool, error) {
	if spec.Password != "" {
		resolved, err := declarative.ResolveSecret(ctx, spec.Password, nil)
		if err != nil {
			return "", false, huma.Error400BadRequest("invalid repository password: " + err.Error())
		}
		if strings.TrimSpace(resolved) == "" {
			return "", false, huma.Error400BadRequest("password must not be empty")
		}
		return resolved, true, nil
	}
	if existing != nil {
		decrypted, err := s.store.DecryptRepositoryPassword(existing)
		if err != nil {
			return "", false, huma.Error422UnprocessableEntity("repository password is unavailable; provide password in YAML")
		}
		if strings.TrimSpace(string(decrypted)) == "" {
			return "", false, huma.Error422UnprocessableEntity("repository password is unavailable; provide password in YAML")
		}
		return string(decrypted), false, nil
	}
	return "", false, huma.Error422UnprocessableEntity("password is required for a new repository")
}

// probeRepositoryOnboarding performs the deterministic declarative path probe.
// It never mutates the filesystem, the database or a restic repository. When
// verify is true, an existing restic repository password is verified with a
// read-only snapshots call.
func (s *Server) probeRepositoryOnboarding(ctx context.Context, spec declarative.RepositorySpec, existing *store.Repository, confirmName string, confirmNames []string, requireConfirmation bool, verify bool, resolvePassword bool) (*repositoryOnboarding, error) {
	repoType, location, err := s.validateDeclarativeRepository(spec)
	if err != nil {
		return nil, err
	}
	if existing != nil && repoType != existing.Type {
		return nil, huma.Error400BadRequest("repository type cannot be changed")
	}
	if existing != nil && existing.Type == store.RepoTypeLocal && localRepositoryLocationChanged(existing.Location, location) {
		return nil, huma.Error400BadRequest("local repository location cannot be changed")
	}
	onboarding := &repositoryOnboarding{spec: spec, repoType: repoType, location: location, existing: existing}
	restAuth, err := resolveRepositoryRestAuth(ctx, spec, repoType, existing)
	if err != nil {
		return nil, err
	}
	onboarding.restAuth = restAuth
	if repoType == store.RepoTypeREST {
		if existing != nil {
			onboarding.action = "update"
			if spec.Password != "" {
				password, provided, err := s.resolveOnboardingPassword(ctx, spec, existing)
				if err != nil {
					return nil, err
				}
				onboarding.password, onboarding.provided = password, provided
			}
			return onboarding, nil
		}
		onboarding.action = "init"
		if resolvePassword {
			password, provided, err := s.resolveOnboardingPassword(ctx, spec, existing)
			if err != nil {
				return nil, err
			}
			onboarding.password, onboarding.provided = password, provided
		}
		return onboarding, nil
	}

	confirmed := confirmRepositoryName(spec.Name, confirmName, confirmNames)
	localPlan, err := core.PlanLocalRepositoryOnboarding(location, s.allowInitNonemptyDir, func() string {
		if confirmed {
			return spec.Name
		}
		return ""
	}(), spec.Name)
	if err != nil {
		return nil, huma.Error400BadRequest("cannot inspect repository location")
	}
	onboarding.warning = localPlan.Warning
	switch localPlan.Action {
	case core.RepositoryOnboardingInit:
		onboarding.action = "init"
	case core.RepositoryOnboardingAttach:
		onboarding.action = "attach"
	case core.RepositoryOnboardingConfirm:
		onboarding.action = "requires_confirmation"
		onboarding.requiresName = true
		if requireConfirmation {
			return nil, huma.Error409Conflict("warning: " + localPlan.Warning + "; requires_confirmation=true: confirm_repo_name must match repository name " + strconv.Quote(spec.Name))
		}
		return onboarding, nil
	case core.RepositoryOnboardingBlocked:
		if localPlan.Info.State == core.RepositoryPathNonEmptyDir {
			return nil, huma.Error409Conflict(localPlan.Message)
		}
		if localPlan.Info.State == core.RepositoryPathNotDirectory {
			return nil, huma.Error400BadRequest(localPlan.Message)
		}
		return nil, huma.Error409Conflict(localPlan.Message)
	default:
		return nil, huma.Error409Conflict("repository location is not safe for declarative onboarding")
	}

	if onboarding.action == "attach" || resolvePassword {
		password, provided, err := s.resolveOnboardingPassword(ctx, spec, existing)
		if err != nil {
			return nil, err
		}
		onboarding.password, onboarding.provided = password, provided
	}
	if onboarding.action == "attach" && verify {
		if _, err := s.restic.VerifyExisting(ctx, onboarding.resticTarget()); err != nil {
			return nil, apiResticError(err, []byte(onboarding.password), []byte(onboarding.restAuth.password))
		}
	}
	return onboarding, nil
}

// onboardRepository probes and (when apply is true) executes restic init for an
// init branch, then persists the repository row. For attach/update branches the
// row is persisted by materializeRepository without re-initializing.
func (s *Server) onboardRepository(ctx context.Context, spec declarative.RepositorySpec, existing *store.Repository, confirmName string, confirmNames []string, requireConfirmation bool, apply bool) (*repositoryOnboarding, error) {
	onboarding, err := s.probeRepositoryOnboarding(ctx, spec, existing, confirmName, confirmNames, requireConfirmation, true, apply)
	if err != nil {
		return nil, err
	}
	if apply && onboarding.action == "init" {
		initOpts, extraSecrets, err := s.resolveInitOptions(ctx, onboarding.spec.Name, onboarding.spec.CopyChunkerParamsFrom)
		if err != nil {
			return nil, err
		}
		secrets := append([][]byte{[]byte(onboarding.password), []byte(onboarding.restAuth.password)}, extraSecrets...)
		if _, err := s.restic.Init(ctx, onboarding.resticTarget(), initOpts); err != nil {
			return nil, apiResticError(err, secrets...)
		}
	}
	return onboarding, nil
}

func (s *Server) materializeRepository(ctx context.Context, onboarding *repositoryOnboarding) (*store.Repository, error) {
	spec := onboarding.spec
	if onboarding.existing == nil {
		origin := store.RepoOriginInit
		if onboarding.action == "attach" {
			origin = store.RepoOriginAttach
		}
		createParams := store.CreateRepositoryParams{
			Name:     spec.Name,
			Type:     onboarding.repoType,
			Location: onboarding.location,
			Origin:   origin,
			Password: []byte(onboarding.password),
		}
		if onboarding.repoType == store.RepoTypeREST && onboarding.restAuth.enabled {
			createParams.RestUsername = onboarding.restAuth.username
			createParams.RestPassword = []byte(onboarding.restAuth.password)
		}
		created, err := s.store.CreateRepository(ctx, createParams)
		if err != nil {
			return nil, apiError(err)
		}
		s.invalidateRepo(created.Name)
		s.invalidateSnapshots(created.ID)
		s.recordAdminAudit(ctx, "repo.create", "repository", created.ID, created.Name, map[string]any{
			"name":       created.Name,
			"type":       string(created.Type),
			"origin":     string(created.Origin),
			"managed_by": created.ManagedBy,
		})
		return created, nil
	}
	if err := rejectGitManaged("repository", onboarding.existing.Name, onboarding.existing.ManagedBy); err != nil {
		return nil, err
	}
	if onboarding.existing.Type != onboarding.repoType {
		return nil, huma.Error400BadRequest("repository type cannot be changed")
	}
	if onboarding.existing.Type == store.RepoTypeLocal && localRepositoryLocationChanged(onboarding.existing.Location, onboarding.location) {
		return nil, huma.Error400BadRequest("local repository location cannot be changed")
	}
	name := spec.Name
	params := store.UpdateRepositoryParams{Name: &name, Location: &onboarding.location}
	applyDeclarativeRestAuth(&params, onboarding.repoType, onboarding.restAuth)
	if onboarding.provided {
		params.Password = []byte(onboarding.password)
	}
	updated, err := s.updateRepositoryRecord(ctx, onboarding.existing, params, params.Password)
	if err != nil {
		return nil, err
	}
	s.invalidateRepo(onboarding.existing.Name)
	if updated.Name != onboarding.existing.Name {
		s.invalidateRepo(updated.Name)
	}
	s.invalidateSnapshots(updated.ID)
	return updated, nil
}
