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

// createTestSchedule attaches an enabled embedded cron schedule to procedure
// and returns the refreshed row. The name argument is kept for call-site
// readability now that schedules are embedded rather than named rows.
func createTestSchedule(t *testing.T, s *Store, procedure *Procedure, _ string) *Procedure {
	t.Helper()
	schedule := Schedule{
		Enabled:   true,
		CronExpr:  "0 2 * * *",
		Timezone:  "Europe/Berlin",
		NextRunAt: nil,
		LastRunAt: nil,
	}
	updated, err := s.UpdateProcedure(context.Background(), procedure.ID, UpdateProcedureParams{Schedule: &schedule})
	if err != nil {
		t.Fatalf("attach procedure schedule error = %v", err)
	}
	return updated
}

func createTestProcedureRun(t *testing.T, s *Store, procedure *Procedure, schedule *Procedure, trigger ProcedureRunTrigger) *ProcedureRun {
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
