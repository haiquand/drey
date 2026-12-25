package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestWave1AImplListAllSnapshotsAggregationAndFilters(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repoA := env.createRepositoryViaStore("snap-list-a", "/srv/restic/snap-a", "pass-a")
	repoB := env.createRepositoryViaStore("snap-list-b", "/srv/restic/snap-b", "pass-b")
	source, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "snap-source", Paths: []string{"/data"},
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "snap-backup", RepoID: repoA.ID, SourceID: source.ID, Sources: source.Paths,
		Retention: map[string]any{
			"keep_last": 3, "keep_daily": 7, "keep_weekly": 4, "keep_monthly": 2, "keep_yearly": 1,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	olderRun, err := env.store.CreateRun(ctx, store.CreateRunParams{
		BackupID: &backup.ID, RepoID: repoA.ID, Operation: "backup", StartedAt: base,
	})
	if err != nil {
		t.Fatal(err)
	}
	newerRun, err := env.store.CreateRun(ctx, store.CreateRunParams{
		BackupID: &backup.ID, RepoID: repoA.ID, Operation: "backup", StartedAt: base.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []*store.Run{olderRun, newerRun} {
		if _, err := env.store.FinishRun(ctx, run.ID, store.FinishRunParams{
			Status: store.RunStatusCompleted, SnapshotID: "snap-run-1",
		}); err != nil {
			t.Fatal(err)
		}
	}

	env.restic.snapshotsFn = func(_ context.Context, repo core.Repository, _ core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		switch repo.Location {
		case repoA.Location:
			return &core.SnapshotsResult{Snapshots: []core.Snapshot{
				{ID: "snap-ext-1", ShortID: "ext1", Time: base.Add(48 * time.Hour), Tags: []string{"external"}},
				{ID: "snap-run-1", ShortID: "run1", Time: base.Add(24 * time.Hour), Summary: &core.BackupSummary{
					TotalFilesProcessed: 10, TotalBytesProcessed: 100, FilesNew: 3, FilesChanged: 2,
				}},
			}}, nil
		case repoB.Location:
			return &core.SnapshotsResult{Snapshots: []core.Snapshot{
				{ID: "snap-b-1", ShortID: "repb", Time: base, Summary: &core.BackupSummary{
					TotalFilesProcessed: 1, TotalBytesProcessed: 2,
				}},
			}}, nil
		default:
			return &core.SnapshotsResult{}, nil
		}
	}

	rec := env.request(http.MethodGet, "/api/v1/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	var body allSnapshotsResponse
	decodeBody(t, rec, &body)
	if body.Total != 3 || body.Page != 1 || body.Limit != 20 || len(body.Items) != 3 || len(body.OfflineRepos) != 0 {
		t.Fatalf("list snapshots body = %+v", body)
	}
	// Newest first: external Oct3, run Oct2, repoB Oct1.
	external := body.Items[0]
	if external.ID != "snap-ext-1" || external.Origin != "external" ||
		external.BackupID != "" || external.BackupName != "" || external.SourceName != "" ||
		external.RetentionSummary != "" || external.RunID != "" || external.RepoID != repoA.ID ||
		external.RepoName != repoA.Name || external.Tags == nil || len(external.Tags) != 1 ||
		external.Files != 0 || external.SizeBytes != 0 || external.Added != 0 ||
		external.Modified != 0 || external.Deleted != 0 {
		t.Fatalf("external snapshot item = %+v", external)
	}
	runItem := body.Items[1]
	if runItem.ID != "snap-run-1" || runItem.Origin != "drey" ||
		runItem.RunID != newerRun.ID || runItem.BackupID != backup.ID ||
		runItem.BackupName != backup.Name || runItem.SourceName != source.Name ||
		runItem.RetentionSummary != "last 3 · 7d · 4w · 2m · 1y" ||
		runItem.Tags == nil || len(runItem.Tags) != 0 ||
		runItem.Files != 10 || runItem.SizeBytes != 100 || runItem.Added != 3 ||
		runItem.Modified != 2 || runItem.Deleted != 0 {
		t.Fatalf("linked snapshot item = %+v", runItem)
	}
	repoBItem := body.Items[2]
	if repoBItem.ID != "snap-b-1" || repoBItem.RepoID != repoB.ID ||
		repoBItem.Origin != "external" || repoBItem.Tags == nil || len(repoBItem.Tags) != 0 {
		t.Fatalf("repoB item = %+v", repoBItem)
	}

	// backup_id filter keeps only items linked to that backup.
	filtered := env.request(http.MethodGet, "/api/v1/snapshots?backup_id="+backup.ID, nil)
	if filtered.Code != http.StatusOK {
		t.Fatalf("filtered status = %d: %s", filtered.Code, filtered.Body.String())
	}
	var filteredBody allSnapshotsResponse
	decodeBody(t, filtered, &filteredBody)
	if filteredBody.Total != 1 || len(filteredBody.Items) != 1 || filteredBody.Items[0].ID != "snap-run-1" {
		t.Fatalf("filtered snapshots = %+v", filteredBody)
	}
	// page=1 limit=2 then page=2 limit=2.
	page2 := env.request(http.MethodGet, "/api/v1/snapshots?page=2&limit=2", nil)
	if page2.Code != http.StatusOK {
		t.Fatalf("page2 status = %d: %s", page2.Code, page2.Body.String())
	}
	var pageBody allSnapshotsResponse
	decodeBody(t, page2, &pageBody)
	if pageBody.Total != 3 || pageBody.Page != 2 || pageBody.Limit != 2 ||
		len(pageBody.Items) != 1 || pageBody.Items[0].ID != "snap-b-1" {
		t.Fatalf("paged snapshots = %+v", pageBody)
	}
	// repo_id filter narrows to one repository.
	repoOnly := env.request(http.MethodGet, "/api/v1/snapshots?repo_id="+repoB.ID, nil)
	if repoOnly.Code != http.StatusOK {
		t.Fatalf("repo filter status = %d: %s", repoOnly.Code, repoOnly.Body.String())
	}
	var repoOnlyBody allSnapshotsResponse
	decodeBody(t, repoOnly, &repoOnlyBody)
	if repoOnlyBody.Total != 1 || repoOnlyBody.Items[0].ID != "snap-b-1" {
		t.Fatalf("repo-filtered snapshots = %+v", repoOnlyBody)
	}

	// Invalid query values -> 400; unknown ids -> 404.
	for _, query := range []string{
		"page=0", "page=-1", "page=abc", "limit=0", "limit=101",
		"page=9223372036854775807&limit=2",
		"page=9223372036854775807",
		"page=461168601842738792&limit=20",
	} {
		if got := env.request(http.MethodGet, "/api/v1/snapshots?"+query, nil).Code; got != http.StatusBadRequest {
			t.Fatalf("query %s status = %d, want 400", query, got)
		}
	}
	if got := env.request(http.MethodGet, "/api/v1/snapshots?repo_id=missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repo status = %d, want 404", got)
	}
	if got := env.request(http.MethodGet, "/api/v1/snapshots?backup_id=missing", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown backup status = %d, want 404", got)
	}
}

func TestWave1AImplSnapshotSourceNamePinnedAndFallback(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	srcDirA := t.TempDir()
	srcDirB := t.TempDir()
	repo := env.createRepositoryViaStore("pin-repo", "/srv/restic/pin", "pass-pin")
	sourceA, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "source-alpha", Paths: []string{srcDirA},
	})
	if err != nil {
		t.Fatal(err)
	}
	sourceB, err := env.store.CreateSource(ctx, store.CreateSourceParams{
		Name: "source-beta", Paths: []string{srcDirB},
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, store.CreateBackupParams{
		Name: "pin-backup", RepoID: repo.ID, SourceID: sourceA.ID, Sources: sourceA.Paths,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start first backup run through the API so startBackup snapshots source-alpha.
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var snapSeq atomic.Int32
	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		id := "snap-pin-1"
		if snapSeq.Add(1) == 2 {
			id = "snap-pin-2"
		}
		return &core.BackupResult{
			CommandResult: core.CommandResult{RunID: opts.RunID, Operation: core.OperationBackup, Status: core.StatusCompleted, ExitCode: 0},
			SnapshotID:    id,
		}, nil
	}
	rec1 := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("startBackup(1) status = %d: %s", rec1.Code, rec1.Body.String())
	}
	var run1 runResponse
	decodeBody(t, rec1, &run1)
	env.waitForRunStatus(run1.ID, store.RunStatusCompleted, 5*time.Second)
	storedRun1, err := env.store.GetRun(ctx, run1.ID)
	if err != nil || storedRun1.SourceName != "source-alpha" {
		t.Fatalf("run1 SourceName = %+v, %v, want source-alpha", storedRun1, err)
	}

	// Switch the backup to source-beta AND rename source-alpha.
	renamedAlpha := "source-alpha-renamed"
	if _, err := env.store.UpdateSource(ctx, sourceA.ID, store.UpdateSourceParams{Name: &renamedAlpha}); err != nil {
		t.Fatal(err)
	}
	backup, err = env.store.UpdateBackup(ctx, backup.ID, store.UpdateBackupParams{
		SourceID: &sourceB.ID,
		Sources:  &sourceB.Paths,
	})
	if err != nil {
		t.Fatal(err)
	}

	rec2 := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("startBackup(2) status = %d: %s", rec2.Code, rec2.Body.String())
	}
	var run2 runResponse
	decodeBody(t, rec2, &run2)
	env.waitForRunStatus(run2.ID, store.RunStatusCompleted, 5*time.Second)
	storedRun2, err := env.store.GetRun(ctx, run2.ID)
	if err != nil || storedRun2.SourceName != "source-beta" {
		t.Fatalf("run2 SourceName = %+v, %v, want source-beta", storedRun2, err)
	}

	// A legacy run with empty SourceName must fall back to dynamic lookup.
	legacyRun, err := env.store.CreateRun(ctx, store.CreateRunParams{
		BackupID: &backup.ID, RepoID: repo.ID, Operation: "backup", StartedAt: base.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.FinishRun(ctx, legacyRun.ID, store.FinishRunParams{
		Status: store.RunStatusCompleted, SnapshotID: "snap-pin-legacy",
	}); err != nil {
		t.Fatal(err)
	}

	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{
			{ID: "snap-pin-2", ShortID: "pin2", Time: base.Add(2 * time.Hour)},
			{ID: "snap-pin-1", ShortID: "pin1", Time: base.Add(time.Hour)},
			{ID: "snap-pin-legacy", ShortID: "leg1", Time: base},
		}}, nil
	}
	env.server.invalidateSnapshots(repo.ID)

	rec := env.request(http.MethodGet, "/api/v1/snapshots?repo_id="+repo.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	var body allSnapshotsResponse
	decodeBody(t, rec, &body)
	got := map[string]string{}
	for _, item := range body.Items {
		got[item.ID] = item.SourceName
	}
	if got["snap-pin-1"] != "source-alpha" {
		t.Fatalf("historical snap-pin-1 source_name = %q, want source-alpha", got["snap-pin-1"])
	}
	if got["snap-pin-2"] != "source-beta" {
		t.Fatalf("new snap-pin-2 source_name = %q, want source-beta", got["snap-pin-2"])
	}
	if got["snap-pin-legacy"] != "source-beta" {
		t.Fatalf("legacy empty-source_name fallback = %q, want source-beta", got["snap-pin-legacy"])
	}
}

func TestWave1AImplListAllSnapshotsOfflineIsolationAndPanic(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const repoBPassword = "offline-repo-secret"
	repoA := env.createRepositoryViaStore("snap-online", "/srv/restic/online", "pass-a")
	repoB := env.createRepositoryViaStore("snap-offline", "/srv/restic/offline", repoBPassword)
	env.restic.snapshotsFn = func(_ context.Context, repo core.Repository, _ core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		switch repo.Location {
		case repoA.Location:
			return &core.SnapshotsResult{Snapshots: []core.Snapshot{{
				ID: "online-snap", ShortID: "online", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			}}}, nil
		case repoB.Location:
			return nil, errors.New("restic snapshots failed: wrong password " + repoBPassword)
		default:
			return &core.SnapshotsResult{}, nil
		}
	}
	rec := env.request(http.MethodGet, "/api/v1/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("offline list status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), repoBPassword) {
		t.Fatalf("offline list leaks password: %s", rec.Body.String())
	}
	var body allSnapshotsResponse
	decodeBody(t, rec, &body)
	if body.Total != 1 || len(body.Items) != 1 || body.Items[0].RepoID != repoA.ID {
		t.Fatalf("online items = %+v", body.Items)
	}
	if len(body.OfflineRepos) != 1 || body.OfflineRepos[0].RepoID != repoB.ID ||
		body.OfflineRepos[0].RepoName != repoB.Name || !strings.Contains(body.OfflineRepos[0].Error, "***") {
		t.Fatalf("offline repos = %+v", body.OfflineRepos)
	}

	panicEnv := newTestEnv(t)
	const panicPassword = "panic-repo-secret"
	panicRepo := panicEnv.createRepositoryViaStore("snap-panic", "/srv/restic/panic", panicPassword)
	panicEnv.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		panic("snapshot panic with " + panicPassword)
	}
	panicRec := panicEnv.request(http.MethodGet, "/api/v1/snapshots", nil)
	if panicRec.Code != http.StatusOK {
		t.Fatalf("panic list status = %d: %s", panicRec.Code, panicRec.Body.String())
	}
	if strings.Contains(panicRec.Body.String(), panicPassword) {
		t.Fatalf("panic list leaks secret: %s", panicRec.Body.String())
	}
	var panicBody allSnapshotsResponse
	decodeBody(t, panicRec, &panicBody)
	if len(panicBody.OfflineRepos) != 1 || panicBody.OfflineRepos[0].RepoID != panicRepo.ID ||
		panicBody.OfflineRepos[0].Error != "snapshot listing failed" {
		t.Fatalf("panic offline repos = %+v", panicBody.OfflineRepos)
	}
}

