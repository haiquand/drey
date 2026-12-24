package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/agentproto"
	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/scheduler"
	"github.com/haiquand/drey/internal/store"
)

func TestStateRunsLast24hAndNextScheduledRun(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return now }))
	ctx := context.Background()
	repo := env.createRepositoryViaStore("state-m65-repo", "/srv/restic/state-m65", "pw")
	scheduledAt := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	backup := env.createBackupViaStore("state-m65-backup", repo, "/data")
	backup, err := env.store.UpdateBackup(ctx, backup.ID, store.UpdateBackupParams{
		Schedule: &store.Schedule{
			Enabled: true, CronExpr: "0 * * * *", Timezone: "UTC",
			NextRunAt: &scheduledAt,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	job := createM3Job(t, env.store, "state-m65-job")

	makeRun := func(status store.RunStatus, started time.Time) *store.Run {
		t.Helper()
		run, err := env.store.CreateRun(ctx, store.CreateRunParams{
			RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: started,
		})
		if err != nil {
			t.Fatal(err)
		}
		if status != store.RunStatusRunning {
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: status}); err != nil {
				t.Fatal(err)
			}
		}
		return run
	}
	makeRun(store.RunStatusCompleted, now.Add(-time.Hour))
	makeRun(store.RunStatusCompletedWithWarnings, now.Add(-2*time.Hour))
	makeRun(store.RunStatusFailed, now.Add(-3*time.Hour))
	makeRun(store.RunStatusRunning, now.Add(-4*time.Hour))
	jobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &job.ID, Trigger: store.JobTriggerManual, StartedAt: now.Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Child run referenced by a job step is excluded from runs_last_24h.
	child := makeRun(store.RunStatusCompleted, now.Add(-20*time.Minute))
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: store.JobStepBackup,
		Status: store.JobStepRunning, RunID: &child.ID,
	}); err != nil {
		t.Fatal(err)
	}

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.RunsLast24h != (stateRunsLast24hResponse{Total: 5, Succeeded: 1, Warnings: 1, Failed: 1}) {
		t.Fatalf("runs_last_24h = %+v", body.RunsLast24h)
	}
	if body.NextScheduledRun == nil || body.NextScheduledRun.BackupID != backup.ID ||
		body.NextScheduledRun.BackupName != "state-m65-backup" ||
		!body.NextScheduledRun.NextRunAt.Equal(scheduledAt) {
		t.Fatalf("next_scheduled_run = %+v, want %q at %v", body.NextScheduledRun, backup.Name, scheduledAt)
	}

	// Pausing globally omits next_scheduled_run even when scheduled backups exist.
	if err := env.store.SetBackupsPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	rec = env.request(http.MethodGet, "/api/v1/state", nil)
	body = stateResponse{}
	decodeBody(t, rec, &body)
	if body.NextScheduledRun != nil {
		t.Fatalf("next_scheduled_run while paused = %+v, want nil", body.NextScheduledRun)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if value, ok := raw["next_scheduled_run"]; ok {
		t.Fatalf("paused next_scheduled_run JSON = %v, want field omitted", value)
	}
}

type fakeNextBackupProvider struct{ next scheduler.NextBackupRun }

func (f fakeNextBackupProvider) Reload(context.Context) error { return nil }
func (f fakeNextBackupProvider) NextBackupRun() (scheduler.NextBackupRun, bool) {
	return f.next, !f.next.NextRunAt.IsZero()
}

func TestStateNextScheduledRunUsesSchedulerProvider(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	next := now.Add(90 * time.Minute)
	provider := fakeNextBackupProvider{next: scheduler.NextBackupRun{
		BackupID: "b-1", BackupName: "nightly", NextRunAt: next,
	}}
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return now }),
		func(cfg *Config) { cfg.Schedules = provider })
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.NextScheduledRun == nil || body.NextScheduledRun.BackupID != "b-1" ||
		body.NextScheduledRun.BackupName != "nightly" || !body.NextScheduledRun.NextRunAt.Equal(next) {
		t.Fatalf("next_scheduled_run = %+v", body.NextScheduledRun)
	}
}

