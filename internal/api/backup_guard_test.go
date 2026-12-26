package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/store"
)

func TestStartBackupPartialMissingPathsCompletesWithWarnings(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("guard-partial", "/srv/restic/guard-partial", "guard-partial-pw")
	existing := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing-dir")
	backup := env.createBackupViaStore("guard-partial-backup", repository, existing, missing)

	env.restic.backupFn = func(_ context.Context, _ core.Repository, opts core.BackupOptions) (*core.BackupResult, error) {
		return &core.BackupResult{
			CommandResult: core.CommandResult{
				RunID: opts.RunID, Operation: core.OperationBackup,
				Status: core.StatusCompleted, ExitCode: 0,
			},
			SnapshotID: "snapshot-partial",
		}, nil
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)

	run := env.waitForRunStatus(accepted.ID, store.RunStatusCompletedWithWarnings, 5*time.Second)
	if run.ExitCode == nil || *run.ExitCode != 0 {
		t.Fatalf("exit code = %v, want 0 even when promoted to warnings", run.ExitCode)
	}
	if run.ErrorMsg != "" {
		t.Fatalf("error = %q, want empty", run.ErrorMsg)
	}
	if !strings.Contains(string(run.Summary), missing) || !strings.Contains(string(run.Summary), "warnings") {
		t.Fatalf("summary = %s, want missing-path warning", run.Summary)
	}

	env.restic.mu.Lock()
	calls := append([]core.BackupOptions(nil), env.restic.backupCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("backup calls = %d, want 1", len(calls))
	}
	if len(calls[0].Paths) != 1 || calls[0].Paths[0] != existing {
		t.Fatalf("restic paths = %v, want only the existing path", calls[0].Paths)
	}
}

func TestStartBackupZeroValidPathsFailsWithoutInvokingRestic(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("guard-zero", "/srv/restic/guard-zero", "guard-zero-pw")
	missingA := filepath.Join(t.TempDir(), "missing-a")
	missingB := filepath.Join(t.TempDir(), "missing-b")
	backup := env.createBackupViaStore("guard-zero-backup", repository, missingA, missingB)

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)

	run := env.waitForRunStatus(accepted.ID, store.RunStatusFailed, 5*time.Second)
	if !strings.Contains(run.ErrorMsg, "no existing source paths") {
		t.Fatalf("error = %q, want a clear missing-path error", run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, missingA) || !strings.Contains(run.ErrorMsg, missingB) {
		t.Fatalf("error = %q, want both missing paths", run.ErrorMsg)
	}
	if _, _, _, backups := env.restic.counts(); backups != 0 {
		t.Fatalf("backup calls = %d, want 0 when no path exists", backups)
	}
	var summary map[string]any
	if err := json.Unmarshal(run.Summary, &summary); err != nil {
		t.Fatalf("summary is not JSON: %v", err)
	}
	warnings, ok := summary["warnings"].([]any)
	if !ok || len(warnings) != 2 {
		t.Fatalf("summary warnings = %v, want two", summary["warnings"])
	}
}

func TestStartBackupResolvesBoundSourcePaths(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("guard-source", "/srv/restic/guard-source", "guard-source-pw")
	existing := t.TempDir()
	source, err := env.store.CreateSource(t.Context(), store.CreateSourceParams{
		Name: "guard-source-set", Paths: []string{existing}, Excludes: []string{"*.tmp"},
	})
	if err != nil {
		t.Fatalf("CreateSource() error = %v", err)
	}
	backup, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name: "guard-source-backup", RepoID: repository.ID, SourceID: source.ID,
		Sources: []string{"/stale/path"}, Excludes: []string{"stale"},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}

	rec := env.request(http.MethodPost, "/api/v1/backups/"+backup.ID+"/backup", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var accepted runResponse
	decodeBody(t, rec, &accepted)
	env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)

	env.restic.mu.Lock()
	calls := append([]core.BackupOptions(nil), env.restic.backupCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("backup calls = %d, want 1", len(calls))
	}
	if len(calls[0].Paths) != 1 || calls[0].Paths[0] != existing {
		t.Fatalf("restic paths = %v, want source path %s", calls[0].Paths, existing)
	}
	// Backup excludes are authoritative (source.Excludes must not override them).
	if len(calls[0].Excludes) != 1 || calls[0].Excludes[0] != "stale" {
		t.Fatalf("restic excludes = %v, want backup excludes [stale]", calls[0].Excludes)
	}
}

func TestTwoBackupsSharingSourceUseOwnExcludes(t *testing.T) {
	t.Parallel()
	env := newTestEnv(t)
	repository := env.createRepositoryViaStore("shared-src-repo", "/srv/restic/shared-src", "shared-pw")
	existing := t.TempDir()
	source, err := env.store.CreateSource(t.Context(), store.CreateSourceParams{
		Name: "shared-src", Paths: []string{existing}, Excludes: []string{"*.ignored-source"},
	})
	if err != nil {
		t.Fatal(err)
	}
	b1, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name: "shared-b1", RepoID: repository.ID, SourceID: source.ID,
		Sources: []string{existing}, Excludes: []string{"*.tmp"}, IExcludes: []string{"*.jpg"},
	})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := env.store.CreateBackup(t.Context(), store.CreateBackupParams{
		Name: "shared-b2", RepoID: repository.ID, SourceID: source.ID,
		Sources: []string{existing}, Excludes: []string{"*.log"}, ExcludeCaches: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, bak := range []*store.Backup{b1, b2} {
		rec := env.request(http.MethodPost, "/api/v1/backups/"+bak.ID+"/backup", nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("start %s status = %d: %s", bak.Name, rec.Code, rec.Body.String())
		}
		var accepted runResponse
		decodeBody(t, rec, &accepted)
		env.waitForRunStatus(accepted.ID, store.RunStatusCompleted, 5*time.Second)
	}

	env.restic.mu.Lock()
	calls := append([]core.BackupOptions(nil), env.restic.backupCalls...)
	env.restic.mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("backup calls = %d, want 2", len(calls))
	}
	if len(calls[0].Excludes) != 1 || calls[0].Excludes[0] != "*.tmp" ||
		len(calls[0].IExcludes) != 1 || calls[0].IExcludes[0] != "*.jpg" {
		t.Fatalf("backup 1 options = %+v", calls[0])
	}
	if len(calls[1].Excludes) != 1 || calls[1].Excludes[0] != "*.log" || !calls[1].ExcludeCaches {
		t.Fatalf("backup 2 options = %+v", calls[1])
	}
}
