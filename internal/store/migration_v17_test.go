package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func buildV16DatabaseForV17(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v16.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 16; i++ {
		m := migrations[i]
		for _, stmt := range m.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				_ = raw.Close()
				t.Fatalf("apply v%d statement error = %v\nquery: %s", m.version, err, stmt)
			}
		}
		if m.dataWithStore != nil || m.data != nil {
			tx, err := raw.BeginTx(ctx, nil)
			if err != nil {
				_ = raw.Close()
				t.Fatalf("begin v%d data hook: %v", m.version, err)
			}
			if m.dataWithStore != nil {
				err = m.dataWithStore(ctx, tx, &Store{key: testKey(t), now: time.Now})
			} else {
				err = m.data(ctx, tx)
			}
			if err != nil {
				_ = tx.Rollback()
				_ = raw.Close()
				t.Fatalf("run v%d data hook: %v", m.version, err)
			}
			if err := tx.Commit(); err != nil {
				_ = raw.Close()
				t.Fatalf("commit v%d data hook: %v", m.version, err)
			}
		}
	}
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 16`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v16: %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO repositories (id, name, type, location, origin, password_ciphertext, created_at, updated_at)
		VALUES ('repo-v16', 'legacy-repo', 'local', '/srv/legacy', 'init', X'01', 1000, 1000)`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed v16 repo error = %v", err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO backups (id, name, repo_id, sources, excludes, tags, retention, schedule_json, managed_by, created_at, updated_at)
		VALUES ('bak-v16', 'legacy-backup', 'repo-v16', '["/data"]', '["*.tmp"]', '["daily"]', '{"keep_last":7}', '{}', 'ui', 1000, 1000)`); err != nil {
		_ = raw.Close()
		t.Fatalf("seed v16 backup error = %v", err)
	}
	return raw, path
}

func TestMigrationV17FreshDatabase(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}
	if len(migrations) != 17 {
		t.Fatalf("len(migrations) = %d, want 17", len(migrations))
	}
	for _, col := range []string{
		"iexcludes",
		"exclude_files",
		"exclude_caches",
		"exclude_if_present",
		"exclude_larger_than",
		"one_file_system",
		"host",
		"compression",
		"skip_if_unchanged",
		"limit_upload",
		"limit_download",
		"read_concurrency",
	} {
		if !tableHasColumn(t, s, "backups", col) {
			t.Fatalf("backups.%s column missing on fresh database", col)
		}
	}
	// sources table must remain untouched.
	for _, col := range []string{"iexcludes", "exclude_caches", "one_file_system", "compression", "host"} {
		if tableHasColumn(t, s, "sources", col) {
			t.Fatalf("sources.%s must not be added by migration v17", col)
		}
	}
}

func TestMigrationV17UpgradesV16PreservesRowsAndIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildV16DatabaseForV17(t)
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v16 error = %v", err)
	}
	defer s.Close()

	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}

	legacy, err := s.GetBackup(ctx, "bak-v16")
	if err != nil {
		t.Fatalf("GetBackup(bak-v16) error = %v", err)
	}
	if legacy.Name != "legacy-backup" || legacy.RepoID != "repo-v16" ||
		len(legacy.Sources) != 1 || legacy.Sources[0] != "/data" ||
		len(legacy.Excludes) != 1 || legacy.Excludes[0] != "*.tmp" ||
		len(legacy.Tags) != 1 || legacy.Tags[0] != "daily" ||
		legacy.Retention["keep_last"] != float64(7) {
		t.Fatalf("legacy backup fields corrupted after v17: %+v", legacy)
	}
	if len(legacy.IExcludes) != 0 || len(legacy.ExcludeFiles) != 0 ||
		legacy.ExcludeCaches || len(legacy.ExcludeIfPresent) != 0 ||
		legacy.ExcludeLargerThan != "" || legacy.OneFileSystem ||
		legacy.Host != "" || legacy.Compression != "auto" ||
		legacy.SkipIfUnchanged || legacy.LimitUpload != 0 ||
		legacy.LimitDownload != 0 || legacy.ReadConcurrency != 0 {
		t.Fatalf("legacy backup defaults unexpected after v17: %+v", legacy)
	}

	// Update with non-default values, then re-run v17 twice to verify idempotency.
	iex := []string{"*.jpg"}
	exFiles := []string{"/etc/restic/exclude"}
	exIf := []string{".nobackup"}
	larger := "100M"
	host := "nas-01"
	comp := "max"
	trueVal := true
	up := 2048
	down := 4096
	conc := 4
	if _, err := s.UpdateBackup(ctx, legacy.ID, UpdateBackupParams{
		IExcludes:         &iex,
		ExcludeFiles:      &exFiles,
		ExcludeCaches:     &trueVal,
		ExcludeIfPresent:  &exIf,
		ExcludeLargerThan: &larger,
		OneFileSystem:     &trueVal,
		Host:              &host,
		Compression:       &comp,
		SkipIfUnchanged:   &trueVal,
		LimitUpload:       &up,
		LimitDownload:     &down,
		ReadConcurrency:   &conc,
	}); err != nil {
		t.Fatalf("UpdateBackup() error = %v", err)
	}

	v17 := migrations[16]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := v17.data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("re-run v17 data hook error = %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	after, err := s.GetBackup(ctx, "bak-v16")
	if err != nil {
		t.Fatalf("GetBackup(bak-v16) after rerun error = %v", err)
	}
	if len(after.IExcludes) != 1 || after.IExcludes[0] != "*.jpg" ||
		len(after.ExcludeFiles) != 1 || after.ExcludeFiles[0] != "/etc/restic/exclude" ||
		!after.ExcludeCaches ||
		len(after.ExcludeIfPresent) != 1 || after.ExcludeIfPresent[0] != ".nobackup" ||
		after.ExcludeLargerThan != "100M" || !after.OneFileSystem ||
		after.Host != "nas-01" || after.Compression != "max" ||
		!after.SkipIfUnchanged || after.LimitUpload != 2048 ||
		after.LimitDownload != 4096 || after.ReadConcurrency != 4 {
		t.Fatalf("backup values lost after v17 rerun: %+v", after)
	}
}

func TestMigrationV17SQLConstraints(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "v17-constraints")
	bak := createTestBackup(t, s, repo, "v17-constraints-bak")

	cases := []struct {
		name  string
		query string
		arg   any
	}{
		{"invalid compression", `UPDATE backups SET compression = ? WHERE id = ?`, "ultra"},
		{"negative limit_upload", `UPDATE backups SET limit_upload = ? WHERE id = ?`, -1},
		{"negative limit_download", `UPDATE backups SET limit_download = ? WHERE id = ?`, -10},
		{"read_concurrency negative", `UPDATE backups SET read_concurrency = ? WHERE id = ?`, -1},
		{"read_concurrency above 32", `UPDATE backups SET read_concurrency = ? WHERE id = ?`, 33},
		{"exclude_caches non-bool", `UPDATE backups SET exclude_caches = ? WHERE id = ?`, 2},
		{"one_file_system non-bool", `UPDATE backups SET one_file_system = ? WHERE id = ?`, 2},
		{"skip_if_unchanged non-bool", `UPDATE backups SET skip_if_unchanged = ? WHERE id = ?`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.db.ExecContext(ctx, tc.query, tc.arg, bak.ID); err == nil {
				t.Fatalf("expected SQL constraint error for %s", tc.name)
			}
		})
	}
}
