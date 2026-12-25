package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/store"
)

func TestGetStateEmpty(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	raw := rec.Body.String()
	for _, want := range []string{`"repositories":[]`, `"backups":[]`, `"recent_runs":[]`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("empty state must serialize %s, got %s", want, raw)
		}
	}

	var body stateResponse
	decodeBody(t, rec, &body)
	if body.Version.Component != "drey-server" || body.Version.Version != "test-version" || body.Version.GoVersion == "" {
		t.Fatalf("version = %+v", body.Version)
	}
	if body.Counts != (stateCountsResponse{}) {
		t.Fatalf("counts = %+v, want all zeros", body.Counts)
	}
}

func TestGetStatePopulatedMasksPasswordsAndCounts(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := t.Context()

	const (
		secretA = "super-secret-repo-pw-alpha"
		secretB = "super-secret-repo-pw-beta"
	)
	repoA := env.createRepositoryViaStore("alpha", "/srv/restic/alpha", secretA)
	repoB := env.createRepositoryViaStore("beta", "/srv/restic/beta", secretB)
	backupA := env.createBackupViaStore("daily-alpha", repoA, "/data/alpha")
	_ = env.createBackupViaStore("daily-beta", repoB, "/data/beta")

	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	const totalRuns = 22
	var newestID, oldestID string
	for i := range totalRuns {
		run, err := env.store.CreateRun(ctx, store.CreateRunParams{
			RepoID:    repoA.ID,
			BackupID:  &backupA.ID,
			Operation: "backup",
			StartedAt: base.Add(time.Duration(i) * time.Minute),
		})
		if err != nil {
			t.Fatalf("CreateRun(%d) error = %v", i, err)
		}
		if i == 0 {
			oldestID = run.ID
		}
		if i == totalRuns-1 {
			newestID = run.ID
		}
		switch {
		case i < 2:
			// Leave 2 runs in running state.
		case i < 5:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusInterrupted, ErrorMsg: "crashed"}); err != nil {
				t.Fatalf("FinishRun(interrupted) error = %v", err)
			}
		case i < 9:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusFailed, ErrorMsg: "boom"}); err != nil {
				t.Fatalf("FinishRun(failed) error = %v", err)
			}
		default:
			if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{Status: store.RunStatusCompleted}); err != nil {
				t.Fatalf("FinishRun(completed) error = %v", err)
			}
		}
	}

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	raw := rec.Body.String()
	for _, secret := range []string{secretA, secretB} {
		if strings.Contains(raw, secret) {
			t.Fatalf("state response leaked plaintext repository password %q", secret)
		}
	}

	var body stateResponse
	decodeBody(t, rec, &body)
	if len(body.Repositories) != 2 {
		t.Fatalf("repositories len = %d, want 2", len(body.Repositories))
	}
	for _, repo := range body.Repositories {
		if repo.Password != maskedPassword {
			t.Fatalf("repo %q password = %q, want %q", repo.Name, repo.Password, maskedPassword)
		}
	}
	if len(body.Backups) != 2 {
		t.Fatalf("backups len = %d, want 2", len(body.Backups))
	}
	if len(body.RecentRuns) != stateRecentRunsLimit {
		t.Fatalf("recent_runs len = %d, want %d", len(body.RecentRuns), stateRecentRunsLimit)
	}
	if body.RecentRuns[0].ID != newestID {
		t.Fatalf("recent_runs[0].ID = %q, want newest %q", body.RecentRuns[0].ID, newestID)
	}
	for _, r := range body.RecentRuns {
		if r.ID == oldestID {
			t.Fatalf("oldest run %q should have been truncated past recent limit %d", oldestID, stateRecentRunsLimit)
		}
	}

	wantCounts := stateCountsResponse{
		Repos:       2,
		Backups:     2,
		Runs:        totalRuns,
		Running:     2,
		Interrupted: 3,
		Failed:      4,
	}
	if body.Counts != wantCounts {
		t.Fatalf("counts = %+v, want %+v", body.Counts, wantCounts)
	}
}

func TestGetStateIncludesDefaultRepoDir(t *testing.T) {
	t.Parallel()
	const repoDir = "/var/lib/drey/restic-repos"
	env := newTestEnv(t, func(cfg *Config) { cfg.RepoDir = repoDir })
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.DefaultRepoDir != repoDir {
		t.Fatalf("default_repo_dir = %q, want %q", body.DefaultRepoDir, repoDir)
	}
	if body.DefaultSourceDir != "/" {
		t.Fatalf("default_source_dir = %q, want /", body.DefaultSourceDir)
	}
}

func TestGetStateIncludesDefaultSourceDir(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t, func(cfg *Config) { cfg.DefaultSourceDir = "/sources" })
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.DefaultSourceDir != "/sources" {
		t.Fatalf("default_source_dir = %q, want /sources", body.DefaultSourceDir)
	}
}

func TestGetStateRequiresOwnerAuth(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)

	if rec := env.request(http.MethodGet, "/api/v1/state", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", "wrong-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}
	if rec := env.requestWithToken(http.MethodGet, "/api/v1/state", ownerToken); rec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", rec.Code)
	}
}