func TestWave1AImplCheckRepositorySuccessLogStatusAndAudit(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	const (
		repoPass = "check-repo-password"
		restPass = "check-rest-password"
	)
	repository, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "check-rest", Type: store.RepoTypeREST, Location: "rest:https://restic.example.com/check",
		Origin: store.RepoOriginAttach, Password: []byte(repoPass),
		RestUsername: "check-user", RestPassword: []byte(restPass),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.restic.checkFn = func(_ context.Context, repo core.Repository, opts core.CheckOptions) (*core.CheckResult, error) {
		return &core.CheckResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationCheck, Status: core.StatusCompleted,
			ExitCode: 0, Output: "check ok\n",
		}}, nil
	}
	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/check", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("check status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var run runResponse
	decodeBody(t, rec, &run)
	if run.Operation != string(core.OperationCheck) || run.Status != string(store.RunStatusCompleted) ||
		run.ExitCode == nil || *run.ExitCode != 0 || run.Error != "" || run.RepoID != repository.ID {
		t.Fatalf("check response = %+v", run)
	}
	env.restic.mu.Lock()
	checkCalls := append([]core.CheckOptions(nil), env.restic.checkCalls...)
	checkRepos := append([]core.Repository(nil), env.restic.checkRepos...)
	env.restic.mu.Unlock()
	if len(checkCalls) != 1 || checkCalls[0].RunID != run.ID || checkCalls[0].ReadDataSubset != "10%" {
		t.Fatalf("check calls = %+v", checkCalls)
	}
	if len(checkRepos) != 1 || !wave1aImplEnvContains(checkRepos[0].Env, "RESTIC_REST_USERNAME=check-user") ||
		!wave1aImplEnvContains(checkRepos[0].Env, "RESTIC_REST_PASSWORD="+restPass) {
		t.Fatalf("check restic env = %+v", checkRepos)
	}
	logRec := env.request(http.MethodGet, "/api/v1/runs/"+run.ID+"/log", nil)
	if logRec.Code != http.StatusOK {
		t.Fatalf("run log status = %d: %s", logRec.Code, logRec.Body.String())
	}
	var logBody runLogResponse
	decodeBody(t, logRec, &logBody)
	if !logBody.Available || logBody.Content != "check ok\n" {
		t.Fatalf("run log = %+v", logBody)
	}
	stored, err := env.store.GetRepository(ctx, repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" || stored.LastCheckedAt == nil {
		t.Fatalf("repository health after check = %+v", stored)
	}
	audits, err := env.store.ListAudits(ctx, store.AuditFilter{Action: "repo.check", Limit: 10})
	if err != nil || len(audits) != 1 || audits[0].ResourceID != repository.ID {
		t.Fatalf("repo.check audits = %+v, %v", audits, err)
	}
}

