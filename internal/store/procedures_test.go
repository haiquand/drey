package store

import (
	"context"
	"errors"
	"testing"
)

func TestProcedureCRUDAndValidation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	graph := createTestProcedure(t, s, "graph-prod")
	if graph.Mode != ProcedureModeGraph {
		t.Fatalf("Mode = %q, want graph", graph.Mode)
	}
	if graph.ManagedBy != DefaultManagedBy {
		t.Fatalf("ManagedBy = %q, want %q", graph.ManagedBy, DefaultManagedBy)
	}
	if graph.Definition["nodes"] == nil || graph.Hooks == nil {
		t.Fatalf("JSON fields were not populated: %+v", graph)
	}
	if graph.CreatedAt.IsZero() || graph.UpdatedAt.IsZero() {
		t.Fatal("procedure timestamps must be set")
	}

	stages, err := s.CreateProcedure(ctx, CreateProcedureParams{
		Name:       "stages-prod",
		Mode:       ProcedureModeStages,
		Definition: map[string]any{"stages": []any{"backup", "check"}},
		ManagedBy:  "gitops",
	})
	if err != nil {
		t.Fatalf("CreateProcedure(stages) error = %v", err)
	}
	if stages.Mode != ProcedureModeStages || stages.ManagedBy != "gitops" {
		t.Fatalf("stages procedure = %+v", stages)
	}

	get, err := s.GetProcedure(ctx, graph.ID)
	if err != nil || get.Name != "graph-prod" {
		t.Fatalf("GetProcedure() = %+v, %v", get, err)
	}
	byName, err := s.GetProcedureByName(ctx, "  graph-prod  ")
	if err != nil || byName.ID != graph.ID {
		t.Fatalf("GetProcedureByName() = %+v, %v", byName, err)
	}
	list, err := s.ListProcedures(ctx)
	if err != nil {
		t.Fatalf("ListProcedures() error = %v", err)
	}
	if len(list) != 2 || list[0].Name != "graph-prod" || list[1].Name != "stages-prod" {
		t.Fatalf("ListProcedures() = %+v, want name order", list)
	}

	updatedName := "graph-prod-v2"
	updatedMode := ProcedureModeStages
	updatedDefinition := map[string]any{"stages": []any{"backup"}}
	updatedHooks := map[string]any{"on_failure": []any{"notify"}}
	updatedManagedBy := "ui"
	updated, err := s.UpdateProcedure(ctx, graph.ID, UpdateProcedureParams{
		Name:       &updatedName,
		Mode:       &updatedMode,
		Definition: &updatedDefinition,
		Hooks:      &updatedHooks,
		ManagedBy:  &updatedManagedBy,
	})
	if err != nil {
		t.Fatalf("UpdateProcedure() error = %v", err)
	}
	if updated.Name != updatedName || updated.Mode != updatedMode || updated.ManagedBy != updatedManagedBy {
		t.Fatalf("updated procedure = %+v", updated)
	}
	if updated.Definition["stages"] == nil || updated.Hooks["on_failure"] == nil {
		t.Fatalf("updated JSON fields = definition %+v hooks %+v", updated.Definition, updated.Hooks)
	}

	if err := s.DeleteProcedure(ctx, stages.ID); err != nil {
		t.Fatalf("DeleteProcedure() error = %v", err)
	}
	if _, err := s.GetProcedure(ctx, stages.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProcedure(deleted) error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteProcedure(ctx, stages.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteProcedure(deleted) error = %v, want ErrNotFound", err)
	}
}

func TestProcedureValidationAndConflicts(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.CreateProcedure(ctx, CreateProcedureParams{
		Name: "bad-mode", Mode: "dag",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedure(bad mode) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateProcedure(ctx, CreateProcedureParams{
		Name: "  ", Mode: ProcedureModeGraph,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedure(empty name) error = %v, want ErrInvalid", err)
	}
	if _, err := s.CreateProcedure(ctx, CreateProcedureParams{
		Name: "bad-json", Mode: ProcedureModeGraph,
		Definition: map[string]any{"": "empty key"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateProcedure(empty JSON key) error = %v, want ErrInvalid", err)
	}
	createTestProcedure(t, s, "taken")
	if _, err := s.CreateProcedure(ctx, CreateProcedureParams{
		Name: "taken", Mode: ProcedureModeGraph,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateProcedure(duplicate) error = %v, want ErrConflict", err)
	}
}