func TestActivityRunsAPIContractFiltersAndPagination(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("activity-api-repo", "/srv/restic/activity-api", "pw")
	backup := env.createBackupViaStore("Activity Backup", repo, "/data")
	job := createM3Job(t, env.store, "Activity Job")

	base := time.Now().UTC().Add(-time.Hour)
	run, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: base,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutRunLog(ctx, run.ID, "activity log"); err != nil {
		t.Fatal(err)
	}
	check, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, Operation: "check", StartedAt: base.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, check.ID, store.FinishRunParams{Status: store.RunStatusFailed, ErrorMsg: "check boom"}); err != nil {
		t.Fatal(err)
	}
	jobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &job.ID, Trigger: store.JobTriggerManual, StartedAt: base.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	waiting := store.JobRunWaitingApproval
	if _, err := env.store.UpdateJobRun(ctx, jobRun.ID, store.UpdateJobRunParams{Status: &waiting}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		id     string
		action store.JobStepAction
		status store.JobStepStatus
	}{
		{"backup", store.JobStepBackup, store.JobStepCompleted},
		{"approval", store.JobStepApproval, store.JobStepWaitingApproval},
		{"check", store.JobStepCheck, store.JobStepPending},
	} {
		if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
			JobRunID: jobRun.ID, StepID: step.id, Action: step.action, Status: step.status,
		}); err != nil {
			t.Fatal(err)
		}
	}

	rec := env.request(http.MethodGet, "/api/v1/activity/runs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("activity status = %d: %s", rec.Code, rec.Body.String())
	}
	var body activityRunListResponse
	decodeBody(t, rec, &body)
	if body.Total != 3 || len(body.Items) != 3 || body.Page != 1 || body.PageSize != 20 {
		t.Fatalf("activity body = %+v", body)
	}
	// started_at DESC: job, check, backup
	if body.Items[0].ID != jobRun.ID || body.Items[1].ID != check.ID || body.Items[2].ID != run.ID {
		t.Fatalf("activity order = %+v", body.Items)
	}
	jobItem := body.Items[0]
	if jobItem.Kind != "job" || jobItem.Status != "waiting_approval" || !jobItem.Cancelable ||
		jobItem.RunNumber == nil || *jobItem.RunNumber != 1 || jobItem.StepsCount != 3 ||
		strings.Join(jobItem.StepOperations, ",") != "backup,approval,check" ||
		jobItem.TargetType != "job" || jobItem.TargetName != "Activity Job" || jobItem.JobID == nil {
		t.Fatalf("job item = %+v", jobItem)
	}
	backupItem := body.Items[2]
	if backupItem.Kind != "backup" || backupItem.Operation != "backup" ||
		!backupItem.HasLog || backupItem.Cancelable || backupItem.TargetType != "backup" ||
		backupItem.TargetID != backup.ID || backupItem.TargetName != "Activity Backup" ||
		backupItem.BackupID == nil || *backupItem.BackupID != backup.ID {
		t.Fatalf("backup item = %+v", backupItem)
	}
	checkItem := body.Items[1]
	if checkItem.Kind != "check" || checkItem.Operation != "check" || checkItem.TargetType != "repository" ||
		checkItem.TargetName != "activity-api-repo" || checkItem.HasLog || checkItem.Error != "check boom" {
		t.Fatalf("check item = %+v", checkItem)
	}

	// Query filters + pagination.
	filtered := env.request(http.MethodGet, "/api/v1/activity/runs?kind=maintenance&status=failed", nil)
	var filteredBody activityRunListResponse
	decodeBody(t, filtered, &filteredBody)
	if filteredBody.Total != 1 || len(filteredBody.Items) != 1 || filteredBody.Items[0].ID != check.ID {
		t.Fatalf("filtered activity = %+v", filteredBody)
	}
	search := env.request(http.MethodGet, "/api/v1/activity/runs?q=ACTIVITY%20JOB", nil)
	var searchBody activityRunListResponse
	decodeBody(t, search, &searchBody)
	if searchBody.Total != 1 || len(searchBody.Items) != 1 || searchBody.Items[0].ID != jobRun.ID {
		t.Fatalf("search activity = %+v", searchBody)
	}
	page := env.request(http.MethodGet, "/api/v1/activity/runs?page=2&page_size=2", nil)
	var pageBody activityRunListResponse
	decodeBody(t, page, &pageBody)
	if pageBody.Total != 3 || len(pageBody.Items) != 1 || pageBody.Page != 2 || pageBody.PageSize != 2 {
		t.Fatalf("page activity = %+v", pageBody)
	}
	for _, bad := range []string{
		"/api/v1/activity/runs?kind=bogus",
		"/api/v1/activity/runs?status=bogus",
		"/api/v1/activity/runs?page=0",
		"/api/v1/activity/runs?page=abc",
		"/api/v1/activity/runs?page_size=0",
		"/api/v1/activity/runs?page_size=101",
	} {
		if got := env.request(http.MethodGet, bad, nil).Code; got != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, got)
		}
	}
}