func TestWave1AImplCheckRepositorySubsetValidationAndFailures(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repository := env.createRepositoryViaStore("check-validation", "/srv/restic/check-val", "check-password")
	// Custom subset accepted.
	env.restic.checkFn = func(_ context.Context, _ core.Repository, opts core.CheckOptions) (*core.CheckResult, error) {
		return &core.CheckResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationCheck, Status: core.StatusCompleted,
		}}, nil
	}
	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/check", map[string]any{"subset": "25%"})
	if rec.Code != http.StatusOK {
		t.Fatalf("custom subset status = %d: %s", rec.Code, rec.Body.String())
	}
	env.restic.mu.Lock()
	if len(env.restic.checkCalls) != 1 || env.restic.checkCalls[0].ReadDataSubset != "25%" {
		t.Fatalf("custom subset calls = %+v", env.restic.checkCalls)
	}
	env.restic.mu.Unlock()
	for _, subset := range []string{"0%", "101%", "10", "-1%", "abc", "010%"} {
		if got := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/check", map[string]any{"subset": subset}); got.Code != http.StatusBadRequest {
			t.Fatalf("subset %q status = %d, want 400: %s", subset, got.Code, got.Body.String())
		}
	}
	if got := env.request(http.MethodPost, "/api/v1/repos/missing/check", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repo check status = %d, want 404", got)
	}

	// Failure with secrets and long output is persisted sanitized/truncated.
	const (
		repoPass = "check-password"
		restPass = "check-rest-secret-failure"
	)
	restRepo, err := env.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "check-fail-rest", Type: store.RepoTypeREST, Location: "rest:https://restic.example.com/fail",
		Origin: store.RepoOriginAttach, Password: []byte(repoPass),
		RestUsername: "fail-user", RestPassword: []byte(restPass),
	})
	if err != nil {
		t.Fatal(err)
	}
	longDetail := strings.Repeat("x", 700)
	env.restic.checkFn = func(_ context.Context, _ core.Repository, opts core.CheckOptions) (*core.CheckResult, error) {
		return &core.CheckResult{CommandResult: core.CommandResult{
			RunID: opts.RunID, Operation: core.OperationCheck, Status: core.StatusFailed,
			ExitCode: 1, Output: "failure log " + repoPass + " " + restPass,
		}}, errors.New("restic check failed " + repoPass + " " + restPass + " " + longDetail)
	}
	failRec := env.request(http.MethodPost, "/api/v1/repos/"+restRepo.ID+"/check", nil)
	if failRec.Code != http.StatusOK {
		t.Fatalf("failed check status = %d, want 200: %s", failRec.Code, failRec.Body.String())
	}
	if strings.Contains(failRec.Body.String(), repoPass) || strings.Contains(failRec.Body.String(), restPass) {
		t.Fatalf("failed check response leaks secrets: %s", failRec.Body.String())
	}
	var failed runResponse
	decodeBody(t, failRec, &failed)
	if failed.Status != string(store.RunStatusFailed) || failed.ExitCode == nil || *failed.ExitCode != 1 ||
		!strings.Contains(failed.Error, "***") {
		t.Fatalf("failed check run = %+v", failed)
	}
	logRec := env.request(http.MethodGet, "/api/v1/runs/"+failed.ID+"/log", nil)
	var logBody runLogResponse
	decodeBody(t, logRec, &logBody)
	if !logBody.Available || strings.Contains(logBody.Content, repoPass) || strings.Contains(logBody.Content, restPass) ||
		!strings.Contains(logBody.Content, "***") {
		t.Fatalf("failed check log = %+v", logBody)
	}
	stored, _ := env.store.GetRepository(ctx, restRepo.ID)
	if stored.LastStatus != store.RepoHealthUnreachable || stored.LastError == "" ||
		len(stored.LastError) > maxRepositoryLastErrorLen ||
		strings.Contains(stored.LastError, repoPass) || strings.Contains(stored.LastError, restPass) {
		t.Fatalf("repository health after failed check = %+v", stored)
	}

	// Panics are contained, sanitized and still finish the run.
	panicEnv := newTestEnv(t)
	const panicRest = "panic-check-rest-secret"
	panicRepo, err := panicEnv.store.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "check-panic", Type: store.RepoTypeREST, Location: "rest:https://restic.example.com/panic",
		Origin: store.RepoOriginAttach, Password: []byte("panic-repo-pass"),
		RestUsername: "panic-user", RestPassword: []byte(panicRest),
	})
	if err != nil {
		t.Fatal(err)
	}
	panicEnv.restic.checkFn = func(context.Context, core.Repository, core.CheckOptions) (*core.CheckResult, error) {
		panic("check panic with " + panicRest)
	}
	panicRec := panicEnv.request(http.MethodPost, "/api/v1/repos/"+panicRepo.ID+"/check", nil)
	if panicRec.Code != http.StatusOK {
		t.Fatalf("panic check status = %d, want 200: %s", panicRec.Code, panicRec.Body.String())
	}
	if strings.Contains(panicRec.Body.String(), panicRest) {
		t.Fatalf("panic check leaks secret: %s", panicRec.Body.String())
	}
	var panicRun runResponse
	decodeBody(t, panicRec, &panicRun)
	if panicRun.Status != string(store.RunStatusFailed) || !strings.Contains(panicRun.Error, "***") {
		t.Fatalf("panic check run = %+v", panicRun)
	}
	panicStored, _ := panicEnv.store.GetRepository(ctx, panicRepo.ID)
	if panicStored.LastStatus != store.RepoHealthUnreachable || strings.Contains(panicStored.LastError, panicRest) {
		t.Fatalf("panic check repo health = %+v", panicStored)
	}
}

