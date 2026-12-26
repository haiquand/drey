package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/core/job"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestJobCopyStepPersistsRunAndRedactedLog(t *testing.T) {
	resticBin, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic not installed")
	}
	ctx := context.Background()
	key, err := secret.NewKey(bytes.Repeat([]byte{0x33}, 32))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srcDir := t.TempDir()
	srcRepoDir := filepath.Join(t.TempDir(), "src")
	dstRepoDir := filepath.Join(t.TempDir(), "dst")
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := core.NewRunner(core.RunnerConfig{ResticPath: resticBin})
	srcCore := core.Repository{Location: srcRepoDir, Password: "job-copy-src-secret"}
	dstCore := core.Repository{Location: dstRepoDir, Password: "job-copy-dst-secret"}
	if _, err := runner.Init(ctx, srcCore, core.InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Init(ctx, dstCore, core.InitOptions{CopyChunkerParamsFrom: &srcCore}); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Backup(ctx, srcCore, core.BackupOptions{Paths: []string{srcDir}, Host: "h1"}); err != nil {
		t.Fatal(err)
	}

	srcRepo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "src", Type: store.RepoTypeLocal, Location: srcRepoDir,
		Origin: store.RepoOriginInit, Password: []byte(srcCore.Password),
	})
	if err != nil {
		t.Fatal(err)
	}
	dstRepo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "dst", Type: store.RepoTypeLocal, Location: dstRepoDir,
		Origin: store.RepoOriginInit, Password: []byte(dstCore.Password),
	})
	if err != nil {
		t.Fatal(err)
	}

	stepRunner := &jobStepRunner{st: st, runner: runner}
	res, err := stepRunner.RunStep(ctx, job.StepInvocation{
		JobName: "copy-job",
		StepID:  "copy-step",
		Action:  job.ActionCopy,
		Params: map[string]any{
			"from_repo_id": srcRepo.ID,
			"to_repo_id":   dstRepo.ID,
		},
	})
	if err != nil {
		t.Fatalf("RunStep(copy) error = %v", err)
	}
	if res.Status != job.StepCompleted {
		t.Fatalf("status = %s, want completed", res.Status)
	}
	if res.Output["copied_snapshots"] != 1 {
		t.Fatalf("output copied_snapshots = %v, want 1 (output=%+v)", res.Output["copied_snapshots"], res.Output)
	}
	runID, _ := res.Output["run_id"].(string)
	storedRun, err := st.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if storedRun.Operation != string(core.OperationCopy) || storedRun.Status != store.RunStatusCompleted {
		t.Fatalf("stored run = %+v", storedRun)
	}
	var summary map[string]any
	if err := json.Unmarshal(storedRun.Summary, &summary); err != nil {
		t.Fatal(err)
	}
	if summary["copied_snapshots"] != float64(1) {
		t.Fatalf("stored summary = %s, want copied_snapshots=1", storedRun.Summary)
	}
	logRow, err := st.GetRunLog(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logRow.Content, srcCore.Password) || strings.Contains(logRow.Content, dstCore.Password) {
		t.Fatalf("run_log leaked password: %s", logRow.Content)
	}
}
