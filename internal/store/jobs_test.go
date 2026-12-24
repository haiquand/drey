package store

import (
	"context"
	"errors"
	"testing"
)

func TestJobCRUDAndValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()

	graph := createTestJob(t, s, "graph-prod")
	if graph.Mode != JobModeGraph {
		t.Fatalf("Mode = %q, want graph", graph.Mode)
	}
	if graph.ManagedBy != DefaultManagedBy {
		t.Fatalf("ManagedBy = %q, want %q", graph.ManagedBy, DefaultManagedBy)
	}
	if graph.Definition["nodes"] == nil || graph.Hooks == nil {
		t.Fatalf("JSON fields were not populated: %+v", graph)
	}
	if graph.CreatedAt.IsZero() || graph.UpdatedAt.IsZero() {
		t.Fatal("job timestamps must be set")
	}

	stages, err := s.CreateJob(ctx, CreateJobParams{
		Name:       "stages-prod",
		Mode:       JobModeStages,
		Definition: map[string]any{"stages": []any{"backup", "check"}},
		ManagedBy:  "gitops",
	})
	if err != nil {
		t.Fatalf("CreateJob(stages) error = %v", err)
	}
	if stages.Mode != JobModeStages || stages.ManagedBy != "gitops" {
		t.Fatalf("stages job = %+v", stages)
	}

	get, err := s.GetJob(ctx, graph.ID)
	if err != nil || get.Name != "graph-prod" {
		t.Fatalf("GetJob() = %+v, %v", get, err)
	}
	byName, err := s.GetJobByName(ctx, "  graph-prod  ")
	if err != nil || byName.ID != graph.ID {
		t.Fatalf("GetJobByName() = %+v, %v", byName, err)
	}
	list, err := s.ListJobs(ctx)
	if err != nil {
		t.Fatalf("ListJobs() error = %v", err)
	}
	if len(list) != 2 || list[0].Name != "graph-prod" || list[1].Name != "stages-prod" {
		t.Fatalf("ListJobs() = %+v, want name order", list)
	}

	updatedName := "graph-prod-v2"
	updatedMode := JobModeStages
	updatedDefinition := map[string]any{"stages": []any{"backup"}}
	updatedHooks := map[string]any{"on_failure": []any{"notify"}}
	updatedManagedBy := "ui"
	updated, err := s.UpdateJob(ctx, graph.ID, UpdateJobParams{
		Name:       &updatedName,
		Mode:       &updatedMode,
		Definition: &updatedDefinition,
		Hooks:      &updatedHooks,
		ManagedBy:  &updatedManagedBy,
	})
	if err != nil {
		t.Fatalf("UpdateJob() error = %v", err)
	}
	if updated.Name != updatedName || updated.Mode != updatedMode || updated.ManagedBy != updatedManagedBy {
		t.Fatalf("updated job = %+v", updated)
	}
	if updated.Definition["stages"] == nil || updated.Hooks["on_failure"] == nil {
		t.Fatalf("updated JSON fields = definition %+v hooks %+v", updated.Definition, updated.Hooks)
	}

	if err := s.DeleteJob(ctx, stages.ID); err != nil {
		t.Fatalf("DeleteJob() error = %v", err)
	}
	if _, err := s.GetJob(ctx, stages.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJob(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteJob(ctx, stages.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteJob(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestJobValidationAndConflicts(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.CreateJob(ctx, CreateJobParams{
		Name: "bad-mode", Mode: "dag",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJob(bad mode) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateJob(ctx, CreateJobParams{
		Name: "  ", Mode: JobModeGraph,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJob(empty name) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateJob(ctx, CreateJobParams{
		Name: "bad-json", Mode: JobModeGraph,
		Definition: map[string]any{"": "empty key"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateJob(empty JSON key) error = %v, want ErrInvalid", err)
	}
	createTestJob(t, s, "taken")
	if _, err := s.CreateJob(ctx, CreateJobParams{
		Name: "taken", Mode: JobModeGraph,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateJob(duplicate) error = %v, want ErrConflict", err)
	}
}