func TestWave1AImplPassiveRepositoryStatusAndSilentRefresh(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	const password = "passive-secret-password"
	repository := env.createRepositoryViaStore("passive-repo", "/srv/restic/passive", password)
	base := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	env.restic.snapshotsOut = &core.SnapshotsResult{Snapshots: []core.Snapshot{
		{ID: "snap-1", ShortID: "s1", Time: base, Summary: &core.BackupSummary{TotalBytesProcessed: 100}},
		{ID: "snap-2", ShortID: "s2", Time: base.Add(time.Hour), Summary: &core.BackupSummary{TotalBytesProcessed: 200}},
	}}
	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list repo snapshots status = %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := env.store.GetRepository(ctx, repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" ||
		stored.SnapshotCount != 2 || stored.UsedBytes != 300 || stored.LastCheckedAt == nil {
		t.Fatalf("repository health after successful snapshots = %+v", stored)
	}
	firstCheckedAt := *stored.LastCheckedAt

	// Background/direct refresh failure updates status but keeps cached data.
	longErr := errors.New("snapshots failed wrong password " + password + " " + strings.Repeat("y", 700))
	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		return nil, longErr
	}
	env.server.RefreshCachedSnapshots(ctx)
	entry, ok := env.server.SnapshotCache().Get(repository.ID)
	if !ok || entry.Count != 2 || len(entry.Snapshots) != 2 {
		t.Fatalf("cache lost after refresh failure: %+v, %v", entry, ok)
	}
	stored, _ = env.store.GetRepository(ctx, repository.ID)
	if stored.LastStatus != store.RepoHealthUnreachable || stored.LastError == "" ||
		len(stored.LastError) > maxRepositoryLastErrorLen ||
		strings.Contains(stored.LastError, password) || stored.LastCheckedAt == nil ||
		stored.LastCheckedAt.Before(firstCheckedAt) {
		t.Fatalf("repository health after failed refresh = %+v", stored)
	}

	// Next refresh success updates both cache and status.
	env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{
			{ID: "snap-new", ShortID: "new", Time: base.Add(2 * time.Hour), Summary: &core.BackupSummary{TotalBytesProcessed: 500}},
		}}, nil
	}
	env.server.RefreshCachedSnapshots(ctx)
	entry, ok = env.server.SnapshotCache().Get(repository.ID)
	if !ok || entry.Count != 1 || entry.Latest == nil || entry.Latest.ID != "snap-new" {
		t.Fatalf("cache after successful refresh = %+v, %v", entry, ok)
	}
	stored, _ = env.store.GetRepository(ctx, repository.ID)
	if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" ||
		stored.SnapshotCount != 1 || stored.UsedBytes != 500 {
		t.Fatalf("repository health after successful refresh = %+v", stored)
	}
}

