package sync

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/haiquand/drey/internal/store"
)

func TestValidateAndApplySourceBoundBackupUsesOwnExcludes(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	ctx := context.Background()
	engine := env.newEngine()

	dataDir := t.TempDir()
	repoPath := filepath.Join(t.TempDir(), "restic-repo")
	syncRow, err := env.st.CreateGitSync(ctx, store.CreateGitSyncParams{
		Name: "excl-sync", RepoURL: "https://example.com/repo.git", Branch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle := &declarative.Bundle{
		Repositories: []declarative.RepositorySpec{
			{Name: "r1", Type: "local", Location: repoPath, Password: "pw1"},
		},
		Sources: []declarative.SourceSpec{
			{Name: "shared", Paths: []string{dataDir}, Excludes: []string{"*.source-ignored"}},
		},
		Backups: []declarative.BackupSpec{
			{Name: "b1", RepoName: "r1", SourceName: "shared", Excludes: []string{"*.tmp", " *.bak "}},
			{Name: "b2", RepoName: "r1", SourceName: "shared", Excludes: []string{"*.log"}},
		},
	}

	if err := engine.validateBundle(ctx, syncRow, bundle, nil); err != nil {
		t.Fatalf("validateBundle() error = %v", err)
	}
	if bundle.Backups[0].Excludes[1] != "*.bak" {
		t.Fatalf("expected spec.Excludes to be trimmed, got %v", bundle.Backups[0].Excludes)
	}

	// Seed repo and source using store, then apply both backups sharing the source.
	if _, err := env.st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "r1", Type: store.RepoTypeLocal, Location: repoPath, Origin: store.RepoOriginInit, Password: []byte("pw1"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CreateSource(ctx, store.CreateSourceParams{
		Name: "shared", Paths: []string{dataDir}, Excludes: []string{"*.source-ignored"},
	}); err != nil {
		t.Fatal(err)
	}
	runner := &applyRunner{
		engine:   engine,
		computed: &computedPlan{cfg: syncRow, plan: &SyncPlan{SyncID: syncRow.ID, SyncName: syncRow.Name}},
		plan:     &SyncPlan{SyncID: syncRow.ID, SyncName: syncRow.Name},
		result:   &ApplyResult{},
	}
	for _, spec := range bundle.Backups {
		if err := runner.applyBackupWithOptions(ctx, spec, true); err != nil {
			t.Fatalf("applyBackupWithOptions(%s) error = %v", spec.Name, err)
		}
	}
	b1, err := env.st.GetBackupByName(ctx, "b1")
	if err != nil {
		t.Fatal(err)
	}
	b2, err := env.st.GetBackupByName(ctx, "b2")
	if err != nil {
		t.Fatal(err)
	}
	if len(b1.Excludes) != 2 || b1.Excludes[0] != "*.tmp" || b1.Excludes[1] != "*.bak" {
		t.Fatalf("b1.Excludes = %v, want [*.tmp *.bak]", b1.Excludes)
	}
	if len(b2.Excludes) != 1 || b2.Excludes[0] != "*.log" {
		t.Fatalf("b2.Excludes = %v, want [*.log]", b2.Excludes)
	}

	// Invalid spec.Excludes containing ".." must be rejected even though
	// source.Excludes is valid.
	bad := &declarative.Bundle{
		Repositories: bundle.Repositories,
		Sources:      bundle.Sources,
		Backups: []declarative.BackupSpec{
			{Name: "bad-excl", RepoName: "r1", SourceName: "shared", Excludes: []string{"../escape"}},
		},
	}
	err = engine.validateBundle(ctx, syncRow, bad, nil)
	if err == nil || !strings.Contains(err.Error(), "bad-excl") {
		t.Fatalf("validateBundle(bad excludes) error = %v, want rejection for bad-excl", err)
	}
}
