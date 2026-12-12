package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPlanCreateRoundTrip(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "plan-repo")

	plan, err := s.CreatePlan(ctx, CreatePlanParams{
		Name:     "nightly",
		RepoID:   repository.ID,
		Sources:  []string{"/home/drey/docs", "/home/drey/photos"},
		Excludes: []string{"*.tmp", "**/cache/**"},
		Tags:     []string{"nightly", "auto"},
		Retention: map[string]any{
			"keep_last":   7,
			"keep_daily":  14,
			"keep_within": "30d",
		},
	})
	if err != nil {
		t.Fatalf("CreatePlan() error = %v", err)
	}
	if plan.ID == "" || plan.RepoID != repository.ID {
		t.Fatalf("CreatePlan() = %+v, want id and repo %q", plan, repository.ID)
	}
	if len(plan.Sources) != 2 || plan.Sources[1] != "/home/drey/photos" {
		t.Fatalf("Sources = %v, want the two sources", plan.Sources)
	}
	if len(plan.Excludes) != 2 || plan.Tags[0] != "nightly" {
		t.Fatalf("Excludes/Tags = %v / %v", plan.Excludes, plan.Tags)
	}
	if got := plan.Retention["keep_within"]; got != "30d" {
		t.Fatalf("Retention[keep_within] = %v, want 30d", got)
	}
	if got := plan.Retention["keep_last"]; got != float64(7) {
		t.Fatalf("Retention[keep_last] = %v (%T), want 7", got, got)
	}
	if plan.CreatedAt.IsZero() || plan.UpdatedAt.IsZero() {
		t.Fatal("timestamps must be set")
	}

	got, err := s.GetPlan(ctx, plan.ID)
	if err != nil {
		t.Fatalf("GetPlan() error = %v", err)
	}
	comparePlans(t, got, plan)

	byName, err := s.GetPlanByName(ctx, " nightly ")
	if err != nil {
		t.Fatalf("GetPlanByName() error = %v", err)
	}
	if byName.ID != plan.ID {
		t.Fatalf("GetPlanByName().ID = %q, want %q", byName.ID, plan.ID)
	}
}

func TestPlanDefaults(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "plan-defaults")

	plan, err := s.CreatePlan(ctx, CreatePlanParams{Name: "minimal", RepoID: repository.ID})
	if err != nil {
		t.Fatalf("CreatePlan() error = %v", err)
	}
	if plan.Sources == nil || plan.Excludes == nil || plan.Tags == nil {
		t.Fatalf("nil lists must be normalised to empty: %+v", plan)
	}
	if len(plan.Sources) != 0 || len(plan.Excludes) != 0 || len(plan.Tags) != 0 {
		t.Fatalf("defaults = %v / %v / %v, want empty", plan.Sources, plan.Excludes, plan.Tags)
	}
	if plan.Retention == nil || len(plan.Retention) != 0 {
		t.Fatalf("Retention = %v, want empty object", plan.Retention)
	}

	var rawSources, rawRetention string
	if err := s.db.QueryRowContext(ctx, `SELECT sources, retention FROM plans WHERE id = ?`, plan.ID).
		Scan(&rawSources, &rawRetention); err != nil {
		t.Fatalf("read raw plan error = %v", err)
	}
	if rawSources != "[]" || rawRetention != "{}" {
		t.Fatalf("raw JSON = %q / %q, want [] / {}", rawSources, rawRetention)
	}
}