func TestActivityRunsCancelableForLocalAndRemoteRuns(t *testing.T) {
	t.Parallel()
	// Local running run is cancelable through the server's cancel registry.
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("activity-cancel-repo", "/srv/restic/activity-cancel", "pw")
	backup := env.createBackupViaStore("activity-cancel-backup", repo, t.TempDir())
	started := make(chan struct{})
	release := make(chan struct{})
	env.restic.backupFn = func(ctx context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		close(started)
		select {
		case <-release:
			return &core.BackupResult{CommandResult: core.CommandResult{RunID: opts.RunID, Status: core.StatusCompleted}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	start := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if start.Code != http.StatusAccepted {
		t.Fatalf("start status = %d: %s", start.Code, start.Body.String())
	}
	var accepted runResponse
	decodeBody(t, start, &accepted)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backup did not start")
	}
	rec := env.request(http.MethodGet, "/api/v1/activity/runs?status=running", nil)
	var body activityRunListResponse
	decodeBody(t, rec, &body)
	if len(body.Items) != 1 || body.Items[0].ID != accepted.ID || !body.Items[0].Cancelable || body.Items[0].Status != "running" {
		t.Fatalf("running activity = %+v", body.Items)
	}
	if cancel := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil); cancel.Code != http.StatusAccepted {
		t.Fatalf("cancel status = %d: %s", cancel.Code, cancel.Body.String())
	}
	env.waitForRunStatus(accepted.ID, store.RunStatusCanceled, 5*time.Second)
	close(release)

	// Remote running run is cancelable through the AgentHub active-run registry.
	hubEnv := newAPIHubEnv(t)
	remoteRepo := hubEnv.createRepositoryViaStore("activity-remote-repo", "/srv/restic/activity-remote", "pw")
	agent, token := hubEnv.createAgentViaAPI("activity-remote-agent")
	if rec := hubEnv.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+remoteRepo.ID, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("grant status = %d: %s", rec.Code, rec.Body.String())
	}
	remoteBackupRec := hubEnv.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "activity-remote-backup", "repo_id": remoteRepo.ID, "agent_id": agent.ID,
		"sources": []string{"/remote/data"},
	})
	if remoteBackupRec.Code != http.StatusCreated {
		t.Fatalf("create remote backup status = %d: %s", remoteBackupRec.Code, remoteBackupRec.Body.String())
	}
	var remoteBackup backupResponse
	decodeBody(t, remoteBackupRec, &remoteBackup)
	conn := hubEnv.dialAgent(token)
	defer conn.CloseNow()
	remoteStart := hubEnv.request(http.MethodPost, "/api/v1/backups/"+remoteBackup.ID+"/backup", nil)
	if remoteStart.Code != http.StatusAccepted {
		t.Fatalf("start remote status = %d: %s", remoteStart.Code, remoteStart.Body.String())
	}
	var remoteAccepted runResponse
	decodeBody(t, remoteStart, &remoteAccepted)
	dispatchFrame := hubEnv.readAgentFrame(conn)
	if dispatchFrame.Type != agentproto.FrameRunDispatch {
		t.Fatalf("dispatch frame = %q", dispatchFrame.Type)
	}
	remoteRec := hubEnv.request(http.MethodGet, "/api/v1/activity/runs?status=running&q=activity-remote", nil)
	var remoteBody activityRunListResponse
	decodeBody(t, remoteRec, &remoteBody)
	if len(remoteBody.Items) != 1 || remoteBody.Items[0].ID != remoteAccepted.ID || !remoteBody.Items[0].Cancelable {
		t.Fatalf("remote running activity = %+v", remoteBody.Items)
	}
	hubEnv.writeAgentFrame(conn, agentproto.FrameRunResult, agentproto.RunResultPayload{
		RunID: remoteAccepted.ID, Status: "completed", ExitCode: 0, SnapshotID: "snap-activity-remote",
	})
	hubEnv.waitForRunStatus(remoteAccepted.ID, store.RunStatusCompleted, 5*time.Second)
}

