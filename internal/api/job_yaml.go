package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"gopkg.in/yaml.v3"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

type importJobYAMLRequest struct {
	YAML string `json:"yaml" doc:"Job YAML document (schema version 1)"`
}

type importJobYAMLInput struct{ Body importJobYAMLRequest }

type updateJobYAMLRequest struct {
	YAML string `json:"yaml" doc:"Job YAML document (schema version 1)"`
}

type updateJobYAMLInput struct {
	ID   string `path:"id" doc:"Job id"`
	Body updateJobYAMLRequest
}

type formatJobYAMLRequest struct {
	YAML string `json:"yaml" doc:"Job YAML document (schema version 1)"`
}

type formatJobYAMLInput struct{ Body formatJobYAMLRequest }

type jobYAMLResponse struct {
	YAML string `json:"yaml"`
}

type jobYAMLOutput struct{ Body jobYAMLResponse }

// storeJobResolver adapts persistence lookups to the narrow core/job Resolver
// and ReverseResolver ports without leaking store types into internal/core.
type storeJobResolver struct {
	store *store.Store
}

var (
	_ job.Resolver        = storeJobResolver{}
	_ job.ReverseResolver = storeJobResolver{}
)

func (r storeJobResolver) ResolveBackupByName(ctx context.Context, name string) (string, error) {
	backup, err := r.store.GetBackupByName(ctx, name)
	if err != nil {
		return "", err
	}
	return backup.ID, nil
}

func (r storeJobResolver) ResolveHookByName(ctx context.Context, name string) (string, error) {
	hook, err := r.store.GetHookByName(ctx, name)
	if err != nil {
		return "", err
	}
	return hook.ID, nil
}

func (r storeJobResolver) ResolveBackupNameByID(ctx context.Context, id string) (string, error) {
	backup, err := r.store.GetBackup(ctx, id)
	if err != nil {
		return "", err
	}
	return backup.Name, nil
}

func (r storeJobResolver) ResolveHookNameByID(ctx context.Context, id string) (string, error) {
	hook, err := r.store.GetHook(ctx, id)
	if err != nil {
		return "", err
	}
	return hook.Name, nil
}

func (r storeJobResolver) ResolveRepoByName(ctx context.Context, name string) (string, error) {
	repo, err := r.store.GetRepositoryByName(ctx, name)
	if err != nil {
		return "", err
	}
	return repo.ID, nil
}

func (r storeJobResolver) ResolveRepoNameByID(ctx context.Context, id string) (string, error) {
	repo, err := r.store.GetRepository(ctx, id)
	if err != nil {
		return "", err
	}
	return repo.Name, nil
}

