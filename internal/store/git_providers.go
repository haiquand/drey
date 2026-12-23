package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

// GitProviderType enumerates supported Git hosting provider kinds.
type GitProviderType string

const (
	GitProviderGitHub  GitProviderType = "github"
	GitProviderGitea   GitProviderType = "gitea"
	GitProviderForgejo GitProviderType = "forgejo"
	GitProviderGitLab  GitProviderType = "gitlab"
	GitProviderGeneric GitProviderType = "generic"
)

func (t GitProviderType) valid() bool {
	switch t {
	case GitProviderGitHub, GitProviderGitea, GitProviderForgejo, GitProviderGitLab, GitProviderGeneric:
		return true
	default:
		return false
	}
}

const (
	gitProviderColumns           = `id, name, provider_type, base_url, auth_type, auth_secret_sealed, created_at, updated_at`
	gitProviderAuthSecretPurpose = "git-provider-auth-secret"
)

// GitProvider is a reusable Git credential decoupled from individual syncs.
// Sealed secrets are never part of the read model; HasAuthSecret exposes only
// their presence.
type GitProvider struct {
	ID            string
	Name          string
	ProviderType  GitProviderType
	BaseURL       string
	AuthType      GitSyncAuthType
	HasAuthSecret bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type CreateGitProviderParams struct {
	Name         string
	ProviderType GitProviderType
	BaseURL      string
	AuthType     GitSyncAuthType
	AuthSecret   []byte
}

type UpdateGitProviderParams struct {
	Name         *string
	ProviderType *GitProviderType
	BaseURL      *string
	AuthType     *GitSyncAuthType
	AuthSecret   []byte
}

func normalizeGitProviderType(value GitProviderType) (GitProviderType, error) {
	if value == "" {
		return GitProviderGeneric, nil
	}
	if !value.valid() {
		return "", fmt.Errorf("%w: git provider provider_type %q must be github, gitea, forgejo, gitlab or generic",
			ErrInvalid, string(value))
	}
	return value, nil
}

func normalizeGitProviderAuthType(value GitSyncAuthType) (GitSyncAuthType, error) {
	if value == "" {
		return GitSyncAuthNone, nil
	}
	if !value.valid() {
		return "", fmt.Errorf("%w: only Token (PAT) authentication is supported; git provider auth_type %q must be %q or %q",
			ErrInvalid, string(value), GitSyncAuthNone, GitSyncAuthToken)
	}
	return value, nil
}

// CreateGitProvider inserts a reusable Git provider credential.
func (s *Store) CreateGitProvider(ctx context.Context, params CreateGitProviderParams) (*GitProvider, error) {
	name, err := validateName("git provider", params.Name)
	if err != nil {
		return nil, err
	}
	providerType, err := normalizeGitProviderType(params.ProviderType)
	if err != nil {
		return nil, err
	}
	baseURL, err := validateText("git provider base_url", params.BaseURL)
	if err != nil {
		return nil, err
	}
	authType, err := normalizeGitProviderAuthType(params.AuthType)
	if err != nil {
		return nil, err
	}
	if authType == GitSyncAuthToken && len(params.AuthSecret) == 0 {
		return nil, fmt.Errorf("%w: git provider auth_secret is required when auth_type is token", ErrInvalid)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	var sealed []byte
	if len(params.AuthSecret) > 0 {
		if s.key == nil {
			return nil, fmt.Errorf("store: create git provider: %w", ErrNoSecretKey)
		}
		ciphertext, err := s.key.EncryptWithContext(params.AuthSecret, gitProviderAuthSecretPurpose, id)
		if err != nil {
			return nil, fmt.Errorf("store: seal git provider auth secret: %w", err)
		}
		sealed = []byte(ciphertext)
	}
	now := formatTextTimestamp(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO git_providers (`+gitProviderColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(providerType), baseURL, string(authType), nullableBytes(sealed), now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create git provider %q: %w", name, classifyError(err))
	}
	return s.GetGitProviderByID(ctx, id)
}

// GetGitProviderByID loads a Git provider by id.
func (s *Store) GetGitProviderByID(ctx context.Context, id string) (*GitProvider, error) {
	id = strings.TrimSpace(id)
	row := s.db.QueryRowContext(ctx, `SELECT `+gitProviderColumns+` FROM git_providers WHERE id = ?`, id)
	provider, _, err := scanGitProvider(row, id)
	return provider, err
}

// GetGitProvider is an alias for GetGitProviderByID.
func (s *Store) GetGitProvider(ctx context.Context, id string) (*GitProvider, error) {
	return s.GetGitProviderByID(ctx, id)
}

// GetGitProviderByName loads a Git provider by its unique name.
func (s *Store) GetGitProviderByName(ctx context.Context, name string) (*GitProvider, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+gitProviderColumns+` FROM git_providers WHERE name = ?`, trimmed)
	provider, _, err := scanGitProvider(row, trimmed)
	return provider, err
}

// ListGitProviders returns every Git provider ordered by name.
func (s *Store) ListGitProviders(ctx context.Context) ([]GitProvider, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+gitProviderColumns+` FROM git_providers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list git providers: %w", classifyError(err))
	}
	defer rows.Close()
	providers := make([]GitProvider, 0, 8)
	for rows.Next() {
		provider, _, err := scanGitProvider(rows, "")
		if err != nil {
			return nil, err
		}
		providers = append(providers, *provider)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list git providers: %w", err)
	}
	return providers, nil
}

// UpdateGitProvider applies the non-nil fields and returns the stored read model.
func (s *Store) UpdateGitProvider(ctx context.Context, id string, params UpdateGitProviderParams) (*GitProvider, error) {
	id = strings.TrimSpace(id)
	var updated *GitProvider
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		provider, ciphertext, err := scanGitProvider(tx.QueryRowContext(ctx,
			`SELECT `+gitProviderColumns+` FROM git_providers WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if provider.Name, err = validateName("git provider", *params.Name); err != nil {
				return err
			}
		}
		if params.ProviderType != nil {
			if provider.ProviderType, err = normalizeGitProviderType(*params.ProviderType); err != nil {
				return err
			}
		}
		if params.BaseURL != nil {
			if provider.BaseURL, err = validateText("git provider base_url", *params.BaseURL); err != nil {
				return err
			}
		}
		if params.AuthType != nil {
			if provider.AuthType, err = normalizeGitProviderAuthType(*params.AuthType); err != nil {
				return err
			}
		}
		if params.AuthSecret != nil {
			switch {
			case len(params.AuthSecret) == 0:
				ciphertext = nil
			case s.key == nil:
				return fmt.Errorf("store: update git provider: %w", ErrNoSecretKey)
			default:
				sealed, err := s.key.EncryptWithContext(params.AuthSecret, gitProviderAuthSecretPurpose, id)
				if err != nil {
					return fmt.Errorf("store: seal git provider auth secret: %w", err)
				}
				ciphertext = sealed
			}
		}
		if provider.AuthType == GitSyncAuthToken && len(ciphertext) == 0 {
			return fmt.Errorf("%w: git provider auth_secret is required when auth_type is token", ErrInvalid)
		}
		provider.UpdatedAt = s.now().UTC()
		if _, err := tx.ExecContext(ctx, `UPDATE git_providers
			SET name = ?, provider_type = ?, base_url = ?, auth_type = ?, auth_secret_sealed = ?, updated_at = ?
			WHERE id = ?`,
			provider.Name, string(provider.ProviderType), provider.BaseURL, string(provider.AuthType),
			nullableCiphertext(ciphertext), formatTextTimestamp(provider.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update git provider %q: %w", id, classifyError(err))
		}
		stored, _, err := scanGitProvider(tx.QueryRowContext(ctx,
			`SELECT `+gitProviderColumns+` FROM git_providers WHERE id = ?`, id), id)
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

// CountGitSyncsByProvider returns how many git_syncs rows reference providerID.
func (s *Store) CountGitSyncsByProvider(ctx context.Context, providerID string) (int, error) {
	providerID = strings.TrimSpace(providerID)
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM git_syncs WHERE provider_id = ?`, providerID).Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count syncs for git provider %q: %w", providerID, classifyError(err))
	}
	return count, nil
}

// DeleteGitProvider removes a provider. A provider still referenced by a
// git_sync is protected by ON DELETE RESTRICT and returns ErrConflict.
func (s *Store) DeleteGitProvider(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	result, err := s.db.ExecContext(ctx, `DELETE FROM git_providers WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete git provider %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete git provider %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: git provider %q: %w", id, ErrNotFound)
	}
	return nil
}

// DecryptGitProviderAuthSecret opens the sealed auth secret for internal callers.
func (s *Store) DecryptGitProviderAuthSecret(ctx context.Context, id string) ([]byte, error) {
	id = strings.TrimSpace(id)
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt git provider auth secret: %w", ErrNoSecretKey)
	}
	var ciphertext []byte
	err := s.db.QueryRowContext(ctx, `SELECT auth_secret_sealed FROM git_providers WHERE id = ?`, id).Scan(&ciphertext)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("store: git provider %q: %w", id, ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("store: load git provider %q auth secret: %w", id, err)
	case len(ciphertext) == 0:
		return nil, fmt.Errorf("%w: git provider %q has no stored auth secret", ErrInvalid, id)
	}
	plaintext, err := s.key.DecryptWithContext(secret.Ciphertext(ciphertext), gitProviderAuthSecretPurpose, id)
	if err == nil {
		return plaintext, nil
	}
	// Migration v11 copies pre-existing sync-level sealed secrets verbatim. Try
	// decrypting with the legacy sync purpose/AAD for the bound sync before
	// surfacing a decrypt failure.
	var legacySyncID string
	legacyErr := s.db.QueryRowContext(ctx, `SELECT id FROM git_syncs WHERE provider_id = ? AND auth_secret_sealed = ? LIMIT 1`, id, ciphertext).Scan(&legacySyncID)
	if legacyErr == nil {
		legacy, decryptErr := s.key.DecryptWithContext(secret.Ciphertext(ciphertext), gitSyncAuthSecretPurpose, legacySyncID)
		if decryptErr == nil {
			return legacy, nil
		}
	}
	return nil, fmt.Errorf("store: decrypt git provider %q auth secret: %w", id, err)
}

func nullableBytes(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

func scanGitProvider(row scanner, id string) (*GitProvider, secret.Ciphertext, error) {
	var (
		provider                        GitProvider
		providerType, baseURL, authType string
		ciphertext                      []byte
		createdAt, updatedAt            string
	)
	if err := row.Scan(&provider.ID, &provider.Name, &providerType, &baseURL, &authType, &ciphertext, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, nil, ErrNotFound
			}
			return nil, nil, fmt.Errorf("store: git provider %q: %w", id, ErrNotFound)
		}
		return nil, nil, fmt.Errorf("store: scan git provider: %w", err)
	}
	provider.ProviderType = GitProviderType(providerType)
	provider.BaseURL = baseURL
	provider.AuthType = GitSyncAuthType(authType)
	provider.HasAuthSecret = len(ciphertext) > 0
	var err error
	if provider.CreatedAt, err = parseTextTimestamp("git provider", "created_at", createdAt); err != nil {
		return nil, nil, err
	}
	if provider.UpdatedAt, err = parseTextTimestamp("git provider", "updated_at", updatedAt); err != nil {
		return nil, nil, err
	}
	return &provider, secret.Ciphertext(ciphertext), nil
}
