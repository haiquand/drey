package store

import (
	"context"
	"testing"
)

func createTestJob(t *testing.T, s *Store, name string) *Job {
	t.Helper()
	job, err := s.CreateJob(context.Background(), CreateJobParams{
		Name: name,
		Mode: JobModeGraph,
		Definition: map[string]any{
			"nodes": []any{map[string]any{"id": "backup", "action": "backup"}},
		},
		Hooks: map[string]any{"on_success": []any{}},
	})
	if err != nil {
		t.Fatalf("CreateJob(%q) error = %v", name, err)
	}
	return job
}

// createTestSchedule attaches an enabled embedded cron schedule to job
// and returns the refreshed row. The name argument is kept for call-site
// readability now that schedules are embedded rather than named rows.
func createTestSchedule(t *testing.T, s *Store, job *Job, _ string) *Job {
	t.Helper()
	schedule := Schedule{
		Enabled:   true,
		CronExpr:  "0 2 * * *",
		Timezone:  "Europe/Berlin",
		NextRunAt: nil,
		LastRunAt: nil,
	}
	updated, err := s.UpdateJob(context.Background(), job.ID, UpdateJobParams{Schedule: &schedule})
	if err != nil {
		t.Fatalf("attach job schedule error = %v", err)
	}
	return updated
}

func createTestJobRun(t *testing.T, s *Store, job *Job, schedule *Job, trigger JobRunTrigger) *JobRun {
	t.Helper()
	params := CreateJobRunParams{Trigger: trigger}
	if job != nil {
		params.JobID = &job.ID
	}
	if schedule != nil {
		params.ScheduleID = &schedule.ID
	}
	run, err := s.CreateJobRun(context.Background(), params)
	if err != nil {
		t.Fatalf("CreateJobRun(%q) error = %v", trigger, err)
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