func TestWave1AImplSnapshotRefreshRecoversPanicsAndStopsOnClose(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ctx := context.Background()
	repoGood := env.createRepositoryViaStore("refresh-good", "/srv/restic/good", "p")
	repoPanic := env.createRepositoryViaStore("refresh-panic", "/srv/restic/refresh-panic", "p")
	// Prime both cache entries.
	env.restic.snapshotsFn = func(_ context.Context, repo core.Repository, _ core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		if repo.Location == repoPanic.Location {
			return &core.SnapshotsResult{Snapshots: []core.Snapshot{{ID: "old-panic", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}}, nil
		}
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{ID: "old-good", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}}, nil
	}
	for _, id := range []string{repoGood.ID, repoPanic.ID} {
		if rec := env.request(http.MethodGet, "/api/v1/repos/"+id+"/snapshots", nil); rec.Code != http.StatusOK {
			t.Fatalf("prime %s status = %d", id, rec.Code)
		}
	}
	env.restic.snapshotsFn = func(_ context.Context, repo core.Repository, _ core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		if repo.Location == repoPanic.Location {
			panic("refresh panic must be recovered")
		}
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{ID: "new-good", Time: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)}}}, nil
	}
	env.server.RefreshCachedSnapshots(ctx)
	entry, ok := env.server.SnapshotCache().Get(repoGood.ID)
	if !ok || entry.Latest == nil || entry.Latest.ID != "new-good" {
		t.Fatalf("good repo cache after panic refresh = %+v, %v", entry, ok)
	}

	// Background loop with short interval runs and stops on Close.
	bgEnv := newTestEnv(t, func(cfg *Config) { cfg.SnapshotRefreshInterval = 15 * time.Millisecond })
	bgRepo := bgEnv.createRepositoryViaStore("refresh-bg", "/srv/restic/bg", "p")
	var calls atomic.Int32
	bgEnv.restic.snapshotsFn = func(_ context.Context, _ core.Repository, _ core.SnapshotsOptions) (*core.SnapshotsResult, error) {
		calls.Add(1)
		return &core.SnapshotsResult{Snapshots: []core.Snapshot{{ID: "bg", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}}, nil
	}
	if rec := bgEnv.request(http.MethodGet, "/api/v1/repos/"+bgRepo.ID+"/snapshots", nil); rec.Code != http.StatusOK {
		t.Fatalf("prime bg status = %d", rec.Code)
	}
	before := calls.Load()
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() <= before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if calls.Load() <= before {
		t.Fatal("background refresh did not run")
	}
	bgEnv.server.Close()
	afterClose := calls.Load()
	time.Sleep(100 * time.Millisecond)
	if got := calls.Load(); got != afterClose {
		t.Fatalf("background refresh ran after Close: %d -> %d", afterClose, got)
	}
}

