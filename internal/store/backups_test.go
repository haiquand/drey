package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackupCreateRoundTrip(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "backup-repo")

	backup, err := s.CreateBackup(ctx, CreateBackupParams{
		Name:     "nightly",
		RepoID:   repository.ID,
		Sources:  []string{"/home/drey/docs", "/home/drey/photos"},
		Excludes: []string{"*.tmp", "**/cache/**"},
		Tags:     []string{"nightly", "auto"},
		Retention: map[string]any{
			"keep_last":   7,
			"keep_daily":  14,
			"keep_within": "30d",
		},
	})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}
	if backup.ID == "" || backup.RepoID != repository.ID {
		t.Fatalf("CreateBackup() = %+v, want id and repo %q", backup, repository.ID)
	}
	if len(backup.Sources) != 2 || backup.Sources[1] != "/home/drey/photos" {
		t.Fatalf("Sources = %v, want the two sources", backup.Sources)
	}
	if len(backup.Excludes) != 2 || backup.Tags[0] != "nightly" {
		t.Fatalf("Excludes/Tags = %v / %v", backup.Excludes, backup.Tags)
	}
	if got := backup.Retention["keep_within"]; got != "30d" {
		t.Fatalf("Retention[keep_within] = %v, want 30d", got)
	}
	if got := backup.Retention["keep_last"]; got != float64(7) {
		t.Fatalf("Retention[keep_last] = %v (%T), want 7", got, got)
	}
	if backup.CreatedAt.IsZero() || backup.UpdatedAt.IsZero() {
		t.Fatal("timestamps must be set")
	}

	got, err := s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatalf("GetBackup() error = %v", err)
	}
	compareBackups(t, got, backup)

	byName, err := s.GetBackupByName(ctx, " nightly ")
	if err != nil {
		t.Fatalf("GetBackupByName() error = %v", err)
	}
	if byName.ID != backup.ID {
		t.Fatalf("GetBackupByName().ID = %q, want %q", byName.ID, backup.ID)
	}
}

func TestBackupDefaults(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "backup-defaults")

	backup, err := s.CreateBackup(ctx, CreateBackupParams{Name: "minimal", RepoID: repository.ID})
	if err != nil {
		t.Fatalf("CreateBackup() error = %v", err)
	}
	if backup.Sources == nil || backup.Excludes == nil || backup.Tags == nil {
		t.Fatalf("nil lists must be normalised to empty: %+v", backup)
	}
	if len(backup.Sources) != 0 || len(backup.Excludes) != 0 || len(backup.Tags) != 0 {
		t.Fatalf("defaults = %v / %v / %v, want empty", backup.Sources, backup.Excludes, backup.Tags)
	}
	if backup.Retention == nil || len(backup.Retention) != 0 {
		t.Fatalf("Retention = %v, want empty object", backup.Retention)
	}

	var rawSources, rawRetention string
	if err := s.db.QueryRowContext(ctx, `SELECT sources, retention FROM backups WHERE id = ?`, backup.ID).
		Scan(&rawSources, &rawRetention); err != nil {
		t.Fatalf("read raw backup error = %v", err)
	}
	if rawSources != "[]" || rawRetention != "{}" {
		t.Fatalf("raw JSON = %q / %q, want [] / {}", rawSources, rawRetention)
	}
}

func TestBackupValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "backup-validation")
	valid := CreateBackupParams{Name: "valid", RepoID: repository.ID, Sources: []string{"/data"}}
	if _, err := s.CreateBackup(ctx, valid); err != nil {
		t.Fatalf("CreateBackup(valid) error = %v", err)
	}

	tests := map[string]struct {
		mutate func(*CreateBackupParams)
		want   error
	}{
		"empty name":     {func(p *CreateBackupParams) { p.Name = " " }, ErrInvalid},
		"empty repo":     {func(p *CreateBackupParams) { p.RepoID = "" }, ErrInvalid},
		"unknown repo":   {func(p *CreateBackupParams) { p.RepoID = "missing" }, ErrConflict},
		"blank source":   {func(p *CreateBackupParams) { p.Sources = []string{"/data", "  "} }, ErrInvalid},
		"blank exclude":  {func(p *CreateBackupParams) { p.Excludes = []string{""} }, ErrInvalid},
		"blank tag":      {func(p *CreateBackupParams) { p.Tags = []string{" "} }, ErrInvalid},
		"duplicate name": {func(p *CreateBackupParams) {}, ErrConflict},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			params := valid
			tc.mutate(&params)
			if _, err := s.CreateBackup(ctx, params); !errors.Is(err, tc.want) {
				t.Fatalf("CreateBackup() error = %v, want %v", err, tc.want)
			}
		})
	}

	if _, err := s.GetBackup(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackup(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetBackupByName(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetBackupByName(missing) error = %v, want ErrNotFound", err)
	}
}

func TestBackupList(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	alpha := createTestRepo(t, s, "backup-list-alpha")
	beta := createTestRepo(t, s, "backup-list-beta")

	createTestBackup(t, s, alpha, "b-backup")
	createTestBackup(t, s, alpha, "a-backup")
	createTestBackup(t, s, beta, "c-backup")

	all, err := s.ListBackups(ctx)
	if err != nil {
		t.Fatalf("ListBackups() error = %v", err)
	}
	if len(all) != 3 || all[0].Name != "a-backup" || all[2].Name != "c-backup" {
		t.Fatalf("ListBackups() = %v, want a-backup, b-backup, c-backup", backupNames(all))
	}

	alphaBackups, err := s.ListBackupsByRepo(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("ListBackupsByRepo() error = %v", err)
	}
	if len(alphaBackups) != 2 || alphaBackups[0].Name != "a-backup" || alphaBackups[1].Name != "b-backup" {
		t.Fatalf("ListBackupsByRepo() = %v, want a-backup, b-backup", backupNames(alphaBackups))
	}

	none, err := s.ListBackupsByRepo(ctx, "missing")
	if err != nil || len(none) != 0 {
		t.Fatalf("ListBackupsByRepo(missing) = %v, %v, want empty", backupNames(none), err)
	}
}

func TestBackupUpdate(t *testing.T) {
	t.Parallel()
	frozen := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := frozen
	s := openTestStore(t, WithClock(func() time.Time { return clock }))
	ctx := context.Background()
	first := createTestRepo(t, s, "backup-update-first")
	second := createTestRepo(t, s, "backup-update-second")
	backup := createTestBackup(t, s, first, "movable")
	clock = frozen.Add(90 * time.Minute)

	name := "renamed"
	sources := []string{"/srv/new"}
	excludes := []string{"*.log"}
	tags := []string{"weekly"}
	retention := map[string]any{"keep_last": 3}
	updated, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{
		Name:      &name,
		RepoID:    &second.ID,
		Sources:   &sources,
		Excludes:  &excludes,
		Tags:      &tags,
		Retention: &retention,
	})
	if err != nil {
		t.Fatalf("UpdateBackup() error = %v", err)
	}
	if updated.Name != name || updated.RepoID != second.ID {
		t.Fatalf("UpdateBackup() = %+v, want renamed backup on second repo", updated)
	}
	if len(updated.Sources) != 1 || updated.Sources[0] != "/srv/new" {
		t.Fatalf("Sources = %v, want [/srv/new]", updated.Sources)
	}
	if len(updated.Excludes) != 1 || updated.Tags[0] != "weekly" {
		t.Fatalf("Excludes/Tags = %v / %v", updated.Excludes, updated.Tags)
	}
	if updated.Retention["keep_last"] != float64(3) {
		t.Fatalf("Retention = %v, want keep_last 3", updated.Retention)
	}
	if !updated.UpdatedAt.Equal(clock) || !updated.CreatedAt.Equal(frozen) {
		t.Fatalf("timestamps = %v/%v, want %v/%v", updated.CreatedAt, updated.UpdatedAt, frozen, clock)
	}

	if _, err := s.UpdateBackup(ctx, "missing", UpdateBackupParams{Name: &name}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateBackup(missing) error = %v, want ErrNotFound", err)
	}

	createTestBackup(t, s, first, "taken")
	taken := "taken"
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{Name: &taken}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateBackup(duplicate) error = %v, want ErrConflict", err)
	}

	blank := " "
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{Name: &blank}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateBackup(blank) error = %v, want ErrInvalid", err)
	}
	badSources := []string{""}
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{Sources: &badSources}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateBackup(blank source) error = %v, want ErrInvalid", err)
	}
	missingRepo := "missing"
	if _, err := s.UpdateBackup(ctx, backup.ID, UpdateBackupParams{RepoID: &missingRepo}); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateBackup(unknown repo) error = %v, want ErrConflict", err)
	}
}