func registerJobYAMLOperations(api huma.API, s *Server) {
	huma.Register(api, huma.Operation{
		OperationID:   "importJobYAML",
		Method:        http.MethodPost,
		Path:          apiPrefix + "/jobs/import-yaml",
		Summary:       "Import a Job YAML document",
		Tags:          []string{"jobs"},
		DefaultStatus: http.StatusCreated,
		MaxBodyBytes:  MaxRequestBodyBytes,
	}, s.importJobYAML)
	huma.Register(api, huma.Operation{
		OperationID: "getJobYAML",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/jobs/{id}/yaml",
		Summary:     "Render a stored job as canonical YAML",
		Tags:        []string{"jobs"},
	}, s.getJobYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "updateJobYAML",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/jobs/{id}/yaml",
		Summary:      "Update a stored job from a Job YAML document",
		Tags:         []string{"jobs"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateJobYAML)
	huma.Register(api, huma.Operation{
		OperationID:  "formatJobYAML",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/jobs/format-yaml",
		Summary:      "Validate and format a Job YAML document offline",
		Tags:         []string{"jobs"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.formatJobYAML)
}

func (s *Server) importJobYAML(ctx context.Context, in *importJobYAMLInput) (*jobOutput, error) {
	if strings.TrimSpace(in.Body.YAML) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	compiled, err := job.CompileYAML(ctx, in.Body.YAML, storeJobResolver{store: s.store})
	if err != nil {
		return nil, jobYAMLCompileError(err)
	}
	schedule := scheduleFromJobOn(compiled.On)
	created, err := s.store.CreateJob(ctx, store.CreateJobParams{
		Name:       compiled.Name,
		Mode:       store.JobModeGraph,
		Definition: compiled.DefinitionMap(),
		Hooks:      compiled.HooksMap(),
		Schedule:   schedule,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &jobOutput{Body: toJobResponse(created)}, nil
}

func (s *Server) updateJobYAML(ctx context.Context, in *updateJobYAMLInput) (*jobOutput, error) {
	current, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("job", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Body.YAML) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	compiled, err := job.CompileYAML(ctx, in.Body.YAML, storeJobResolver{store: s.store})
	if err != nil {
		return nil, jobYAMLCompileError(err)
	}
	schedule := scheduleFromJobOn(compiled.On)
	if schedule == nil {
		schedule = &store.Schedule{Enabled: false}
	}
	name := compiled.Name
	mode := store.JobModeGraph
	definition := compiled.DefinitionMap()
	hooks := compiled.HooksMap()
	updated, err := s.store.UpdateJob(ctx, in.ID, store.UpdateJobParams{
		Name:       &name,
		Mode:       &mode,
		Definition: &definition,
		Hooks:      &hooks,
		Schedule:   schedule,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.notifyScheduleReload(ctx)
	return &jobOutput{Body: toJobResponse(updated)}, nil
}

func (s *Server) formatJobYAML(_ context.Context, in *formatJobYAMLInput) (*jobYAMLOutput, error) {
	if strings.TrimSpace(in.Body.YAML) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	formatted, err := job.FormatYAML(in.Body.YAML)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid job YAML: " + err.Error())
	}
	return &jobYAMLOutput{Body: jobYAMLResponse{YAML: string(formatted)}}, nil
}

func jobYAMLCompileError(err error) error {
	message := "invalid job YAML: " + err.Error()
	if errors.Is(err, store.ErrNotFound) {
		message = "job YAML references an unknown backup, repository or hook: " + err.Error()
	}
	return huma.Error400BadRequest(message)
}

func (s *Server) getJobYAML(ctx context.Context, in *jobIDInput) (*jobYAMLOutput, error) {
	stored, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	// Read-only YAML serialization strips inline HTTP secret fields and
	// reduces inline URLs to scheme://host without mutating stored rows.
	sanitizedStored := *stored
	if sanitized, ok := redactInlineHTTPSecrets(stored.Definition).(map[string]any); ok {
		sanitizedStored.Definition = sanitized
	}
	if sanitized, ok := redactInlineHTTPSecrets(stored.Hooks).(map[string]any); ok {
		sanitizedStored.Hooks = sanitized
	}
	compiled, err := compiledJobFromStored(&sanitizedStored)
	if err != nil {
		return nil, huma.Error400BadRequest("job cannot be rendered as YAML: " + err.Error())
	}
	rendered, err := job.RenderYAML(ctx, compiled, storeJobResolver{store: s.store})
	if err != nil {
		message := "job cannot be rendered as YAML: " + err.Error()
		if errors.Is(err, store.ErrNotFound) {
			message = "job YAML references a deleted backup or hook: " + err.Error()
		}
		return nil, huma.Error400BadRequest(message)
	}
	sanitized, sanitizeErr := sanitizeJobYAMLInlineHTTPURLs(rendered)
	if sanitizeErr != nil {
		return nil, huma.Error400BadRequest("job YAML could not be sanitized")
	}
	return &jobYAMLOutput{Body: jobYAMLResponse{YAML: sanitized}}, nil
}

// sanitizeJobYAMLInlineHTTPURLs reduces inline http.url values in the read-only
// Job YAML export to scheme://host so path/query tokens never leak. Stored
// definitions and execution inputs remain untouched.
func sanitizeJobYAMLInlineHTTPURLs(raw []byte) (string, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return "", err
	}
	changed := false
	var walk func(node *yaml.Node)
	walk = func(node *yaml.Node) {
		if node == nil {
			return
		}
		if node.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(node.Content); i += 2 {
				key := node.Content[i]
				value := node.Content[i+1]
				if key != nil && key.Kind == yaml.ScalarNode && key.Value == "http" &&
					value != nil && value.Kind == yaml.MappingNode {
					for j := 0; j+1 < len(value.Content); j += 2 {
						hk := value.Content[j]
						hv := value.Content[j+1]
						if hk != nil && hk.Kind == yaml.ScalarNode && hk.Value == "url" &&
							hv != nil && hv.Kind == yaml.ScalarNode {
							safe := sanitizeInlineHTTPURL(hv.Value)
							if safe != hv.Value {
								hv.Value = safe
								changed = true
							}
						}
					}
				}
				walk(value)
			}
			return
		}
		for _, child := range node.Content {
			walk(child)
		}
	}
	walk(&document)
	if !changed {
		return string(raw), nil
	}
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return "", err
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return buffer.String(), nil
}

func scheduleFromJobOn(on *job.JobOn) *store.Schedule {
	if on == nil {
		return nil
	}
	overlap := store.ScheduleOverlapPolicy(strings.TrimSpace(on.Overlap))
	if overlap == "" {
		overlap = store.ScheduleOverlapSkip
	}
	return &store.Schedule{
		Enabled:       true,
		CronExpr:      strings.TrimSpace(on.Cron),
		Timezone:      strings.TrimSpace(on.Timezone),
		OverlapPolicy: overlap,
	}
}

func compiledJobFromStored(stored *store.Job) (*job.CompiledJob, error) {
	if stored == nil {
		return nil, errors.New("job is nil")
	}
	raw, err := json.Marshal(stored.Definition)
	if err != nil {
		return nil, err
	}
	definition, err := job.ParseDefinition(raw)
	if err != nil {
		return nil, err
	}
	compiled, err := job.NewCompiledJobFromDefinition(stored.Name, definition)
	if err != nil {
		return nil, err
	}
	compiled.Hooks = job.HooksFromMap(stored.Hooks)
	if strings.TrimSpace(stored.Schedule.CronExpr) != "" || stored.Schedule.Active() {
		timezone := strings.TrimSpace(stored.Schedule.Timezone)
		overlap := strings.TrimSpace(string(stored.Schedule.OverlapPolicy))
		compiled.On = &job.JobOn{
			Cron:     strings.TrimSpace(stored.Schedule.CronExpr),
			Timezone: timezone,
			Overlap:  overlap,
		}
	}
	return compiled, nil
}
