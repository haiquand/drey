package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

func buildLegacyV11DBForV12ImplTest(t *testing.T) (*sql.DB, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy-v11.db")
	raw, err := sql.Open(driverName, dsn(path))
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	for i := 0; i < 11; i++ {
		m := migrations[i]
		for _, stmt := range m.statements {
			if _, err := raw.ExecContext(ctx, stmt); err != nil {
				_ = raw.Close()
				t.Fatalf("apply v%d statement error = %v\nquery: %s", m.version, err, stmt)
			}
		}
		if m.data != nil || m.dataWithStore != nil {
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
	if _, err := raw.ExecContext(ctx, `PRAGMA user_version = 11`); err != nil {
		_ = raw.Close()
		t.Fatalf("set v11 user_version error = %v", err)
	}
	return raw, path
}

func TestWave1AImplMigrationV12AddsRepositoryAuthAndStatusColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, path := buildLegacyV11DBForV12ImplTest(t)
	seed := []string{
		`INSERT INTO repositories (id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at)
		 VALUES ('repo-v11', 'legacy-v11', 'local', '/srv/legacy', 'ui', 'init', x'00', 1, 1)`,
		`INSERT INTO repo_tokens (id, repo_id, name, token_prefix, token_fingerprint, token_hash, append_only, created_at, revoked_at)
		 VALUES ('token-v11', 'repo-v11', 'legacy-agent', 'drey_legacy12', 'fp', 'hash-v11', 0, 2, NULL)`,
	}
	for _, stmt := range seed {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("seed v11 error = %v\nquery: %s", err, stmt)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close v11 database error = %v", err)
	}

	s, err := Open(ctx, path, WithSecretKey(testKey(t)))
	if err != nil {
		t.Fatalf("Open() after v11 error = %v", err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != len(migrations) {
		t.Fatalf("SchemaVersion() = %d, %v, want %d", version, err, len(migrations))
	}

	repo, err := s.GetRepository(ctx, "repo-v11")
	if err != nil {
		t.Fatalf("GetRepository(legacy) error = %v", err)
	}
	if repo.RestUsername != "" || !repo.RestPassword.Empty() || repo.UsedBytes != 0 ||
		repo.SnapshotCount != 0 || repo.LastStatus != RepoHealthNeverChecked ||
		repo.LastError != "" || repo.LastCheckedAt != nil {
		t.Fatalf("v12 repository defaults = %+v", repo)
	}
	token, err := s.GetRepoToken(ctx, "token-v11")
	if err != nil {
		t.Fatalf("GetRepoToken(legacy) error = %v", err)
	}
	if token.LastUsedAt != nil {
		t.Fatalf("legacy token last_used_at = %v, want nil", token.LastUsedAt)
	}
	// Legacy token prefixes fall back to the previous display style.
	if token.Masked() != "drey_legacy12…" {
		t.Fatalf("legacy token Masked() = %q", token.Masked())
	}

	for _, column := range []string{
		"rest_username", "rest_password_sealed", "used_bytes", "snapshot_count",
		"last_status", "last_error", "last_checked_at",
	} {
		if !tableHasColumn(t, s, "repositories", column) {
			t.Fatalf("repositories.%s missing after v12", column)
		}
	}
	if !tableHasColumn(t, s, "repo_tokens", "last_used_at") {
		t.Fatal("repo_tokens.last_used_at missing after v12")
	}

	// Re-running the data hook is idempotent.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateV12Data(ctx, tx); err != nil {
			_ = tx.Rollback()
			t.Fatalf("migrateV12Data() error = %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestWave1AImplMigrationV12RejectsInvalidLastStatus(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "status-check")
	bad := "broken"
	if _, err := s.UpdateRepositoryStatus(ctx, repo.ID, UpdateRepositoryStatusParams{LastStatus: &bad}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateRepositoryStatus(invalid) error = %v, want ErrInvalid", err)
	}
}

func TestWave1AImplRepositoryRestAuthSealedAndUpdateSemantics(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()
	const restPassword = "rest-basic-secret-value"
	repo, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name:         "rest-auth",
		Type:         RepoTypeREST,
		Location:     "rest:https://restic.example.com/repo",
		Origin:       RepoOriginInit,
		Password:     []byte("repo-master-password"),
		RestUsername: "basic-user",
		RestPassword: []byte(restPassword),
	})
	if err != nil {
		t.Fatalf("CreateRepository(rest auth) error = %v", err)
	}
	if repo.RestUsername != "basic-user" || repo.RestPassword.Empty() {
		t.Fatalf("stored rest auth = username %q sealed %d bytes", repo.RestUsername, len(repo.RestPassword))
	}
	if strings.Contains(string(repo.RestPassword), restPassword) {
		t.Fatal("stored REST ciphertext contains plaintext")
	}
	var raw []byte
	if err := s.db.QueryRowContext(ctx, `SELECT rest_password_sealed FROM repositories WHERE id = ?`, repo.ID).Scan(&raw); err != nil {
		t.Fatalf("read raw rest ciphertext error = %v", err)
	}
	if strings.Contains(string(raw), restPassword) {
		t.Fatal("database rest_password_sealed contains plaintext")
	}
	decrypted, err := s.DecryptRepositoryRestPassword(repo)
	if err != nil || string(decrypted) != restPassword {
		t.Fatalf("DecryptRepositoryRestPassword() = %q, %v", decrypted, err)
	}
	if rendered := fmt.Sprintf("%+v", *repo); strings.Contains(rendered, restPassword) {
		t.Fatal("repository rendering leaks REST password")
	}
	other, err := s.CreateRepository(ctx, CreateRepositoryParams{
		Name: "other-rest", Type: RepoTypeREST, Location: "rest:https://restic.example.com/other",
		Origin: RepoOriginInit, Password: []byte("pw"),
		RestUsername: "other", RestPassword: []byte("other-secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.key.DecryptWithContext(repo.RestPassword, repositoryRestPasswordPurpose, other.ID); !errors.Is(err, secret.ErrDecrypt) {
		t.Fatalf("cross-row REST ciphertext decrypt error = %v, want ErrDecrypt", err)
	}

	// Changing only the username preserves the sealed REST password.
	newUser := "renamed-user"
	updated, err := s.UpdateRepository(ctx, repo.ID, UpdateRepositoryParams{RestUsername: &newUser})
	if err != nil {
		t.Fatalf("UpdateRepository(username) error = %v", err)
	}
	if updated.RestUsername != newUser || string(updated.RestPassword) != string(repo.RestPassword) {
		t.Fatalf("username-only update changed sealed REST password: %+v", updated)
	}

	// An explicit new REST password reseals new ciphertext.
	updated, err = s.UpdateRepository(ctx, repo.ID, UpdateRepositoryParams{RestPassword: []byte("new-rest-secret")})
	if err != nil {
		t.Fatalf("UpdateRepository(rest password) error = %v", err)
	}
	if string(updated.RestPassword) == string(repo.RestPassword) {
		t.Fatal("REST password ciphertext was not resealed")
	}
	decrypted, err = s.DecryptRepositoryRestPassword(updated)
	if err != nil || string(decrypted) != "new-rest-secret" {
		t.Fatalf("decrypted rotated REST password = %q, %v", decrypted, err)
	}

	// Clearing removes the sealed password.
	cleared, err := s.UpdateRepository(ctx, repo.ID, UpdateRepositoryParams{ClearRestPassword: true})
	if err != nil {
		t.Fatalf("UpdateRepository(clear) error = %v", err)
	}
	if !cleared.RestPassword.Empty() {
		t.Fatal("ClearRestPassword left ciphertext behind")
	}
	if _, err := s.DecryptRepositoryRestPassword(cleared); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DecryptRepositoryRestPassword(cleared) error = %v, want ErrInvalid", err)
	}
}

func TestWave1AImplRepositoryStatusCacheUpdate(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "passive-status")
	checkedAt := time.Date(2026, 7, 1, 2, 3, 4, 5, time.UTC)
	used := int64(4096)
	count := 3
	status := RepoHealthHealthy
	empty := ""
	updated, err := s.UpdateRepositoryStatus(ctx, repo.ID, UpdateRepositoryStatusParams{
		UsedBytes: &used, SnapshotCount: &count, LastStatus: &status,
		LastError: &empty, LastCheckedAt: &checkedAt,
	})
	if err != nil {
		t.Fatalf("UpdateRepositoryStatus() error = %v", err)
	}
	if updated.UsedBytes != used || updated.SnapshotCount != count || updated.LastStatus != status ||
		updated.LastError != "" || updated.LastCheckedAt == nil || !updated.LastCheckedAt.Equal(checkedAt) {
		t.Fatalf("updated status cache = %+v", updated)
	}
	// Partial update leaves other cache fields untouched.
	errMsg := "connection refused"
	unreachable := RepoHealthUnreachable
	partial, err := s.UpdateRepositoryStatus(ctx, repo.ID, UpdateRepositoryStatusParams{
		LastStatus: &unreachable, LastError: &errMsg,
	})
	if err != nil {
		t.Fatalf("partial UpdateRepositoryStatus() error = %v", err)
	}
	if partial.UsedBytes != used || partial.SnapshotCount != count || partial.LastStatus != unreachable ||
		partial.LastError != errMsg || partial.LastCheckedAt == nil || !partial.LastCheckedAt.Equal(checkedAt) {
		t.Fatalf("partial status cache = %+v", partial)
	}
	if partial.Name != repo.Name || partial.Location != repo.Location || !partial.UpdatedAt.Equal(repo.UpdatedAt) {
		t.Fatalf("status cache write changed config fields: %+v", partial)
	}
	if _, err := s.GetRepository(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRepository(missing) error = %v", err)
	}
}

func TestWave1AImplRepositoryDeleteConflictListsBackupNames(t *testing.T) {
	t.Parallel()
	s := openFreshTestStore(t)
	ctx := context.Background()
	repo := createTestRepo(t, s, "delete-named")
	createTestBackup(t, s, repo, "zeta-backup")
	createTestBackup(t, s, repo, "alpha-backup")
	err := s.DeleteRepository(ctx, repo.ID)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteRepository() error = %v, want ErrConflict", err)
	}
	if !strings.Contains(err.Error(), "alpha-backup, zeta-backup") {
		t.Fatalf("DeleteRepository() error = %v, want sorted backup names", err)
	}
	if _, getErr := s.GetRepository(ctx, repo.ID); getErr != nil {
		t.Fatalf("repository was deleted despite conflict: %v", getErr)
	}
}
