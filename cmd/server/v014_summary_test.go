package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestFinishLegacyRunPersistsSkippedNoChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	key, err := secret.NewKey(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "legacy-skip-repo", Type: store.RepoTypeLocal,
		Location: "/srv/legacy-skip", Origin: store.RepoOriginInit,
		Password: []byte("pw"),
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := st.CreateRun(ctx, store.CreateRunParams{
		RepoID: repo.ID, Operation: string(core.OperationBackup),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &jobStepRunner{st: st}
	r.finishLegacyRun(ctx, run.ID, repo.ID, false, &core.BackupResult{
		CommandResult: core.CommandResult{
			RunID:     run.ID,
			Operation: core.OperationBackup,
			Status:    core.StatusCompleted,
			ExitCode:  0,
		},
		SkippedNoChanges: true,
		Summary:          &core.BackupSummary{FilesUnmodified: 7},
	}, nil)

	stored, err := st.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != store.RunStatusCompleted {
		t.Fatalf("status = %s, want completed", stored.Status)
	}
	var doc map[string]any
	if err := json.Unmarshal(stored.Summary, &doc); err != nil {
		t.Fatalf("unmarshal stored summary error = %v (raw=%s)", err, stored.Summary)
	}
	if skipped, ok := doc["skipped_no_changes"].(bool); !ok || !skipped {
		t.Fatalf("stored summary skipped_no_changes = %v, want true (raw=%s)", doc["skipped_no_changes"], stored.Summary)
	}
}
