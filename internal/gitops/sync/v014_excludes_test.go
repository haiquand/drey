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

func TestValidatePlanAndApplyBackupV014Options(t *testing.T) {
	t.Parallel()
	env := newSyncEnv(t)
	ctx := context.Background()
	engine := env.newEngine()

	dataDir := t.TempDir()
	repoPath := filepath.Join(t.TempDir(), "restic-repo")
	syncRow, err := env.st.CreateGitSync(ctx, store.CreateGitSyncParams{
		Name: "opts-sync", RepoURL: "https://example.com/repo.git", Branch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := env.st.CreateRepository(ctx, store.CreateRepositoryParams{
		Name: "r1", Type: store.RepoTypeLocal, Location: repoPath, Origin: store.RepoOriginInit, Password: []byte("pw1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	src, err := env.st.CreateSource(ctx, store.CreateSourceParams{
		Name: "shared", Paths: []string{dataDir},
	})
	if err != nil {
		t.Fatal(err)
	}

	spec := declarative.BackupSpec{
		Name:              "b-opts",
		RepoName:          "r1",
		SourceName:        "shared",
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.BAK"},
		ExcludeFiles:      []string{"/etc/exclude.txt"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup"},
		ExcludeLargerThan: "50M",
		OneFileSystem:     true,
		Host:              "host-a",
		Compression:       "max",
		SkipIfUnchanged:   true,
		LimitUpload:       512,
		LimitDownload:     1024,
		ReadConcurrency:   4,
	}
	bundle := &declarative.Bundle{
		Repositories: []declarative.RepositorySpec{{Name: "r1", Type: "local", Location: repoPath, Password: "pw1"}},
		Sources:      []declarative.SourceSpec{{Name: "shared", Paths: []string{dataDir}}},
		Backups:      []declarative.BackupSpec{spec},
	}
	if err := engine.validateBundle(ctx, syncRow, bundle, nil); err != nil {
		t.Fatalf("validateBundle() error = %v", err)
	}

	runner := &applyRunner{
		engine:   engine,
		computed: &computedPlan{cfg: syncRow, plan: &SyncPlan{SyncID: syncRow.ID, SyncName: syncRow.Name}},
		plan:     &SyncPlan{SyncID: syncRow.ID, SyncName: syncRow.Name},
		result:   &ApplyResult{},
	}
	if err := runner.applyBackupWithOptions(ctx, bundle.Backups[0], true); err != nil {
		t.Fatalf("applyBackupWithOptions(create) error = %v", err)
	}
	stored, err := env.st.GetBackupByName(ctx, "b-opts")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.IExcludes) != 1 || stored.IExcludes[0] != "*.BAK" ||
		len(stored.ExcludeFiles) != 1 || stored.ExcludeFiles[0] != "/etc/exclude.txt" ||
		!stored.ExcludeCaches ||
		len(stored.ExcludeIfPresent) != 1 || stored.ExcludeIfPresent[0] != ".nobackup" ||
		stored.ExcludeLargerThan != "50M" ||
		!stored.OneFileSystem ||
		stored.Host != "host-a" ||
		stored.Compression != "max" ||
		!stored.SkipIfUnchanged ||
		stored.LimitUpload != 512 ||
		stored.LimitDownload != 1024 ||
		stored.ReadConcurrency != 4 {
		t.Fatalf("stored backup mismatch: %+v", stored)
	}

	// planBuilder detects changes to new options.
	pb := &planBuilder{
		own:          managedByFor(syncRow),
		repoNameByID: map[string]string{repo.ID: repo.Name},
		sourceNameID: map[string]string{src.ID: src.Name},
		sourcesByName: map[string]*store.Source{
			src.Name: src,
		},
	}
	noChange := pb.backupUpdateFields(bundle.Backups[0], stored, retentionMap(spec.Retention))
	if len(noChange) != 0 {
		t.Fatalf("expected no diff for unchanged backup, got %+v", noChange)
	}
	changed := bundle.Backups[0]
	changed.Compression = "off"
	changed.LimitUpload = 256
	changed.SkipIfUnchanged = false
	diffs := pb.backupUpdateFields(changed, stored, retentionMap(spec.Retention))
	if len(diffs) < 3 {
		t.Fatalf("expected diffs for compression/limit_upload/skip_if_unchanged, got %+v", diffs)
	}

	// Apply update persists changed options.
	if err := runner.applyBackupWithOptions(ctx, changed, true); err != nil {
		t.Fatalf("applyBackupWithOptions(update) error = %v", err)
	}
	updated, err := env.st.GetBackupByName(ctx, "b-opts")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Compression != "off" || updated.LimitUpload != 256 || updated.SkipIfUnchanged {
		t.Fatalf("updated backup mismatch: %+v", updated)
	}

	// Invalid options rejected without echoing sensitive sentinel.
	const sentinel = "SECRET-BAD-VAL"
	for _, tc := range []struct {
		name   string
		mutate func(*declarative.BackupSpec)
	}{
		{"bad compression", func(s *declarative.BackupSpec) { s.Compression = sentinel }},
		{"bad read_concurrency", func(s *declarative.BackupSpec) { s.ReadConcurrency = 33 }},
		{"bad limit_upload", func(s *declarative.BackupSpec) { s.LimitUpload = -1 }},
		{"bad exclude_larger_than", func(s *declarative.BackupSpec) { s.ExcludeLargerThan = sentinel }},
		{"bad exclude_files", func(s *declarative.BackupSpec) { s.ExcludeFiles = []string{"../" + sentinel} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badSpec := spec
			tc.mutate(&badSpec)
			badBundle := &declarative.Bundle{
				Repositories: bundle.Repositories,
				Sources:      bundle.Sources,
				Backups:      []declarative.BackupSpec{badSpec},
			}
			err := engine.validateBundle(ctx, syncRow, badBundle, nil)
			if err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("error leaked sentinel %q: %v", sentinel, err)
			}
		})
	}
}
