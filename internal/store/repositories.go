package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/haiquand/drey/internal/secret"
)

const (
	repositoryColumns         = `id, name, type, location, managed_by, origin, password_ciphertext, created_at, updated_at`
	repositoryPasswordPurpose = "repository-password"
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
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO repositories (`+repositoryColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(params.Type), location, managedBy, string(params.Origin), []byte(sealed), now, now,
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
			if repository.Location, err = validateText("repository location", *params.Location); err != nil {
				return err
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
		repository.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE repositories
			SET name = ?, location = ?, managed_by = ?, password_ciphertext = ?, updated_at = ?
			WHERE id = ?`,
			repository.Name, repository.Location, repository.ManagedBy, []byte(repository.Password), toMillis(repository.UpdatedAt), id,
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

// DeleteRepository removes a repository; tokens, backups and runs cascade.
func (s *Store) DeleteRepository(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM repositories WHERE id = ?`, id)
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
		repository         Repository
		repoType, origin   string
		passwordCiphertext []byte
		createdAt, updated int64
	)
	if err := row.Scan(&repository.ID, &repository.Name, &repoType, &repository.Location,
		&repository.ManagedBy, &origin, &passwordCiphertext, &createdAt, &updated); err != nil {
		return nil, err
	}
	repository.Type = RepoType(repoType)
	repository.Origin = RepoOrigin(origin)
	repository.Password = secret.Ciphertext(passwordCiphertext)
	repository.CreatedAt = toTime(createdAt)
	repository.UpdatedAt = toTime(updated)
	return &repository, nil
}