func TestPlanValidation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "plan-validation")
	valid := CreatePlanParams{Name: "valid", RepoID: repository.ID, Sources: []string{"/data"}}
	if _, err := s.CreatePlan(ctx, valid); err != nil {
		t.Fatalf("CreatePlan(valid) error = %v", err)
	}

	tests := map[string]struct {
		mutate func(*CreatePlanParams)
		want   error
	}{
		"empty name":     {func(p *CreatePlanParams) { p.Name = " " }, ErrInvalid},
		"empty repo":     {func(p *CreatePlanParams) { p.RepoID = "" }, ErrInvalid},
		"unknown repo":   {func(p *CreatePlanParams) { p.RepoID = "missing" }, ErrConflict},
		"blank source":   {func(p *CreatePlanParams) { p.Sources = []string{"/data", "  "} }, ErrInvalid},
		"blank exclude":  {func(p *CreatePlanParams) { p.Excludes = []string{""} }, ErrInvalid},
		"blank tag":      {func(p *CreatePlanParams) { p.Tags = []string{" "} }, ErrInvalid},
		"duplicate name": {func(p *CreatePlanParams) {}, ErrConflict},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			params := valid
			tc.mutate(&params)
			if _, err := s.CreatePlan(ctx, params); !errors.Is(err, tc.want) {
				t.Fatalf("CreatePlan() error = %v, want %v", err, tc.want)
			}
		})
	}

	if _, err := s.GetPlan(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPlan(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetPlanByName(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPlanByName(missing) error = %v, want ErrNotFound", err)
	}
}

func TestPlanList(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	alpha := createTestRepo(t, s, "plan-list-alpha")
	beta := createTestRepo(t, s, "plan-list-beta")

	createTestPlan(t, s, alpha, "b-plan")
	createTestPlan(t, s, alpha, "a-plan")
	createTestPlan(t, s, beta, "c-plan")

	all, err := s.ListPlans(ctx)
	if err != nil {
		t.Fatalf("ListPlans() error = %v", err)
	}
	if len(all) != 3 || all[0].Name != "a-plan" || all[2].Name != "c-plan" {
		t.Fatalf("ListPlans() = %v, want a-plan, b-plan, c-plan", planNames(all))
	}

	alphaPlans, err := s.ListPlansByRepo(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListPlansByRepo() error = %v", err)
	}
	if len(alphaPlans) != 2 || alphaPlans[0].Name != "a-plan" || alphaPlans[1].Name != "b-plan" {
		t.Fatalf("ListPlansByRepo() = %v, want a-plan, b-plan", planNames(alphaPlans))
	}

	none, err := s.ListPlansByRepo(ctx, "missing")
	if err != nil || len(none) != 0 {
		t.Fatalf("ListPlansByRepo(missing) = %v, %v, want empty", planNames(none), err)
	}
}

func TestPlanUpdate(t *testing.T) {
	frozen := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := frozen
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()
	first := createTestRepo(t, s, "plan-update-first")
	second := createTestRepo(t, s, "plan-update-second")
	plan := createTestPlan(t, s, first, "movable")
	clock = frozen.Add(90 * time.Minute)

	name := "renamed"
	sources := []string{"/srv/new"}
	excludes := []string{"*.log"}
	tags := []string{"weekly"}
	retention := map[string]any{"keep_last": 3}
	updated, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{
		Name:      &name,
		RepoID:    &second.ID,
		Sources:   &sources,
		Excludes:  &excludes,
		Tags:      &tags,
		Retention: &retention,
	})
	if err != nil {
		t.Fatalf("UpdatePlan() error = %v", err)
	}
	if updated.Name != name || updated.RepoID != second.ID {
		t.Fatalf("UpdatePlan() = %+v, want renamed plan on second repo", updated)
	}
	if len(updated.Sources) != 1 || updated.Sources[0] != "/srv/new" {
		t.Fatalf("Sources = %v, want [/srv/new]", updated.Sources)
	}
	if len(updated.Excludes) != 1 || updated.Tags[0] != "weekly" {
		t.Fatalf("Excludes/Tags = %v / %v", updated.Excludes, updated.Tags)
	}
	if updated.Retention["keep_last"] != float64(3) {
		t.Fatalf("Retention = %v, want keep_last 3", updated.Retention)
	}
	if !updated.UpdatedAt.Equal(clock) || !updated.CreatedAt.Equal(frozen) {
		t.Fatalf("timestamps = %v/%v, want %v/%v", updated.CreatedAt, updated.UpdatedAt, frozen, clock)
	}

	if _, err := s.UpdatePlan(ctx, "missing", UpdatePlanParams{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdatePlan(missing) error = %v, want ErrNotFound", err)
	}

	createTestPlan(t, s, first, "taken")
	taken := "taken"
	if _, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{Name: &taken}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdatePlan(duplicate) error = %v, want ErrConflict", err)
	}

	blank := " "
	if _, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{Name: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdatePlan(blank) error = %v, want ErrInvalid", err)
	}
	badSources := []string{""}
	if _, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{Sources: &badSources}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdatePlan(blank source) error = %v, want ErrInvalid", err)
	}
	missingRepo := "missing"
	if _, err := s.UpdatePlan(ctx, plan.ID, UpdatePlanParams{RepoID: &missingRepo}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdatePlan(unknown repo) error = %v, want ErrConflict", err)
	}
}

func TestPlanDeletePreservesRuns(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "plan-delete")
	plan := createTestPlan(t, s, repository, "deletable")
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, PlanID: &plan.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	if err := s.DeletePlan(ctx, plan.ID); err != nil {
		t.Fatalf("DeletePlan() error = %v", err)
	}
	if err := s.DeletePlan(ctx, plan.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeletePlan(second) error = %v, want ErrNotFound", err)
	}

	preserved, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() after plan delete error = %v, want preserved run", err)
	}
	if preserved.PlanID != nil {
		t.Fatalf("PlanID = %v, want nil after plan delete", *preserved.PlanID)
	}
	if preserved.RepoID != repository.ID || preserved.Status != RunStatusCompleted {
		t.Fatalf("preserved run = %+v, want repo %q and completed status", preserved, repository.ID)
	}

	// The repository survives and deleting it still cascades runs.
	if _, err := s.GetRepository(ctx, repository.ID); err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetRun(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun() after repository cascade error = %v, want ErrNotFound", err)
	}
}

func comparePlans(t *testing.T, got, want *Plan) {
	t.Helper()
	if got.ID != want.ID || got.Name != want.Name || got.RepoID != want.RepoID {
		t.Fatalf("plan identity = %+v, want %+v", got, want)
	}
	if len(got.Sources) != len(want.Sources) || len(got.Excludes) != len(want.Excludes) || len(got.Tags) != len(want.Tags) {
		t.Fatalf("plan lists = %v / %v / %v, want %v / %v / %v",
			got.Sources, got.Excludes, got.Tags, want.Sources, want.Excludes, want.Tags)
	}
	if len(got.Retention) != len(want.Retention) {
		t.Fatalf("retention = %v, want %v", got.Retention, want.Retention)
	}
}

func planNames(plans []Plan) []string {
	names := make([]string, len(plans))
	for i, plan := range plans {
		names[i] = plan.Name
	}
	return names
}
