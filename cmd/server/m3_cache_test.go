package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/core"
	"github.com/haiquand/drey/internal/secret"
	"github.com/haiquand/drey/internal/store"
)

func TestJobStepRunnerFinishLegacyRunInvalidatesSnapshotCache(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "cache-job-repo", Type: store.RepoTypeLocal, Location: "/srv/restic/cache-job",
		Origin: store.RepoOriginAttach, Password: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	cache := core.NewSnapshotCache(time.Minute, time.Now)
	runner := &jobStepRunner{st: st, snapshotCache: cache}

	cases := []struct {
		name   string
		action string
		result any
	}{
		{
			name:   "backup",
			action: string(core.OperationBackup),
			result: &core.BackupResult{CommandResult: core.CommandResult{Status: core.StatusCompleted}},
		},
		{
			name:   "forget",
			action: string(core.OperationForget),
			result: &core.ForgetResult{CommandResult: core.CommandResult{Status: core.StatusCompleted}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jobRun, err := st.CreateRun(ctx, store.CreateRunParams{RepoID: repo.ID, Operation: tc.action})
			if err != nil {
				t.Fatalf("CreateRun() error = %v", err)
			}
			cache.Set(repo.ID, core.SnapshotCacheEntry{Count: 3})
			if _, ok := cache.Get(repo.ID); !ok {
				t.Fatal("cache fixture was not stored")
			}
			runner.finishLegacyRun(ctx, jobRun.ID, repo.ID, true, tc.result, nil)
			if _, ok := cache.Get(repo.ID); ok {
				t.Fatalf("snapshot cache still populated after %s job step", tc.name)
			}
			stored, err := st.GetRun(ctx, jobRun.ID)
			if err != nil || stored.Status != store.RunStatusCompleted {
				t.Fatalf("legacy run after finish = %+v, %v", stored, err)
			}
		})
	}
}

func TestGitOpsRepoChangedHandlerInvalidatesSnapshotCacheAfterRepositoryDelete(t *testing.T) {
	ctx := context.Background()
	key, err := secret.NewKey([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secret.NewKey() error = %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "drey.db"), store.WithSecretKey(key))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	defer st.Close()

	repo, err := st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "gitops-delete-repo", Type: store.RepoTypeLocal, Location: "/srv/restic/gitops-delete",
		Origin: store.RepoOriginAttach, Password: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("CreateRepository() error = %v", err)
	}
	cache := core.NewSnapshotCache(time.Minute, time.Now)
	cache.Set(repo.ID, core.SnapshotCacheEntry{Count: 2})
	if _, ok := cache.Get(repo.ID); !ok {
		t.Fatal("snapshot cache fixture was not stored")
	}
	// Simulate GitOps apply deleting the repository row before callbacks flush.
	if err := st.DeleteRepository(ctx, repo.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	handler := gitOpsRepoChangedHandler(st, nil, cache)
	handler(ctx, repo.Name, repo.ID)
	if _, ok := cache.Get(repo.ID); ok {
		t.Fatal("snapshot cache was not invalidated after repository deletion")
	}
}
