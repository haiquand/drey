package core

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestResticIntegrationLifecycle exercises the real restic binary against a
// temporary local repository. It is skipped when restic is not installed.
func TestResticIntegrationLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping restic integration test in -short mode")
	}
	t.Parallel()
	resticPath, err := exec.LookPath("restic")
	if err != nil {
		t.Skip("restic binary not found in PATH")
	}

	tmp := t.TempDir()
	repositoryPath := filepath.Join(tmp, "repository")
	sourcePath := filepath.Join(tmp, "source")
	cachePath := filepath.Join(tmp, "cache")
	restorePath := filepath.Join(tmp, "restore")
	for _, dir := range []string{repositoryPath, sourcePath, cachePath, restorePath} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s) error = %v", dir, err)
		}
	}
	const content = "drey integration test payload\n"
	if err := os.WriteFile(filepath.Join(sourcePath, "hello.txt"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	runner := NewRunner(RunnerConfig{
		ResticPath: resticPath,
		Env:        []string{"RESTIC_CACHE_DIR=" + cachePath},
	})
	repo := Repository{
		Location: repositoryPath,
		Password: "integration-test-password",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	initResult, err := runner.Init(ctx, repo, InitOptions{RunID: "integration-init"})
	if err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	if initResult.Status != StatusCompleted || initResult.ExitCode != 0 {
		t.Fatalf("Init() result = %+v", initResult)
	}
	if initResult.RepositoryID == "" {
		t.Fatal("Init() returned an empty repository ID")
	}

	verifyEmpty, err := runner.VerifyExisting(ctx, repo, VerifyOptions{RunID: "integration-verify-empty"})
	if err != nil {
		t.Fatalf("VerifyExisting() on empty repository error = %v", err)
	}
	if verifyEmpty.Status != StatusCompleted || verifyEmpty.SnapshotCount != 0 {
		t.Fatalf("VerifyExisting() empty result = %+v", verifyEmpty)
	}

	backupResult, err := runner.Backup(ctx, repo, BackupOptions{
		RunID: "integration-backup",
		Paths: []string{sourcePath},
		Tags:  []string{"integration"},
	})
	if err != nil {
		t.Fatalf("Backup() error = %v", err)
	}
	if backupResult.Status != StatusCompleted || backupResult.ExitCode != 0 {
		t.Fatalf("Backup() result = %+v", backupResult)
	}
	if backupResult.SnapshotID == "" || backupResult.Summary == nil {
		t.Fatalf("Backup() snapshot/summary missing: %+v", backupResult)
	}

	forgetResult, err := runner.Forget(ctx, repo, ForgetOptions{
		RunID: "integration-forget", KeepLast: 1, DryRun: true,
	})
	if err != nil {
		t.Fatalf("Forget() error = %v", err)
	}
	if forgetResult.Status != StatusCompleted || forgetResult.ExitCode != 0 {
		t.Fatalf("Forget() result = %+v", forgetResult)
	}

	snapshotsResult, err := runner.Snapshots(ctx, repo, SnapshotsOptions{RunID: "integration-snapshots"})
	if err != nil {
		t.Fatalf("Snapshots() error = %v", err)
	}
	if len(snapshotsResult.Snapshots) != 1 {
		t.Fatalf("Snapshots() count = %d, want 1", len(snapshotsResult.Snapshots))
	}
	if snapshotsResult.Snapshots[0].ID != backupResult.SnapshotID {
		t.Fatalf("snapshot ID = %q, want %q", snapshotsResult.Snapshots[0].ID, backupResult.SnapshotID)
	}
	if len(snapshotsResult.Snapshots[0].Tags) != 1 || snapshotsResult.Snapshots[0].Tags[0] != "integration" {
		t.Fatalf("snapshot tags = %+v", snapshotsResult.Snapshots[0].Tags)
	}

	lsNodes, err := runner.Ls(ctx, repo, LsOptions{
		RunID:      "integration-ls",
		SnapshotID: backupResult.SnapshotID,
	})
	if err != nil {
		t.Fatalf("Ls() error = %v", err)
	}
	var hello *TreeNode
	for i := range lsNodes {
		if lsNodes[i].Name == "hello.txt" && lsNodes[i].Type == "file" {
			hello = &lsNodes[i]
			break
		}
	}
	if hello == nil {
		t.Fatalf("Ls() did not return hello.txt: %+v", lsNodes)
	}
	if hello.Size != int64(len(content)) {
		t.Fatalf("Ls() file node = %+v", hello)
	}
	if hello.Mode == 0 || hello.MTime.IsZero() {
		t.Fatalf("Ls() node metadata missing: %+v", hello)
	}

	filteredNodes, err := runner.Ls(ctx, repo, LsOptions{
		RunID:      "integration-ls-filtered",
		SnapshotID: backupResult.SnapshotID,
		Path:       filepath.ToSlash(sourcePath),
	})
	if err != nil {
		t.Fatalf("Ls(path) error = %v", err)
	}
	if len(filteredNodes) == 0 {
		t.Fatal("Ls(path) returned no nodes")
	}
	foundFiltered := false
	for _, node := range filteredNodes {
		if node.Path == hello.Path {
			foundFiltered = true
		}
	}
	if !foundFiltered {
		t.Fatalf("Ls(path) did not include %q: %+v", hello.Path, filteredNodes)
	}

	var dumped bytes.Buffer
	if err := runner.Dump(ctx, repo, DumpOptions{
		RunID:      "integration-dump",
		SnapshotID: backupResult.SnapshotID,
		FilePath:   hello.Path,
	}, &dumped); err != nil {
		t.Fatalf("Dump() error = %v", err)
	}
	if dumped.String() != content {
		t.Fatalf("Dump() = %q, want %q", dumped.String(), content)
	}

	var zipped bytes.Buffer
	if err := runner.Dump(ctx, repo, DumpOptions{
		RunID:      "integration-dump-zip",
		SnapshotID: backupResult.SnapshotID,
		FilePath:   filepath.ToSlash(sourcePath),
		Archive:    "zip",
	}, &zipped); err != nil {
		t.Fatalf("Dump(directory zip) error = %v", err)
	}
	archive, err := zip.NewReader(bytes.NewReader(zipped.Bytes()), int64(zipped.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader() error = %v (body %q)", err, zipped.String())
	}
	var zippedHello string
	for _, file := range archive.File {
		if filepath.Base(file.Name) != "hello.txt" {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatalf("zip file Open() error = %v", err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatalf("zip file ReadAll() error = %v", err)
		}
		zippedHello = string(data)
	}
	if zippedHello != content {
		t.Fatalf("directory zip hello.txt = %q, want %q (entries %d)", zippedHello, content, len(archive.File))
	}

	verifyResult, err := runner.VerifyExisting(ctx, repo, VerifyOptions{RunID: "integration-verify"})
	if err != nil {
		t.Fatalf("VerifyExisting() error = %v", err)
	}
	if verifyResult.SnapshotCount != 1 {
		t.Fatalf("VerifyExisting() count = %d, want 1", verifyResult.SnapshotCount)
	}

	restoreResult, err := runner.Restore(ctx, repo, RestoreOptions{
		RunID:      "integration-restore",
		SnapshotID: backupResult.SnapshotID,
		Target:     restorePath,
		Verify:     true,
	})
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if restoreResult.Status != StatusCompleted || restoreResult.Summary == nil {
		t.Fatalf("Restore() result = %+v", restoreResult)
	}

	var restored []byte
	err = filepath.WalkDir(restorePath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && d.Name() == "hello.txt" {
			restored, err = os.ReadFile(path)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir() error = %v", err)
	}
	if string(restored) != content {
		t.Fatalf("restored content = %q, want %q", string(restored), content)
	}

	checkResult, err := runner.Check(ctx, repo, CheckOptions{RunID: "integration-check"})
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if checkResult.Status != StatusCompleted || checkResult.ExitCode != 0 {
		t.Fatalf("Check() result = %+v", checkResult)
	}
	if !strings.Contains(strings.ToLower(checkResult.Output), "no errors were found") {
		t.Fatalf("Check() output = %q", checkResult.Output)
	}

	unlockResult, err := runner.Unlock(ctx, repo, UnlockOptions{RunID: "integration-unlock"})
	if err != nil {
		t.Fatalf("Unlock() error = %v", err)
	}
	if unlockResult.Status != StatusCompleted || unlockResult.ExitCode != 0 {
		t.Fatalf("Unlock() result = %+v", unlockResult)
	}
}
