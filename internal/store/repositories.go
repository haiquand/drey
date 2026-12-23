package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

const (
	repositoryColumns             = `id, name, type, location, managed_by, origin, password_ciphertext, rest_username, rest_password_sealed, used_bytes, snapshot_count, last_status, last_error, last_checked_at, created_at, updated_at`
	repositoryPasswordPurpose     = "repository-password"
	repositoryRestPasswordPurpose = "repository-rest-password"
)

// CreateRepository inserts a repository, sealing the plaintext password with the
// Store's secret key. It returns ErrNoSecretKey when the Store was opened
// without WithSecretKey and ErrConflict when the name is taken.
func (s *Store) CreateRepository(ctx context.Context, params CreateRepositoryParams) (*Repository, error) {
	if s.key == nil {
		return nil, fmt.Errorf("store: create repository: %w", ErrNoSecretKey)
	}
	name, err := validateName("repository", params.Name)
	if err != nil {
		return nil, err
	}
	if !params.Type.valid() {
		return nil, fmt.Errorf("%w: repository type %q must be %q or %q",
			ErrInvalid, string(params.Type), RepoTypeLocal, RepoTypeREST)
	}
	location, err := validateText("repository location", params.Location)
	if err != nil {
		return nil, err
	}
	if !params.Origin.valid() {
		return nil, fmt.Errorf("%w: repository origin %q must be %q or %q",
			ErrInvalid, string(params.Origin), RepoOriginInit, RepoOriginAttach)
	}
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	if len(params.Password) == 0 {
		return nil, fmt.Errorf("%w: repository password must not be empty", ErrInvalid)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	// The row id is minted first because it is part of the GCM AAD. A
	// ciphertext copied to another repository row therefore fails to open.
	sealed, err := s.key.EncryptWithContext(params.Password, repositoryPasswordPurpose, id)
	if err != nil {
		return nil, fmt.Errorf("store: seal repository password: %w", err)
	}
	restUsername := strings.TrimSpace(params.RestUsername)
	var restSealed []byte
	if len(params.RestPassword) > 0 {
		sealedRest, err := s.key.EncryptWithContext(params.RestPassword, repositoryRestPasswordPurpose, id)
		if err != nil {
			return nil, fmt.Errorf("store: seal repository REST password: %w", err)
		}
		restSealed = []byte(sealedRest)
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO repositories (`+repositoryColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`,
		id, name, string(params.Type), location, managedBy, string(params.Origin), []byte(sealed),
		restUsername, nullableCiphertext(restSealed), 0, 0, RepoHealthNeverChecked, "", now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create repository %q: %w", name, classifyError(err))
	}
	return s.GetRepository(ctx, id)
}

// GetRepository loads a repository by id.
func (s *Store) GetRepository(ctx context.Context, id string) (*Repository, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE id = ?`, id)
	return scanRepository(row, id)
}

// GetRepositoryByName loads a repository by its unique name.
func (s *Store) GetRepositoryByName(ctx context.Context, name string) (*Repository, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+repositoryColumns+` FROM repositories WHERE name = ?`, strings.TrimSpace(name))
	return scanRepository(row, strings.TrimSpace(name))
}

// ListRepositories returns every repository ordered by name.
func (s *Store) ListRepositories(ctx context.Context) ([]Repository, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+repositoryColumns+` FROM repositories ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list repositories: %w", err)
	}
	defer rows.Close()

	repositories := make([]Repository, 0, 8)
	for rows.Next() {
		repository, err := scanRepositoryRows(rows)
		if err != nil {
			return nil, err
		}
		repositories = append(repositories, *repository)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list repositories: %w", err)
	}
	return repositories, nil
}

// DecryptRepositoryPassword opens the sealed password of a stored repository.
//
// The plaintext is handed to the caller only (restic needs it) and must never be
// logged, returned over the API or written to disk.
func (s *Store) DecryptRepositoryPassword(repository *Repository) ([]byte, error) {
	if repository == nil {
		return nil, fmt.Errorf("%w: repository is required", ErrInvalid)
	}
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt repository password: %w", ErrNoSecretKey)
	}
	if repository.Password.Empty() {
		return nil, fmt.Errorf("%w: repository %q has no stored password", ErrInvalid, repository.Name)
	}
	// Repository passwords are sealed with the row id as AAD, so opening them
	// requires the same purpose and id (see CreateRepository).
	plaintext, err := s.key.DecryptWithContext(repository.Password, repositoryPasswordPurpose, repository.ID)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt repository %q password: %w", repository.Name, err)
	}
	return plaintext, nil
}

