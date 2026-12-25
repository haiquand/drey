package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestListSnapshotTree(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("tree-repo", "/srv/restic/tree", "tree-password")
	env.restic.lsOut = []core.TreeNode{
		{Name: "docs", Type: "dir", Path: "/home/drey/docs"},
		{Name: "notes.txt", Type: "file", Path: "/home/drey/docs/notes.txt", Size: 42},
	}
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/tree?path=/home/drey/docs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body snapshotTreeResponse
	decodeBody(t, rec, &body)
	if body.SnapshotID != snapshotID || body.Path != "/home/drey/docs" {
		t.Fatalf("response = %+v", body)
	}
	if len(body.Nodes) != 2 || body.Nodes[1].Name != "notes.txt" {
		t.Fatalf("nodes = %+v", body.Nodes)
	}

	env.restic.mu.Lock()
	calls := append([]core.LsOptions(nil), env.restic.lsCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].SnapshotID != snapshotID || calls[0].Path != "/home/drey/docs" {
		t.Fatalf("ls calls = %+v", calls)
	}

	// Without a path the whole snapshot is listed.
	if got := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/tree", nil); got.Code != http.StatusOK {
		t.Fatalf("no-path status = %d, want 200", got.Code)
	}
}

func TestSnapshotTreeValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("tree-validation", "/srv/restic/treev", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	cases := map[string]string{
		"traversal path":     "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/tree?path=../etc/passwd",
		"nested traversal":   "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/tree?path=/home/../etc",
		"nul in path":        "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/tree?path=/home%00/x",
		"control char path":  "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/tree?path=/home/%01x",
		"traversal snapshot": "/api/v1/repos/" + repository.ID + "/snapshots/..%2fetc/tree",
		"nul snapshot":       "/api/v1/repos/" + repository.ID + "/snapshots/abc%00def/tree",
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodGet, target, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Unknown repository and a sanitized restic failure.
	if got := env.request(http.MethodGet, "/api/v1/repos/missing/snapshots/"+snapshotID+"/tree", nil); got.Code != http.StatusNotFound {
		t.Fatalf("unknown repo status = %d, want 404", got.Code)
	}
	const password = "tree-password"
	env.restic.lsErr = errors.New("restic ls failed: wrong password " + password)
	failed := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/tree", nil)
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("restic failure status = %d, want 502", failed.Code)
	}
	if strings.Contains(failed.Body.String(), password) {
		t.Fatalf("response leaks the password: %s", failed.Body.String())
	}
}