func TestGetStateDefaultTimezone(t *testing.T) {
	env := newTestEnv(t)
	t.Setenv("TZ", "America/New_York")
	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	if body.DefaultTimezone != "America/New_York" {
		t.Fatalf("default_timezone = %q, want America/New_York", body.DefaultTimezone)
	}

	t.Setenv("TZ", "Not/A_Real_Zone")
	rec = env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback status = %d: %s", rec.Code, rec.Body.String())
	}
	decodeBody(t, rec, &body)
	if want := time.Local.String(); body.DefaultTimezone != want {
		t.Fatalf("fallback default_timezone = %q, want %q", body.DefaultTimezone, want)
	}

	for _, tz := range []string{"", "Local"} {
		t.Setenv("TZ", tz)
		rec = env.request(http.MethodGet, "/api/v1/state", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("TZ=%q status = %d: %s", tz, rec.Code, rec.Body.String())
		}
		decodeBody(t, rec, &body)
		if want := time.Local.String(); body.DefaultTimezone != want {
			t.Fatalf("TZ=%q default_timezone = %q, want %q", tz, body.DefaultTimezone, want)
		}
	}
}

func TestGetStateRecentIssuesSummary(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := t.Context()
	repo := env.createRepositoryViaStore("issues-repo", "/srv/restic/issues", "pw")
	backup := env.createBackupViaStore("nightly-backup", repo, "/data")
	job := createM3Job(t, env.store, "nightly-job")
	base := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)

	failedRun, err := env.store.CreateRun(ctx, store.CreateRunParams{
		BackupID: &backup.ID, RepoID: repo.ID, Operation: "backup", StartedAt: base,
	})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := env.store.FinishRun(ctx, failedRun.ID, store.FinishRunParams{
		Status: store.RunStatusFailed, ErrorMsg: "disk full",
	}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	failedJobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &job.ID, Trigger: store.JobTriggerManual, StartedAt: base.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateJobRun(failed) error = %v", err)
	}
	if _, err := env.store.FinishJobRun(ctx, failedJobRun.ID, store.FinishJobRunParams{
		Status: store.JobRunFailed, ErrorMsg: "step failed",
	}); err != nil {
		t.Fatalf("FinishJobRun(failed) error = %v", err)
	}

	warnJobRun, err := env.store.CreateJobRun(ctx, store.CreateJobRunParams{
		JobID: &job.ID, Trigger: store.JobTriggerSchedule, StartedAt: base.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("CreateJobRun(warning) error = %v", err)
	}
	if _, err := env.store.AppendJobRunWarnings(ctx, warnJobRun.ID, store.JobRunWarning{
		HookID: "hook-1", HookName: "notify", Trigger: "on_success",
		StatusCode: 500, Message: "hook returned HTTP 500", At: base.Add(2*time.Minute + time.Second),
	}); err != nil {
		t.Fatalf("AppendJobRunWarnings() error = %v", err)
	}
	if _, err := env.store.FinishJobRun(ctx, warnJobRun.ID, store.FinishJobRunParams{
		Status: store.JobRunCompletedWithWarnings,
	}); err != nil {
		t.Fatalf("FinishJobRun(warning) error = %v", err)
	}

	rec := env.request(http.MethodGet, "/api/v1/state", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body stateResponse
	decodeBody(t, rec, &body)
	byID := make(map[string]stateIssueResponse, len(body.RecentIssues))
	for _, issue := range body.RecentIssues {
		byID[issue.ID] = issue
	}

	backupIssue, ok := byID[failedRun.ID]
	if !ok {
		t.Fatalf("failed backup run missing from recent_issues: %+v", body.RecentIssues)
	}
	if backupIssue.Kind != "backup" || backupIssue.Name != "nightly-backup" ||
		backupIssue.Status != string(store.RunStatusFailed) || backupIssue.Operation != "backup" ||
		backupIssue.Message != "disk full" || backupIssue.Timestamp.IsZero() {
		t.Fatalf("backup issue = %+v", backupIssue)
	}

	failedIssue, ok := byID[failedJobRun.ID]
	if !ok {
		t.Fatalf("failed job run missing from recent_issues: %+v", body.RecentIssues)
	}
	if failedIssue.Kind != "job" || failedIssue.Name != "nightly-job" ||
		failedIssue.Status != string(store.JobRunFailed) || failedIssue.Message != "step failed" {
		t.Fatalf("failed job issue = %+v", failedIssue)
	}

	warnIssue, ok := byID[warnJobRun.ID]
	if !ok {
		t.Fatalf("warning job run missing from recent_issues: %+v", body.RecentIssues)
	}
	if warnIssue.Kind != "job" || warnIssue.Name != "nightly-job" ||
		warnIssue.Status != string(store.JobRunCompletedWithWarnings) ||
		warnIssue.Message != "hook returned HTTP 500" || len(warnIssue.Warnings) != 1 ||
		warnIssue.Warnings[0] != "hook returned HTTP 500" {
		t.Fatalf("warning job issue = %+v", warnIssue)
	}
}
