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

func TestBackupResticOptionsRoundTripAndValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "backup-options-repo")

	// Defaults when fields are omitted.
	def, err := s.CreateBackup(ctx, CreateBackupParams{
		Name:    "defaults",
		RepoID:  repo.ID,
		Sources: []string{"/data"},
	})
	if err != nil {
		t.Fatalf("CreateBackup(defaults) error = %v", err)
	}
	if def.IExcludes == nil || len(def.IExcludes) != 0 ||
		def.ExcludeFiles == nil || len(def.ExcludeFiles) != 0 ||
		def.ExcludeCaches ||
		def.ExcludeIfPresent == nil || len(def.ExcludeIfPresent) != 0 ||
		def.ExcludeLargerThan != "" ||
		def.OneFileSystem ||
		def.Host != "" ||
		def.Compression != "auto" ||
		def.SkipIfUnchanged ||
		def.LimitUpload != 0 ||
		def.LimitDownload != 0 ||
		def.ReadConcurrency != 0 {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	// Full create round-trip.
	created, err := s.CreateBackup(ctx, CreateBackupParams{
		Name:              "tuned",
		RepoID:            repo.ID,
		Sources:           []string{"/photos"},
		Excludes:          []string{"*.tmp"},
		IExcludes:         []string{"*.jpg", "*.raw"},
		ExcludeFiles:      []string{"/etc/restic.exclude"},
		ExcludeCaches:     true,
		ExcludeIfPresent:  []string{".nobackup", "CACHEDIR.TAG"},
		ExcludeLargerThan: "500M",
		OneFileSystem:     true,
		Host:              "homelab-nas",
		Compression:       "off",
		SkipIfUnchanged:   true,
		LimitUpload:       1024,
		LimitDownload:     2048,
		ReadConcurrency:   8,
	})
	if err != nil {
		t.Fatalf("CreateBackup(tuned) error = %v", err)
	}
	loaded, err := s.GetBackup(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetBackup(tuned) error = %v", err)
	}
	if len(loaded.IExcludes) != 2 || loaded.IExcludes[1] != "*.raw" ||
		len(loaded.ExcludeFiles) != 1 || loaded.ExcludeFiles[0] != "/etc/restic.exclude" ||
		!loaded.ExcludeCaches ||
		len(loaded.ExcludeIfPresent) != 2 || loaded.ExcludeIfPresent[0] != ".nobackup" ||
		loaded.ExcludeLargerThan != "500M" ||
		!loaded.OneFileSystem ||
		loaded.Host != "homelab-nas" ||
		loaded.Compression != "off" ||
		!loaded.SkipIfUnchanged ||
		loaded.LimitUpload != 1024 ||
		loaded.LimitDownload != 2048 ||
		loaded.ReadConcurrency != 8 {
		t.Fatalf("loaded backup mismatch: %+v", loaded)
	}

	// Partial update preserves untouched fields.
	newComp := "max"
	newConc := 16
	updated, err := s.UpdateBackup(ctx, created.ID, UpdateBackupParams{
		Compression:     &newComp,
		ReadConcurrency: &newConc,
	})
	if err != nil {
		t.Fatalf("UpdateBackup(partial) error = %v", err)
	}
	if updated.Compression != "max" || updated.ReadConcurrency != 16 {
		t.Fatalf("partial update did not apply: %+v", updated)
	}
	if updated.Host != "homelab-nas" || !updated.ExcludeCaches || !updated.OneFileSystem ||
		!updated.SkipIfUnchanged || updated.LimitUpload != 1024 || updated.LimitDownload != 2048 ||
		updated.ExcludeLargerThan != "500M" || len(updated.IExcludes) != 2 {
		t.Fatalf("partial update clobbered untouched fields: %+v", updated)
	}

	// Clearing fields via explicit pointer values.
	emptyStr := ""
	emptySlice := []string{}
	falseVal := false
	zeroVal := 0
	cleared, err := s.UpdateBackup(ctx, created.ID, UpdateBackupParams{
		IExcludes:         &emptySlice,
		ExcludeFiles:      &emptySlice,
		ExcludeCaches:     &falseVal,
		ExcludeIfPresent:  &emptySlice,
		ExcludeLargerThan: &emptyStr,
		OneFileSystem:     &falseVal,
		Host:              &emptyStr,
		Compression:       &emptyStr,
		SkipIfUnchanged:   &falseVal,
		LimitUpload:       &zeroVal,
		LimitDownload:     &zeroVal,
		ReadConcurrency:   &zeroVal,
	})
	if err != nil {
		t.Fatalf("UpdateBackup(clear) error = %v", err)
	}
	if len(cleared.IExcludes) != 0 || len(cleared.ExcludeFiles) != 0 || cleared.ExcludeCaches ||
		len(cleared.ExcludeIfPresent) != 0 || cleared.ExcludeLargerThan != "" || cleared.OneFileSystem ||
		cleared.Host != "" || cleared.Compression != "auto" || cleared.SkipIfUnchanged ||
		cleared.LimitUpload != 0 || cleared.LimitDownload != 0 || cleared.ReadConcurrency != 0 {
		t.Fatalf("cleared backup unexpected: %+v", cleared)
	}

	// Validation rejects bad inputs without echoing arbitrary values.
	secretValue := "super-secret-value-not-echoed"
	badCases := []struct {
		name   string
		params CreateBackupParams
	}{
		{"invalid compression", CreateBackupParams{Name: "bad-comp", RepoID: repo.ID, Compression: secretValue}},
		{"invalid exclude_larger_than", CreateBackupParams{Name: "bad-size", RepoID: repo.ID, ExcludeLargerThan: secretValue}},
		{"negative exclude_larger_than", CreateBackupParams{Name: "neg-size", RepoID: repo.ID, ExcludeLargerThan: "-10M"}},
		{"bad unit exclude_larger_than", CreateBackupParams{Name: "unit-size", RepoID: repo.ID, ExcludeLargerThan: "100X"}},
		{"IEC KiB exclude_larger_than", CreateBackupParams{Name: "kib-size", RepoID: repo.ID, ExcludeLargerThan: "256KiB"}},
		{"IEC MiB exclude_larger_than", CreateBackupParams{Name: "mib-size", RepoID: repo.ID, ExcludeLargerThan: "500MiB"}},
		{"multi-char KB exclude_larger_than", CreateBackupParams{Name: "kb-size", RepoID: repo.ID, ExcludeLargerThan: "1KB"}},
		{"hex exclude_larger_than", CreateBackupParams{Name: "hex-size", RepoID: repo.ID, ExcludeLargerThan: "0x10"}},
		{"decimal exclude_larger_than", CreateBackupParams{Name: "dec-size", RepoID: repo.ID, ExcludeLargerThan: "1.5G"}},
		{"negative limit_upload", CreateBackupParams{Name: "neg-up", RepoID: repo.ID, LimitUpload: -1}},
		{"negative limit_download", CreateBackupParams{Name: "neg-down", RepoID: repo.ID, LimitDownload: -5}},
		{"negative read_concurrency", CreateBackupParams{Name: "neg-conc", RepoID: repo.ID, ReadConcurrency: -1}},
		{"too high read_concurrency", CreateBackupParams{Name: "hi-conc", RepoID: repo.ID, ReadConcurrency: 33}},
		{"blank iexclude entry", CreateBackupParams{Name: "blank-iex", RepoID: repo.ID, IExcludes: []string{"  "}}},
		{"blank exclude_file entry", CreateBackupParams{Name: "blank-exf", RepoID: repo.ID, ExcludeFiles: []string{""}}},
		{"blank exclude_if_present entry", CreateBackupParams{Name: "blank-eip", RepoID: repo.ID, ExcludeIfPresent: []string{" "}}},
		{"control char host", CreateBackupParams{Name: "bad-host", RepoID: repo.ID, Host: "bad\nhost"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.CreateBackup(ctx, tc.params)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("CreateBackup(%s) error = %v, want ErrInvalid", tc.name, err)
			}
			if containsSecret(err.Error(), secretValue) {
				t.Fatalf("CreateBackup(%s) error echoed value: %v", tc.name, err)
			}
		})
	}
}

func containsSecret(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
