package store

import (
	"context"
	"testing"
)

func createTestProcedure(t *testing.T, s *Store, name string) *Procedure {
	t.Helper()
	procedure, err := s.CreateProcedure(context.Background(), CreateProcedureParams{
		Name: name,
		Mode: ProcedureModeGraph,
		Definition: map[string]any{
			"nodes": []any{map[string]any{"id": "backup", "action": "backup"}},
		},
		Hooks: map[string]any{"on_success": []any{}},
	})
	if err != nil {
		t.Fatalf("CreateProcedure(%q) error = %v", name, err)
	}
	return procedure
}

func createTestSchedule(t *testing.T, s *Store, procedure *Procedure, name string) *Schedule {
	t.Helper()
	schedule, err := s.CreateSchedule(context.Background(), CreateScheduleParams{
		Name:        name,
		ProcedureID: procedure.ID,
		CronExpr:    "0 2 * * *",
		Timezone:    "Europe/Berlin",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateSchedule(%q) error = %v", name, err)
	}
	return schedule
}

func createTestProcedureRun(t *testing.T, s *Store, procedure *Procedure, schedule *Schedule, trigger ProcedureRunTrigger) *ProcedureRun {
	t.Helper()
	params := CreateProcedureRunParams{Trigger: trigger}
	if procedure != nil {
		params.ProcedureID = &procedure.ID
	}
	if schedule != nil {
		params.ScheduleID = &schedule.ID
	}
	run, err := s.CreateProcedureRun(context.Background(), params)
	if err != nil {
		t.Fatalf("CreateProcedureRun(%q) error = %v", trigger, err)
	}
	return run
}

func createTestHook(t *testing.T, s *Store, name string, secret []byte) *Hook {
	t.Helper()
	hook, err := s.CreateHook(context.Background(), CreateHookParams{
		Name:    name,
		Type:    HookTypeHTTP,
		Config:  map[string]any{"url": "https://hooks.example/" + name},
		Secret:  secret,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateHook(%q) error = %v", name, err)
	}
	return hook
}