func TestWave1AImplCanceledOperationsPreserveRepositoryHealth(t *testing.T) {
	t.Parallel()
	seedHealthy := func(t *testing.T, env *testEnv, repoID string) time.Time {
		t.Helper()
		ctx := context.Background()
		status := store.RepoHealthHealthy
		empty := ""
		checkedAt := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
		if _, err := env.store.UpdateRepositoryStatus(ctx, repoID, store.UpdateRepositoryStatusParams{
			LastStatus: &status, LastError: &empty, LastCheckedAt: &checkedAt,
		}); err != nil {
			t.Fatal(err)
		}
		return checkedAt
	}

	t.Run("snapshot list error context canceled", func(t *testing.T) {
		env := newTestEnv(t)
		repo := env.createRepositoryViaStore("cancel-list", "/srv/restic/cancel-list", "p")
		checkedAt := seedHealthy(t, env, repo.ID)
		env.restic.snapshotsFn = func(context.Context, core.Repository, core.SnapshotsOptions) (*core.SnapshotsResult, error) {
			return nil, context.Canceled
		}
		rec := env.request(http.MethodGet, "/api/v1/repos/"+repo.ID+"/snapshots", nil)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("canceled list status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
		stored, err := env.store.GetRepository(context.Background(), repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" ||
			stored.LastCheckedAt == nil || !stored.LastCheckedAt.Equal(checkedAt) {
			t.Fatalf("canceled list changed repository health: %+v", stored)
		}
	})

	t.Run("check request context canceled", func(t *testing.T) {
		env := newTestEnv(t)
		repo := env.createRepositoryViaStore("cancel-check", "/srv/restic/cancel-check", "p")
		checkedAt := seedHealthy(t, env, repo.ID)
		ctx, cancel := context.WithCancel(context.Background())
		env.restic.checkFn = func(context.Context, core.Repository, core.CheckOptions) (*core.CheckResult, error) {
			cancel()
			return nil, ctx.Err()
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/repos/"+repo.ID+"/check", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		env.server.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("canceled check status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		var run runResponse
		decodeBody(t, rec, &run)
		if run.Status != string(store.RunStatusCanceled) {
			t.Fatalf("canceled check run status = %q, want canceled", run.Status)
		}
		stored, err := env.store.GetRepository(context.Background(), repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" ||
			stored.LastCheckedAt == nil || !stored.LastCheckedAt.Equal(checkedAt) {
			t.Fatalf("canceled check changed repository health: %+v", stored)
		}
	})

	t.Run("check returns context canceled error", func(t *testing.T) {
		env := newTestEnv(t)
		repo := env.createRepositoryViaStore("cancel-check-err", "/srv/restic/cancel-check-err", "p")
		checkedAt := seedHealthy(t, env, repo.ID)
		env.restic.checkFn = func(context.Context, core.Repository, core.CheckOptions) (*core.CheckResult, error) {
			return nil, context.Canceled
		}
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repo.ID+"/check", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("canceled check error status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		stored, err := env.store.GetRepository(context.Background(), repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.LastStatus != store.RepoHealthHealthy || stored.LastError != "" ||
			stored.LastCheckedAt == nil || !stored.LastCheckedAt.Equal(checkedAt) {
			t.Fatalf("canceled check error changed repository health: %+v", stored)
		}
	})
}