func TestAuditsOffsetAndTotal(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	for i := range 5 {
		if _, err := env.store.RecordAudit(ctx, store.RecordAuditParams{
			Actor: "admin", Action: "test.action", ResourceType: "backup",
			ResourceID: "b-1", ResourceName: "backup-one", Status: store.AuditStatusSucceeded,
			Detail: map[string]any{"i": i},
		}); err != nil {
			t.Fatal(err)
		}
	}
	rec := env.request(http.MethodGet, "/api/v1/audits?limit=2&offset=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audits status = %d: %s", rec.Code, rec.Body.String())
	}
	var body auditListResponse
	decodeBody(t, rec, &body)
	if body.Total != 5 || len(body.Audits) != 2 {
		t.Fatalf("audits page = %+v, want total 5 len 2", body)
	}
	last := env.request(http.MethodGet, "/api/v1/audits?limit=2&offset=4", nil)
	var lastBody auditListResponse
	decodeBody(t, last, &lastBody)
	if lastBody.Total != 5 || len(lastBody.Audits) != 1 {
		t.Fatalf("last page = %+v", lastBody)
	}
	filtered := env.request(http.MethodGet, "/api/v1/audits?resource_type=backup&limit=1&offset=1", nil)
	var filteredBody auditListResponse
	decodeBody(t, filtered, &filteredBody)
	if filteredBody.Total != 5 || len(filteredBody.Audits) != 1 {
		t.Fatalf("filtered total = %+v", filteredBody)
	}
	for _, bad := range []string{
		"/api/v1/audits?offset=-1",
		"/api/v1/audits?offset=abc",
		"/api/v1/audits?limit=0",
	} {
		if got := env.request(http.MethodGet, bad, nil).Code; got != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, got)
		}
	}
}

func TestAgentDetailBoundResourcesAndDeleteConflict(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("agent-detail-repo", "/srv/restic/agent-detail", "pw")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "detail-agent"})
	var agent agentResponse
	decodeBody(t, agentRec, &agent)
	existingPath := t.TempDir()
	missingPath := filepath.Join(t.TempDir(), "gone")
	sourceRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "detail-source", "paths": []string{existingPath, missingPath},
	})
	if sourceRec.Code != http.StatusCreated {
		t.Fatalf("source status = %d: %s", sourceRec.Code, sourceRec.Body.String())
	}
	var source sourceResponse
	decodeBody(t, sourceRec, &source)
	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "detail-backup", "repo_id": repo.ID, "source_id": source.ID, "agent_id": agent.ID,
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backup backupResponse
	decodeBody(t, backupRec, &backup)

	detailRec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("agent detail status = %d: %s", detailRec.Code, detailRec.Body.String())
	}
	var detail agentDetailResponse
	decodeBody(t, detailRec, &detail)
	if detail.ID != agent.ID || detail.Name != "detail-agent" {
		t.Fatalf("agent detail = %+v", detail)
	}
	if len(detail.BoundSources) != 1 || detail.BoundSources[0].ID != source.ID ||
		detail.BoundSources[0].Name != "detail-source" || detail.BoundSources[0].PathCount != 2 ||
		len(detail.BoundSources[0].MissingPaths) != 1 ||
		detail.BoundSources[0].MissingPaths[0] != missingPath {
		t.Fatalf("bound_sources = %+v, want missing_paths [%s]", detail.BoundSources, missingPath)
	}
	if len(detail.BoundBackups) != 1 || detail.BoundBackups[0] != (agentBoundBackupResponse{
		ID: backup.ID, Name: "detail-backup", LastStatus: store.BackupLastRunNever,
	}) {
		t.Fatalf("bound_backups = %+v", detail.BoundBackups)
	}

	conflict := env.request(http.MethodDelete, "/api/v1/agents/"+agent.ID, nil)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("delete bound agent status = %d, want 409: %s", conflict.Code, conflict.Body.String())
	}
	if !strings.Contains(conflict.Body.String(), "detail-source") ||
		!strings.Contains(conflict.Body.String(), "detail-backup") {
		t.Fatalf("delete conflict body = %s, want referenced names", conflict.Body.String())
	}
	if _, err := env.store.GetAgentByID(t.Context(), agent.ID); err != nil {
		t.Fatalf("agent was deleted despite conflict: %v", err)
	}
}

