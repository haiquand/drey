package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/store"
)

type importJobYAMLRequest struct {
	YAML string `json:"yaml" doc:"Job YAML document (schema version 1)"`
}

type importJobYAMLInput struct{ Body importJobYAMLRequest }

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
}

func (s *Server) importJobYAML(ctx context.Context, in *importJobYAMLInput) (*jobOutput, error) {
	if strings.TrimSpace(in.Body.YAML) == "" {
		return nil, huma.Error400BadRequest("yaml must not be empty")
	}
	compiled, err := job.CompileYAML(ctx, in.Body.YAML, storeJobResolver{store: s.store})
	if err != nil {
		message := "invalid job YAML: " + err.Error()
		if errors.Is(err, store.ErrNotFound) {
			message = "job YAML references an unknown backup or hook: " + err.Error()
		}
		return nil, huma.Error400BadRequest(message)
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

func (s *Server) getJobYAML(ctx context.Context, in *jobIDInput) (*jobYAMLOutput, error) {
	stored, err := s.store.GetJob(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	compiled, err := compiledJobFromStored(stored)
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
	return &jobYAMLOutput{Body: jobYAMLResponse{YAML: string(rendered)}}, nil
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
	compiled.Hooks = job.HookListsFromMap(stored.Hooks)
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