// DecryptRepositoryRestPassword opens the sealed external REST Basic Auth
// password of a stored repository. An unconfigured REST password is ErrInvalid.
func (s *Store) DecryptRepositoryRestPassword(repository *Repository) ([]byte, error) {
	if repository == nil {
		return nil, fmt.Errorf("%w: repository is required", ErrInvalid)
	}
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt repository REST password: %w", ErrNoSecretKey)
	}
	if repository.RestPassword.Empty() {
		return nil, fmt.Errorf("%w: repository %q has no stored REST password", ErrInvalid, repository.Name)
	}
	plaintext, err := s.key.DecryptWithContext(repository.RestPassword, repositoryRestPasswordPurpose, repository.ID)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt repository %q REST password: %w", repository.Name, err)
	}
	return plaintext, nil
}

// UpdateRepository applies the non-nil fields and returns the stored row.
func (s *Store) UpdateRepository(ctx context.Context, id string, params UpdateRepositoryParams) (*Repository, error) {
	var updated *Repository
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		repository, err := scanRepository(tx.QueryRowContext(ctx,
			`SELECT `+repositoryColumns+` FROM repositories WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if repository.Name, err = validateName("repository", *params.Name); err != nil {
				return err
			}
		}
		if params.Location != nil {
			location, err := validateText("repository location", *params.Location)
			if err != nil {
				return err
			}
			if repository.Type == RepoTypeLocal {
				if normalizeLocalRepositoryLocation(repository.Location) != normalizeLocalRepositoryLocation(location) {
					return fmt.Errorf("%w: local repository location cannot be changed", ErrInvalid)
				}
				// Identical normalized local location is a no-op; keep the stored value.
			} else {
				repository.Location = location
			}
		}
		if params.ManagedBy != nil {
			if repository.ManagedBy, err = validateText("repository managed_by", *params.ManagedBy); err != nil {
				return err
			}
		}
		if len(params.Password) > 0 {
			if s.key == nil {
				return fmt.Errorf("store: update repository: %w", ErrNoSecretKey)
			}
			sealed, err := s.key.EncryptWithContext(params.Password, repositoryPasswordPurpose, repository.ID)
			if err != nil {
				return fmt.Errorf("store: seal repository password: %w", err)
			}
			repository.Password = sealed
		}
		if params.RestUsername != nil {
			repository.RestUsername = strings.TrimSpace(*params.RestUsername)
		}
		if params.ClearRestPassword {
			repository.RestPassword = nil
		}
		if len(params.RestPassword) > 0 {
			if s.key == nil {
				return fmt.Errorf("store: update repository: %w", ErrNoSecretKey)
			}
			sealed, err := s.key.EncryptWithContext(params.RestPassword, repositoryRestPasswordPurpose, repository.ID)
			if err != nil {
				return fmt.Errorf("store: seal repository REST password: %w", err)
			}
			repository.RestPassword = sealed
		}
		repository.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE repositories
			SET name = ?, location = ?, managed_by = ?, password_ciphertext = ?,
				rest_username = ?, rest_password_sealed = ?, updated_at = ?
			WHERE id = ?`,
			repository.Name, repository.Location, repository.ManagedBy, []byte(repository.Password),
			repository.RestUsername, nullableCiphertext([]byte(repository.RestPassword)),
			toMillis(repository.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update repository %q: %w", id, classifyError(err))
		}
		updated = repository
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// UpdateRepositoryStatus persists the passive health/snapshot cache fields in
// a single atomic update. It never changes repository configuration or
// UpdatedAt.
func (s *Store) UpdateRepositoryStatus(ctx context.Context, id string, params UpdateRepositoryStatusParams) (*Repository, error) {
	if params.LastStatus != nil {
		switch *params.LastStatus {
		case RepoHealthNeverChecked, RepoHealthHealthy, RepoHealthUnreachable:
		default:
			return nil, fmt.Errorf("%w: repository last_status %q must be %q, %q or %q",
				ErrInvalid, *params.LastStatus, RepoHealthNeverChecked, RepoHealthHealthy, RepoHealthUnreachable)
		}
	}
	var updated *Repository
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		repository, err := scanRepository(tx.QueryRowContext(ctx,
			`SELECT `+repositoryColumns+` FROM repositories WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.UsedBytes != nil {
			repository.UsedBytes = *params.UsedBytes
		}
		if params.SnapshotCount != nil {
			repository.SnapshotCount = *params.SnapshotCount
		}
		if params.LastStatus != nil {
			repository.LastStatus = *params.LastStatus
		}
		if params.LastError != nil {
			repository.LastError = *params.LastError
		}
		if params.LastCheckedAt != nil {
			checkedAt := params.LastCheckedAt.UTC()
			repository.LastCheckedAt = &checkedAt
		}
		if _, err := tx.ExecContext(ctx, `UPDATE repositories
			SET used_bytes = ?, snapshot_count = ?, last_status = ?, last_error = ?, last_checked_at = ?
			WHERE id = ?`,
			repository.UsedBytes, repository.SnapshotCount, repository.LastStatus,
			repository.LastError, nullableTextTimestamp(repository.LastCheckedAt), id,
		); err != nil {
			return fmt.Errorf("store: update repository %q status: %w", id, classifyError(err))
		}
		stored, err := scanRepository(tx.QueryRowContext(ctx,
			`SELECT `+repositoryColumns+` FROM repositories WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		updated = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteRepository removes a repository that is not referenced by any backup.
// A referenced repository returns ErrConflict naming the backups so callers can
// surface a 409 without deleting anything; tokens/grants cascade on success.
func (s *Store) DeleteRepository(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM repositories WHERE id = ?`, id).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("store: repository %q: %w", id, ErrNotFound)
			}
			return fmt.Errorf("store: load repository %q: %w", id, classifyError(err))
		}
		names, err := referencingBackupNames(ctx, tx, `SELECT name FROM backups WHERE repo_id = ? ORDER BY name`, id)
		if err != nil {
			return fmt.Errorf("store: check repository %q backups: %w", id, err)
		}
		if len(names) > 0 {
			return fmt.Errorf("%w: repository %q is referenced by backups: %s",
				ErrConflict, name, strings.Join(names, ", "))
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("store: delete repository %q: %w", id, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: delete repository %q: %w", id, err)
		}
		if affected == 0 {
			return fmt.Errorf("store: repository %q: %w", id, ErrNotFound)
		}
		return nil
	})
}

type scanner interface {
	Scan(dest ...any) error
}

func scanRepository(row scanner, id string) (*Repository, error) {
	repository, err := scanRepositoryRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: repository %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan repository %q: %w", id, err)
	}
	return repository, nil
}

func scanRepositoryRows(rows *sql.Rows) (*Repository, error) {
	repository, err := scanRepositoryRow(rows)
	if err != nil {
		return nil, fmt.Errorf("store: scan repository: %w", err)
	}
	return repository, nil
}

func scanRepositoryRow(row scanner) (*Repository, error) {
	var (
		repository             Repository
		repoType, origin       string
		passwordCiphertext     []byte
		restPasswordCiphertext []byte
		lastCheckedAt          sql.NullString
		createdAt, updatedAt   int64
	)
	if err := row.Scan(&repository.ID, &repository.Name, &repoType, &repository.Location,
		&repository.ManagedBy, &origin, &passwordCiphertext, &repository.RestUsername,
		&restPasswordCiphertext, &repository.UsedBytes, &repository.SnapshotCount,
		&repository.LastStatus, &repository.LastError, &lastCheckedAt,
		&createdAt, &updatedAt); err != nil {
		return nil, err
	}
	repository.Type = RepoType(repoType)
	repository.Origin = RepoOrigin(origin)
	repository.Password = secret.Ciphertext(passwordCiphertext)
	repository.RestPassword = secret.Ciphertext(restPasswordCiphertext)
	if strings.TrimSpace(repository.LastStatus) == "" {
		repository.LastStatus = RepoHealthNeverChecked
	}
	if lastCheckedAt.Valid && strings.TrimSpace(lastCheckedAt.String) != "" {
		parsed, err := parseTextTimestamp("repository", "last_checked_at", lastCheckedAt.String)
		if err != nil {
			return nil, err
		}
		repository.LastCheckedAt = &parsed
	}
	repository.CreatedAt = toTime(createdAt)
	repository.UpdatedAt = toTime(updatedAt)
	return &repository, nil
}

func normalizeLocalRepositoryLocation(location string) string {
	return filepath.Clean(strings.TrimSpace(location))
}

func nullableTextTimestamp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return formatTextTimestamp(*t)
}

func referencingBackupNames(ctx context.Context, q queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return names, nil
}
