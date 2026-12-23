package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

const serverFakeResticEnv = "DREY_SERVER_TEST_FAKE_RESTIC"

// TestServerFakeResticHelperProcess acts as a minimal restic binary for
// jobStepRunner backup guard tests.
func TestServerFakeResticHelperProcess(t *testing.T) {
	if os.Getenv(serverFakeResticEnv) != "1" {
		return
	}
	forbidden := os.Getenv("DREY_SERVER_TEST_FAKE_FORBIDDEN_PATH")
	paths := []string{}
	for i, arg := range os.Args {
		if arg == "--" {
			paths = os.Args[i+1:]
			break
		}
	}
	if len(paths) == 0 {
		fmt.Fprintln(os.Stderr, "fake restic: no paths")
		os.Exit(2)
	}
	for _, path := range paths {
		if forbidden != "" && path == forbidden {
			fmt.Fprintf(os.Stderr, "fake restic: forbidden missing path was passed: %s\n", path)
			os.Exit(9)
		}
	}
	fmt.Println(`{"message_type":"summary","files_new":1,"files_unmodified":0,"total_files_processed":1,"total_bytes_processed":1,"snapshot_id":"snap-server-fake"}`)
	os.Exit(0)
}

func newGuardTestStore(t *testing.T) *store.Store {
	t.Helper()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestJobStepRunnerPartialMissingPathCompletesWithWarnings(t *testing.T) {
	ctx := context.Background()
	st := newGuardTestStore(t)
	repository, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "guard-job-repo", Type: store.RepoTypeLocal, Location: "fake://server-guard",
		Origin: store.RepoOriginAttach, Password: []byte("guard-job-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	existing := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing-path")
	source, err := st.CreateSource(ctx, store.CreateSourceParams{
		Name: "guard-job-source", Paths: []string{existing, missing}, Excludes: []string{"*.tmp"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	backup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name: "guard-job-backup", RepoID: repository.ID, SourceID: source.ID,
		Sources: []string{filepath.Join(t.TempDir(), "stale-missing")},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}

	runner := core.NewRunner(core.RunnerConfig{
		ResticPath: os.Args[0],
		PrefixArgs: []string{"-test.run=^TestServerFakeResticHelperProcess$"},
		Env: []string{
			serverFakeResticEnv + "=1",
			"DREY_SERVER_TEST_FAKE_FORBIDDEN_PATH=" + missing,
		},
	})
	stepRunner := &jobStepRunner{st: st, runner: runner}
	result, err := stepRunner.RunStep(ctx, job.StepInvocation{
		Action: job.ActionBackup,
		Params: map[string]any{"backup_id": backup.ID, "repo_id": repository.ID},
	})
	if err != nil {
		t.Fatalf("RunStep() error = %v", err)
	}
	if result.Status != job.StepCompletedWithWarnings {
		t.Fatalf("step status = %q, want completed_with_warnings", result.Status)
	}
	runID, _ := result.Output["run_id"].(string)
	if runID == "" {
		t.Fatalf("run_id missing from output: %+v", result.Output)
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != store.RunStatusCompletedWithWarnings {
		t.Fatalf("run status = %q, want completed_with_warnings", run.Status)
	}
	var summary map[string]any
	if err := json.Unmarshal(run.Summary, &summary); err != nil {
		t.Fatalf("summary is not JSON: %v", err)
	}
	warnings, ok := summary["warnings"].([]any)
	if !ok || len(warnings) != 1 {
		t.Fatalf("summary warnings = %v, want one", summary["warnings"])
	}
	if !strings.Contains(string(run.Summary), missing) {
		t.Fatalf("summary = %s, want missing path warning", run.Summary)
	}
}

func TestJobStepRunnerZeroValidPathsFailsBeforeRestic(t *testing.T) {
	ctx := context.Background()
	st := newGuardTestStore(t)
	repository, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "guard-job-zero-repo", Type: store.RepoTypeLocal, Location: "fake://server-zero",
		Origin: store.RepoOriginAttach, Password: []byte("guard-job-zero-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	missingA := filepath.Join(t.TempDir(), "missing-a")
	missingB := filepath.Join(t.TempDir(), "missing-b")
	backup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name: "guard-job-zero-backup", RepoID: repository.ID, Sources: []string{missingA, missingB},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}

	// A nil runner proves restic is never invoked: any call would panic.
	stepRunner := &jobStepRunner{st: st}
	result, err := stepRunner.RunStep(ctx, job.StepInvocation{
		Action: job.ActionBackup,
		Params: map[string]any{"backup_id": backup.ID, "repo_id": repository.ID},
	})
	if err == nil {
		t.Fatal("RunStep() error = nil, want missing-path failure")
	}
	if result.Status != job.StepFailed {
		t.Fatalf("step status = %q, want failed", result.Status)
	}
	runID, _ := result.Output["run_id"].(string)
	if runID == "" {
		t.Fatalf("run_id missing from output: %+v", result.Output)
	}
	run, err := st.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun() error = %v", err)
	}
	if run.Status != store.RunStatusFailed {
		t.Fatalf("run status = %q, want failed", run.Status)
	}
	if !strings.Contains(run.ErrorMsg, "no existing source paths") {
		t.Fatalf("run error = %q, want clear missing-path error", run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, missingA) || !strings.Contains(run.ErrorMsg, missingB) {
		t.Fatalf("run error = %q, want both missing paths", run.ErrorMsg)
	}
	if !strings.Contains(string(run.Summary), "warnings") {
		t.Fatalf("run summary = %s, want warnings", run.Summary)
	}
}

func TestJobStepRunnerRejectsSelfBackupSources(t *testing.T) {
	ctx := context.Background()
	st := newGuardTestStore(t)
	base := t.TempDir()
	dataDir := filepath.Join(base, "drey-data")
	repoDir := filepath.Join(base, "repo")
	for _, dir := range []string{dataDir, repoDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	repository, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "self-guard-job-repo", Type: store.RepoTypeLocal, Location: repoDir,
		Origin: store.RepoOriginAttach, Password: []byte("guard-password"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	repoSource, err := st.CreateSource(ctx, store.CreateSourceParams{
		Name: "self-guard-repo-source", Paths: []string{repoDir},
	})
	if err != nil {
		t.Fatalf("CreateSource(repo) error = %v", err)
	}
	repoBackup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name: "self-guard-repo-backup", RepoID: repository.ID, SourceID: repoSource.ID,
		Sources: []string{repoDir},
	})
	if err != nil {
		t.Fatalf("CreateBackup(repo) error = %v", err)
	}
	dataSource, err := st.CreateSource(ctx, store.CreateSourceParams{
		Name: "self-guard-data-source", Paths: []string{dataDir},
	})
	if err != nil {
		t.Fatalf("CreateSource(data) error = %v", err)
	}
	dataBackup, err := st.CreateBackup(ctx, store.CreateBackupParams{
		Name: "self-guard-data-backup", RepoID: repository.ID, SourceID: dataSource.ID,
		Sources: []string{dataDir},
	})
	if err != nil {
		t.Fatalf("CreateBackup(data) error = %v", err)
	}

	// runner is nil so any restic invocation would panic; every case must fail
	// at the containment guard before CreateRun/Backup.
	stepRunner := &jobStepRunner{st: st, dataDir: dataDir}
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"bound source equals repository", map[string]any{"backup_id": repoBackup.ID, "repo_id": repository.ID}},
		{"bound source equals data dir", map[string]any{"backup_id": dataBackup.ID, "repo_id": repository.ID}},
		{"inline paths equal repository", map[string]any{"repo_id": repository.ID, "paths": []string{repoDir}}},
		{"inline paths contain data dir", map[string]any{"repo_id": repository.ID, "paths": []string{filepath.Dir(dataDir)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := stepRunner.RunStep(ctx, job.StepInvocation{
				Action: job.ActionBackup, Params: tc.params,
			})
			if err == nil {
				t.Fatal("RunStep() error = nil, want self-backup rejection")
			}
			if result.Status != job.StepFailed || !strings.Contains(err.Error(), "conflicts with protected Drey state path") {
				t.Fatalf("RunStep() result=%+v err=%v, want failed containment error", result, err)
			}
		})
	}
	if runs, err := st.ListRunsByRepo(ctx, repository.ID); err != nil || len(runs) != 0 {
		t.Fatalf("rejected self-backup job steps created runs: %+v, %v", runs, err)
	}
}