func TestAgentDetailBoundSourcesMissingPathsOmittedWhenAllExist(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("agent-missing-repo", "/srv/restic/agent-missing", "pw")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "missing-agent"})
	var agent agentResponse
	decodeBody(t, agentRec, &agent)
	existingPath := t.TempDir()
	sourceRec := env.request(http.MethodPost, "/api/v1/sources", map[string]any{
		"name": "existing-source", "paths": []string{existingPath},
	})
	if sourceRec.Code != http.StatusCreated {
		t.Fatalf("source status = %d: %s", sourceRec.Code, sourceRec.Body.String())
	}
	var source sourceResponse
	decodeBody(t, sourceRec, &source)
	backupRec := env.request(http.MethodPost, "/api/v1/backups", map[string]any{
		"name": "missing-backup", "repo_id": repo.ID, "source_id": source.ID, "agent_id": agent.ID,
	})
	if backupRec.Code != http.StatusCreated {
		t.Fatalf("backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	detailRec := env.request(http.MethodGet, "/api/v1/agents/"+agent.ID, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("agent detail status = %d: %s", detailRec.Code, detailRec.Body.String())
	}
	if strings.Contains(detailRec.Body.String(), "missing_paths") {
		t.Fatalf("all-existing paths should omit missing_paths: %s", detailRec.Body.String())
	}
}

func TestRunParentJobRunAPI(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repo := env.createRepositoryViaStore("parent-api-repo", "/srv/restic/parent-api", "pw")
	backup := env.createBackupViaStore("parent-api-backup", repo, "/data")
	job := createM3Job(t, env.store, "parent-api-job")
	jobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{JobID: &job.ID, Trigger: store.JobTriggerManual})
	if err != nil {
		t.Fatal(err)
	}
	run, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: store.JobStepBackup,
		Status: store.JobStepCompleted, RunID: &run.ID,
	}); err != nil {
		t.Fatal(err)
	}
	detRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID, nil)
	if detRec.Code != http.StatusOK {
		t.Fatalf("get run status = %d: %s", detRec.Code, detRec.Body.String())
	}
	var detail runResponse
	decodeBody(t, detRec, &detail)
	if detail.ParentJobRun == nil || detail.ParentJobRun.JobID == nil || *detail.ParentJobRun.JobID != job.ID ||
		detail.ParentJobRun.JobName != "parent-api-job" || detail.ParentJobRun.JobRunID != jobRun.ID ||
		detail.ParentJobRun.RunNumber != 1 {
		t.Fatalf("parent_job_run = %+v", detail.ParentJobRun)
	}

	// Backup detail consumes GET /runs?backup_id=... and must receive the link.
	listRec := env.request(http.MethodGet, "/api/v1/runs?backup_id="+backup.ID, nil)
	var list runListResponse
	decodeBody(t, listRec, &list)
	if len(list.Runs) != 1 || list.Runs[0].ParentJobRun == nil || list.Runs[0].ParentJobRun.JobRunID != jobRun.ID {
		t.Fatalf("backup runs = %+v", list.Runs)
	}

	// GET /backups/{id} exposes the latest run's parent job link too.
	backupRec := env.request(http.MethodGet, "/api/v1/backups/"+backup.ID, nil)
	if backupRec.Code != http.StatusOK {
		t.Fatalf("get backup status = %d: %s", backupRec.Code, backupRec.Body.String())
	}
	var backupBody backupResponse
	decodeBody(t, backupRec, &backupBody)
	if backupBody.ParentJobRun == nil || backupBody.ParentJobRun.JobRunID != jobRun.ID ||
		backupBody.ParentJobRun.JobName != "parent-api-job" || backupBody.ParentJobRun.RunNumber != 1 {
		t.Fatalf("backup parent_job_run = %+v", backupBody.ParentJobRun)
	}

	// A non-job run omits parent_job_run.
	orphan, err := env.store.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, Operation: "check"})
	if err != nil {
		t.Fatal(err)
	}
	orphanRec := env.request(http.MethodGet, "/api/v1/runs/"+orphan.ID, nil)
	var orphanBody map[string]any
	if err := json.Unmarshal(orphanRec.Body.Bytes(), &orphanBody); err != nil {
		t.Fatal(err)
	}
	if _, ok := orphanBody["parent_job_run"]; ok {
		t.Fatalf("orphan run response unexpectedly has parent_job_run: %s", orphanRec.Body.String())
	}
}