func TestBackupDeletePreservesRuns(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repository := createTestRepo(t, s, "backup-delete")
	backup := createTestBackup(t, s, repository, "deletable")
	run, err := s.CreateRun(ctx, CreateRunParams{RepoID: repository.ID, BackupID: &backup.ID, Operation: "backup"})
	if err != nil {
		t.Fatalf("CreateRun() error = %v", err)
	}
	if _, err := s.FinishRun(ctx, run.ID, FinishRunParams{Status: RunStatusCompleted}); err != nil {
		t.Fatalf("FinishRun() error = %v", err)
	}

	if err := s.DeleteBackup(ctx, backup.ID); err != nil {
		t.Fatalf("DeleteBackup() error = %v", err)
	}
	if err := s.DeleteBackup(ctx, backup.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteBackup(second) error = %v, want ErrNotFound", err)
	}

	preserved, err := s.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun() after backup delete error = %v, want preserved run", err)
	}
	if preserved.BackupID != nil {
		t.Fatalf("BackupID = %v, want nil after backup delete", *preserved.BackupID)
	}
	if preserved.RepoID != repository.ID || preserved.Status != RunStatusCompleted {
		t.Fatalf("preserved run = %+v, want repo %q and completed status", preserved, repository.ID)
	}

	// The repository survives and deleting it still cascades runs.
	if _, err := s.GetRepository(ctx, repository.ID); err != nil {
		t.Fatalf("GetRepository() error = %v", err)
	}
	if err := s.DeleteRepository(ctx, repository.ID); err != nil {
		t.Fatalf("DeleteRepository() error = %v", err)
	}
	if _, err := s.GetRun(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRun() after repository cascade error = %v, want ErrNotFound", err)
	}
}

func compareBackups(t *testing.T, got, want *Backup) {
	t.Helper()
	if got.ID != want.ID || got.Name != want.Name || got.RepoID != want.RepoID {
		t.Fatalf("backup identity = %+v, want %+v", got, want)
	}
	if len(got.Sources) != len(want.Sources) || len(got.Excludes) != len(want.Excludes) || len(got.Tags) != len(want.Tags) {
		t.Fatalf("backup lists = %v / %v / %v, want %v / %v / %v",
			got.Sources, got.Excludes, got.Tags, want.Sources, want.Excludes, want.Tags)
	}
	if len(got.Retention) != len(want.Retention) {
		t.Fatalf("retention = %v, want %v", got.Retention, want.Retention)
	}
}

func backupNames(backups []Backup) []string {
	names := make([]string, len(backups))
	for i, backup := range backups {
		names[i] = backup.Name
	}
	return names
}

func TestFinishRunSummarySizeGateAndStartedAtGuard(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "summary-guard-repo")
	backup := createTestBackup(t, s, repo, "summary-guard-backup")
	t1 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	t0 := t1.Add(-time.Hour)

	newer, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: t1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, newer.ID, FinishRunParams{
		Status: RunStatusCompleted, SnapshotID: "snap-newer",
		Summary: []byte(`{"restic":{"total_bytes_processed":2048}}`),
	}); err != nil {
		t.Fatal(err)
	}
	// A run with no snapshot must never cache a nonzero snapshot size.
	failed, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: t1.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, failed.ID, FinishRunParams{
		Status:  RunStatusFailed,
		Summary: []byte(`{"restic":{"total_bytes_processed":999}}`),
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastRunID != failed.ID || stored.LastSnapshotID != "" || stored.LastSnapshotSize != 0 {
		t.Fatalf("failed run summary = %+v, want empty snapshot and zero size", stored)
	}

	// Reset the backup summary to the newer successful run, then finish an
	// older-started run late: the newer summary must not be clobbered.
	successful, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: t1.Add(2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, successful.ID, FinishRunParams{
		Status: RunStatusCompleted, SnapshotID: "snap-latest",
		Summary: []byte(`{"restic":{"total_bytes_processed":4096}}`),
	}); err != nil {
		t.Fatal(err)
	}
	older, err := s.CreateRun(ctx, CreateRunParams{RepoID: repo.ID, BackupID: &backup.ID, Operation: "backup", StartedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, older.ID, FinishRunParams{
		Status: RunStatusCompleted, SnapshotID: "snap-older",
		Summary: []byte(`{"restic":{"total_bytes_processed":123}}`),
	}); err != nil {
		t.Fatal(err)
	}
	stored, err = s.GetBackup(ctx, backup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastRunID != successful.ID || stored.LastSnapshotID != "snap-latest" ||
		stored.LastSnapshotSize != 4096 || stored.LastRunAt == nil || !stored.LastRunAt.Equal(t1.Add(2*time.Minute)) {
		t.Fatalf("older run clobbered backup summary: %+v", stored)
	}
}