func TestDownloadSnapshotFile(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("download", "/srv/restic/download", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/file?path=/home/drey/docs/notes.txt", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != defaultDumpContent {
		t.Fatalf("body = %q, want the streamed file content", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="notes.txt"` {
		t.Fatalf("Content-Disposition = %q", got)
	}

	env.restic.mu.Lock()
	calls := append([]core.DumpOptions(nil), env.restic.dumpCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].FilePath != "/home/drey/docs/notes.txt" || calls[0].SnapshotID != snapshotID {
		t.Fatalf("dump calls = %+v", calls)
	}
}

func TestDownloadSnapshotDirectoryZip(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("download-zip", "/srv/restic/dlzip", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	rec := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/file?archive=zip&path=/home/drey/docs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q, want application/zip", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="docs.zip"` {
		t.Fatalf("Content-Disposition = %q", got)
	}

	env.restic.mu.Lock()
	calls := append([]core.DumpOptions(nil), env.restic.dumpCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].FilePath != "/home/drey/docs" ||
		calls[0].Archive != "zip" || !calls[0].IsDirectory || calls[0].SnapshotID != snapshotID {
		t.Fatalf("dump calls = %+v", calls)
	}

	root := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/file?archive=zip", nil)
	if root.Code != http.StatusOK {
		t.Fatalf("root status = %d, want 200: %s", root.Code, root.Body.String())
	}
	if got := root.Header().Get("Content-Disposition"); got != `attachment; filename="snapshot-`+snapshotID+`.zip"` {
		t.Fatalf("root Content-Disposition = %q", got)
	}
}

func TestDownloadSnapshotFileSanitizesFilename(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("download-name", "/srv/restic/dlname", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	tests := map[string]struct {
		path string
		want string
	}{
		"quotes and spaces": {`/home/drey/we"ird name.txt`, `attachment; filename="weird name.txt"`},
		"backslash path":    {`/home/drey/dir\evil"name.txt`, `attachment; filename="evilname.txt"`},
		"root path":         {"/", `attachment; filename="download"`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			target := "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=" + urlQueryEscape(tc.path)
			rec := env.request(http.MethodGet, target, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			got := rec.Header().Get("Content-Disposition")
			if got != tc.want {
				t.Fatalf("Content-Disposition = %q, want %q", got, tc.want)
			}
			for _, forbidden := range []string{"\n", "\r", `\`} {
				if strings.Contains(got, forbidden) {
					t.Fatalf("Content-Disposition contains %q: %q", forbidden, got)
				}
			}
		})
	}
}

func TestDownloadSnapshotFileValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("download-validation", "/srv/restic/dlv", "download-password")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	for name, target := range map[string]string{
		"missing path":       "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file",
		"blank path":         "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=%20",
		"traversal path":     "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=../etc/passwd",
		"nul path":           "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=/x%00y",
		"control path":       "/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=/x%01y",
		"traversal snapshot": "/api/v1/repos/" + repository.ID + "/snapshots/..%2fetc/file?path=/x",
	} {
		t.Run(name, func(t *testing.T) {
			if got := env.request(http.MethodGet, target, nil).Code; got != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", got)
			}
		})
	}

	// A restic failure before the first byte yields a clean, sanitized 502.
	env.restic.dumpFn = func(context.Context, core.Repository, core.DumpOptions, io.Writer) error {
		return errors.New("restic dump failed: wrong password download-password")
	}
	failed := env.request(http.MethodGet, "/api/v1/repos/"+repository.ID+"/snapshots/"+snapshotID+"/file?path=/x", nil)
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: %s", failed.Code, failed.Body.String())
	}
	if strings.Contains(failed.Body.String(), "download-password") {
		t.Fatalf("response leaks the password: %s", failed.Body.String())
	}

	if got := env.request(http.MethodGet, "/api/v1/repos/missing/snapshots/"+snapshotID+"/file?path=/x", nil).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repo status = %d, want 404", got)
	}
}

func TestStartRestore(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("restore", "/srv/restic/restore", "restore-password")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	target := t.TempDir()

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", map[string]any{
		"snapshot_id": snapshotID,
		"target":      target,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	if accepted.Operation != string(core.OperationRestore) || accepted.Status != string(store.RunStatusRunning) || !accepted.Cancelable {
		t.Fatalf("accepted run = %+v", accepted)
	}

	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	if run.SnapshotID != snapshotID {
		t.Fatalf("snapshot id = %q, want %q", run.SnapshotID, snapshotID)
	}
	if run.FinishedAt == nil {
		t.Fatal("finished_at must be set")
	}
	if !strings.Contains(string(run.Summary), "files_restored") {
		t.Fatalf("summary = %s, want the restic restore summary", run.Summary)
	}

	env.restic.mu.Lock()
	calls := append([]core.RestoreOptions(nil), env.restic.restoreCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].SnapshotID != snapshotID || calls[0].Target != target {
		t.Fatalf("restore calls = %+v", calls)
	}
	if calls[0].RunID != accepted.ID {
		t.Fatalf("restore run id = %q, want the stored run id %q", calls[0].RunID, accepted.ID)
	}

	detail := env.request(http.MethodGet, "/api/v1/runs/"+accepted.ID, nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", detail.Code)
	}
}

func TestStartRestoreValidation(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("restore-validation", "/srv/restic/rv", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	cases := map[string]struct {
		body       map[string]any
		wantStatus int
	}{
		"relative target":    {map[string]any{"snapshot_id": snapshotID, "target": "relative/dir"}, http.StatusBadRequest},
		"traversal target":   {map[string]any{"snapshot_id": snapshotID, "target": "/tmp/../etc"}, http.StatusBadRequest},
		"nul target":         {map[string]any{"snapshot_id": snapshotID, "target": "/tmp/\x00dir"}, http.StatusBadRequest},
		"control target":     {map[string]any{"snapshot_id": snapshotID, "target": "/tmp/\x01dir"}, http.StatusBadRequest},
		"traversal snapshot": {map[string]any{"snapshot_id": "../etc", "target": "/tmp/restore"}, http.StatusBadRequest},
		"nul snapshot":       {map[string]any{"snapshot_id": "abc\x00def", "target": "/tmp/restore"}, http.StatusBadRequest},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	if got := env.request(http.MethodPost, "/api/v1/repos/missing/restore", map[string]any{"snapshot_id": snapshotID, "target": "/tmp/x"}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repo status = %d, want 404", got)
	}
	if len(env.restic.restoreCalls) != 0 {
		t.Fatalf("restore calls = %d, want 0 for rejected requests", len(env.restic.restoreCalls))
	}
}

func TestRestoreFailureIsSanitized(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const password = "restore-failure-password"
	repository := env.createRepositoryViaStore("restore-failure", "/srv/restic/rf", password)
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	env.restic.restoreFn = func(_ context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
		return &core.RestoreResult{CommandResult: core.CommandResult{
			RunID:     opts.RunID,
			Operation: core.OperationRestore,
			Status:    core.StatusFailed,
			ExitCode:  12,
		}}, errors.New("restic restore exited with status 12: wrong password " + password)
	}

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", map[string]any{
		"snapshot_id": snapshotID,
		"target":      t.TempDir(),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if strings.Contains(run.ErrorMsg, password) {
		t.Fatalf("stored error leaks the password: %q", run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, maskedPassword) {
		t.Fatalf("stored error = %q, want the password masked", run.ErrorMsg)
	}
	if run.ExitCode == nil || *run.ExitCode != 12 {
		t.Fatalf("exit code = %v, want 12", run.ExitCode)
	}
}

func TestRestoreCancel(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("restore-cancel", "/srv/restic/rc", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	started := make(chan struct{})
	release := make(chan struct{})
	env.restic.restoreFn = func(ctx context.Context, _ core.Repository, opts core.RestoreOptions) (*core.RestoreResult, error) {
		close(started)
		select {
		case <-release:
			return &core.RestoreResult{CommandResult: core.CommandResult{RunID: opts.RunID, Status: core.StatusCompleted}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/restore", map[string]any{
		"snapshot_id": snapshotID,
		"target":      t.TempDir(),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("restore did not start")
	}
	if got := env.request(http.MethodPost, "/api/v1/runs/"+accepted.ID+"/cancel", nil).Code; got != http.StatusAccepted {
		t.Fatalf("cancel status = %d, want 202", got)
	}
	run := env.waitForRunStatus(accepted.ID, store.RunStatusCanceled, 5*time.Second)
	if run.ErrorMsg != "run canceled" {
		t.Fatalf("error = %q, want run canceled", run.ErrorMsg)
	}
	close(release)
}

func TestUnlockRepository(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("unlock", "/srv/restic/unlock", "unlock-password")

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body unlockResponse
	decodeBody(t, rec, &body)
	if body.Status != string(core.StatusCompleted) || body.Output == "" {
		t.Fatalf("response = %+v", body)
	}

	env.restic.mu.Lock()
	calls := append([]core.UnlockOptions(nil), env.restic.unlockCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 || calls[0].RemoveAll {
		t.Fatalf("unlock calls = %+v", calls)
	}

	// Unlock execution must persist a runs row, its log, and surface under
	// activity maintenance.
	runsRec := env.request(http.MethodGet, "/api/v1/runs?repo_id="+repository.ID, nil)
	if runsRec.Code != http.StatusOK {
		t.Fatalf("list repo runs status = %d: %s", runsRec.Code, runsRec.Body.String())
	}
	var runsBody runListResponse
	decodeBody(t, runsRec, &runsBody)
	if len(runsBody.Runs) != 1 {
		t.Fatalf("repo runs after unlock = %+v, want 1", runsBody.Runs)
	}
	unlockRun := runsBody.Runs[0]
	if unlockRun.Operation != string(core.OperationUnlock) || unlockRun.Status != string(store.RunStatusCompleted) ||
		unlockRun.ExitCode == nil || *unlockRun.ExitCode != 0 || unlockRun.FinishedAt == nil || unlockRun.StartedAt.IsZero() {
		t.Fatalf("persisted unlock run = %+v", unlockRun)
	}
	logRec := env.request(http.MethodGet, "/api/v1/runs/"+unlockRun.ID+"/log", nil)
	if logRec.Code != http.StatusOK {
		t.Fatalf("get unlock run log status = %d: %s", logRec.Code, logRec.Body.String())
	}
	var logBody runLogResponse
	decodeBody(t, logRec, &logBody)
	if !logBody.Available || logBody.Content != body.Output {
		t.Fatalf("unlock run log = %+v, want %q", logBody, body.Output)
	}
	actRec := env.request(http.MethodGet, "/api/v1/activity/runs?kind=maintenance", nil)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activity maintenance status = %d: %s", actRec.Code, actRec.Body.String())
	}
	var actBody activityRunListResponse
	decodeBody(t, actRec, &actBody)
	foundActivity := false
	for _, item := range actBody.Items {
		if item.ID == unlockRun.ID && item.Operation == "unlock" && item.Kind == "unlock" && item.HasLog {
			foundActivity = true
		}
	}
	if !foundActivity {
		t.Fatalf("activity maintenance missing unlock run %s: %+v", unlockRun.ID, actBody.Items)
	}

	if rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{"remove_all": true}); rec.Code != http.StatusOK {
		t.Fatalf("remove_all status = %d, want 200", rec.Code)
	}
	env.restic.mu.Lock()
	calls = append([]core.UnlockOptions(nil), env.restic.unlockCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 2 || !calls[1].RemoveAll {
		t.Fatalf("unlock calls = %+v, want remove_all propagated", calls)
	}

	// Empty unlock output still persists a readable summary log.
	env.restic.mu.Lock()
	env.restic.unlockOut = &core.UnlockResult{CommandResult: core.CommandResult{
		Operation: core.OperationUnlock, Status: core.StatusCompleted, ExitCode: 0, Output: "   ",
	}}
	env.restic.mu.Unlock()
	if rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("empty output unlock status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	repoRuns, err := env.store.ListRunsByRepo(t.Context(), repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repoRuns) != 3 {
		t.Fatalf("len(repoRuns) = %d, want 3", len(repoRuns))
	}
	emptyLog, err := env.store.GetRunLog(t.Context(), repoRuns[0].ID)
	if err != nil || emptyLog.Content != "restic unlock completed" {
		t.Fatalf("empty output unlock log = %+v, %v", emptyLog, err)
	}
}

func TestUnlockFailureIsSanitized(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	const password = "unlock-failure-password"
	const restPassword = "unlock-failure-rest-secret"
	repository, err := env.store.CreateRepository(t.Context(), store.CreateRepositoryParams{
		Name: "unlock-failure", Type: store.RepoTypeREST, Location: "rest:https://restic.example.com/uf",
		Origin: store.RepoOriginAttach, Password: []byte(password),
		RestUsername: "unlock-user", RestPassword: []byte(restPassword),
	})
	if err != nil {
		t.Fatal(err)
	}
	env.restic.unlockErr = errors.New("restic unlock failed: wrong password " + password + " " + restPassword)

	rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), password) || strings.Contains(rec.Body.String(), restPassword) {
		t.Fatalf("response leaks secret: %s", rec.Body.String())
	}
	runs, err := env.store.ListRunsByRepo(t.Context(), repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("failed unlock runs = %+v, want 1", runs)
	}
	failedRun := runs[0]
	if failedRun.Operation != string(core.OperationUnlock) || failedRun.Status != store.RunStatusFailed ||
		failedRun.FinishedAt == nil || !strings.Contains(failedRun.ErrorMsg, "***") ||
		strings.Contains(failedRun.ErrorMsg, password) || strings.Contains(failedRun.ErrorMsg, restPassword) {
		t.Fatalf("failed unlock run = %+v", failedRun)
	}
	logEntry, err := env.store.GetRunLog(t.Context(), failedRun.ID)
	if err != nil {
		t.Fatalf("GetRunLog(failed unlock) error = %v", err)
	}
	if !strings.Contains(logEntry.Content, "***") ||
		strings.Contains(logEntry.Content, password) || strings.Contains(logEntry.Content, restPassword) {
		t.Fatalf("failed unlock log leaks secret or missing mask: %q", logEntry.Content)
	}

	// Output containing secrets is masked in both HTTP response and persisted log.
	env.restic.mu.Lock()
	env.restic.unlockErr = nil
	env.restic.unlockOut = &core.UnlockResult{CommandResult: core.CommandResult{
		Operation: core.OperationUnlock, Status: core.StatusCompleted, ExitCode: 0,
		Output: "unlocked with " + password + " and " + restPassword,
	}}
	env.restic.mu.Unlock()
	okRec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
	if okRec.Code != http.StatusOK {
		t.Fatalf("secret output unlock status = %d, want 200: %s", okRec.Code, okRec.Body.String())
	}
	if strings.Contains(okRec.Body.String(), password) || strings.Contains(okRec.Body.String(), restPassword) {
		t.Fatalf("unlock response leaks secret in output: %s", okRec.Body.String())
	}
	runs, err = env.store.ListRunsByRepo(t.Context(), repository.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs after second unlock = %d, want 2", len(runs))
	}
	maskedLog, err := env.store.GetRunLog(t.Context(), runs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(maskedLog.Content, "***") ||
		strings.Contains(maskedLog.Content, password) || strings.Contains(maskedLog.Content, restPassword) {
		t.Fatalf("unlock log leaks secret: %q", maskedLog.Content)
	}

	if got := env.request(http.MethodPost, "/api/v1/repos/missing/unlock", map[string]any{}).Code; got != http.StatusNotFound {
		t.Fatalf("unknown repo status = %d, want 404", got)
	}
}

func TestUnlockWarningsAndPanicRecovery(t *testing.T) {
	t.Parallel()
	t.Run("warnings status persisted", func(t *testing.T) {
		env := newTestEnv(t)
		repository := env.createRepositoryViaStore("unlock-warn", "/srv/restic/uw", "pw")
		env.restic.unlockOut = &core.UnlockResult{CommandResult: core.CommandResult{
			Operation: core.OperationUnlock, Status: core.StatusCompletedWithWarnings, ExitCode: 3, Output: "stale lock warning",
		}}
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var body unlockResponse
		decodeBody(t, rec, &body)
		if body.Status != string(core.StatusCompletedWithWarnings) || body.ExitCode != 3 {
			t.Fatalf("response = %+v", body)
		}
		runs, err := env.store.ListRunsByRepo(t.Context(), repository.ID)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs = %+v, %v", runs, err)
		}
		if runs[0].Status != store.RunStatusCompletedWithWarnings || runs[0].ExitCode == nil || *runs[0].ExitCode != 3 {
			t.Fatalf("run = %+v", runs[0])
		}
	})

	t.Run("panic recorded as sanitized failed run", func(t *testing.T) {
		env := newTestEnv(t)
		const password = "unlock-panic-password"
		repository := env.createRepositoryViaStore("unlock-panic", "/srv/restic/up", password)
		panicEnv := &panicUnlockMaintenance{Restic: env.restic, Maintenance: env.restic, msg: "boom " + password}
		env.server.restic = panicEnv
		rec := env.request(http.MethodPost, "/api/v1/repos/"+repository.ID+"/unlock", map[string]any{})
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), password) {
			t.Fatalf("response leaks secret: %s", rec.Body.String())
		}
		runs, err := env.store.ListRunsByRepo(t.Context(), repository.ID)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs = %+v, %v", runs, err)
		}
		if runs[0].Status != store.RunStatusFailed || runs[0].FinishedAt == nil ||
			!strings.Contains(runs[0].ErrorMsg, "***") || strings.Contains(runs[0].ErrorMsg, password) {
			t.Fatalf("panic run = %+v", runs[0])
		}
	})
}

type panicUnlockMaintenance struct {
	Restic
	Maintenance
	msg string
}

func (p *panicUnlockMaintenance) Unlock(context.Context, core.Repository, core.UnlockOptions) (*core.UnlockResult, error) {
	panic(p.msg)
}

func TestMaintenanceRoutesRequireOwnerAuth(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	ownerToken := env.initializeOwner(t)
	repository := env.createRepositoryViaStore("maintenance-auth", "/srv/restic/auth", "p")
	const snapshotID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	paths := []string{
		"/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/tree",
		"/api/v1/repos/" + repository.ID + "/snapshots/" + snapshotID + "/file?path=/x",
		"/api/v1/repos/" + repository.ID + "/unlock",
	}
	for _, path := range paths {
		method := http.MethodGet
		if strings.HasSuffix(path, "/unlock") {
			method = http.MethodPost
		}
		if got := env.request(method, path, nil).Code; got != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", path, got)
		}
		if got := env.requestWithToken(method, path, ownerToken).Code; got == http.StatusUnauthorized {
			t.Fatalf("%s authed status = 401, want a non-auth response", path)
		}
	}
}

// urlQueryEscape escapes a value for use in a query string without pulling in
// net/url's PathEscape (which keeps '/').
func urlQueryEscape(value string) string {
	var b strings.Builder
	for _, r := range []byte(value) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.', r == '~', r == '/':
			b.WriteByte(r)
		default:
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[r>>4])
			b.WriteByte(hex[r&0xf])
		}
	}
	return b.String()
}