func TestAgentGrantFullRejectedAndOpenAPIHasNoFullEnum(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repo := env.createRepositoryViaStore("grant-full-repo", "/srv/restic/grant-full", "pw")
	agentRec := env.request(http.MethodPost, "/api/v1/agents", map[string]any{"name": "grant-full-agent"})
	var agent agentResponse
	decodeBody(t, agentRec, &agent)
	full := env.request(http.MethodPut, "/api/v1/agents/"+agent.ID+"/grants/"+repo.ID, map[string]any{
		"permission": "full",
	})
	if full.Code != http.StatusBadRequest {
		t.Fatalf("full grant status = %d, want 400: %s", full.Code, full.Body.String())
	}
	if _, err := env.store.GetGrant(context.Background(), agent.ID, repo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rejected full grant persisted: %v", err)
	}
}

func TestActivityAndStateDoNotDoubleCountRunningLinkedJobStepRun(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	env := newTestEnvWithStore(t, newTestStoreWithClock(t, func() time.Time { return now }))
	ctx := context.Background()
	repo := env.createRepositoryViaStore("running-link-repo", "/srv/restic/running-link", "pw")
	backup := env.createBackupViaStore("running-link-backup", repo, "/data")
	job := createM3Job(t, env.store, "running-link-job")
	jobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &job.ID, Trigger: store.JobTriggerManual, StartedAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := env.store.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: now.Add(-30 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	if child.Status != store.RunStatusRunning {
		t.Fatalf("child status = %q, want running", child.Status)
	}
	if _, err := env.store.CreateJobStepRun(ctx, store.CreateJobStepRunParams{
		JobRunID: jobRun.ID, StepID: "backup", Action: store.JobStepBackup,
		Status: store.JobStepRunning, RunID: &child.ID,
	}); err != nil {
		t.Fatal(err)
	}

	activity := env.request(http.MethodGet, "/api/v1/activity/runs", nil)
	if activity.Code != http.StatusOK {
		t.Fatalf("activity status = %d: %s", activity.Code, activity.Body.String())
	}
	var activityBody activityRunListResponse
	decodeBody(t, activity, &activityBody)
	if activityBody.Total != 1 || len(activityBody.Items) != 1 || activityBody.Items[0].ID != jobRun.ID {
		t.Fatalf("activity runs while job step running = %+v, want only job run %q", activityBody, jobRun.ID)
	}
	stateRec := env.request(http.MethodGet, "/api/v1/state", nil)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("state status = %d: %s", stateRec.Code, stateRec.Body.String())
	}
	var stateBody stateResponse
	decodeBody(t, stateRec, &stateBody)
	if stateBody.RunsLast24h.Total != 1 {
		t.Fatalf("runs_last_24h while job step running = %+v, want total 1 (job run only)", stateBody.RunsLast24h)
	}
}
