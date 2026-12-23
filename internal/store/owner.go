package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Owner auth errors.
var (
	// ErrSessionExpired reports an owner session whose expires_at is in the past.
	ErrSessionExpired = errors.New("store: session expired")
	// ErrSessionInvalid reports a token that does not match a stored session hash.
	ErrSessionInvalid = errors.New("store: invalid session")
)

// dummySessionHash is compared against for unknown sessions so verification
// costs the same whether or not the row exists.
var dummySessionHash = strings.Repeat("0", 64)

// OwnerAccount is the single owner account row (id = 1). PasswordHash is the
// bcrypt/Argon2id verifier and is never serialised to API responses.
type OwnerAccount struct {
	ID           int
	Username     string
	PasswordHash string `json:"-"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// CreateOwnerAccountParams describes the single owner account to create.
type CreateOwnerAccountParams struct {
	Username     string
	PasswordHash string
	// Preferences optionally seeds owner_account.preferences_json atomically
	// with account creation. Nil persists the documented defaults.
	Preferences *OwnerPreferences
}

// UpdateOwnerAccountParams applies the non-nil fields to the owner account.
type UpdateOwnerAccountParams struct {
	Username     *string
	PasswordHash *string
}

// OwnerSession is an authenticated owner session. Only the SHA-256 hash of the
// token is stored; the plaintext never reaches the database.
type OwnerSession struct {
	ID        string
	TokenHash string `json:"-"`
	ExpiresAt time.Time
	CreatedAt time.Time
}

// CreateOwnerSessionParams describes a new owner session.
type CreateOwnerSessionParams struct {
	TokenHash string
	ExpiresAt time.Time
}

const ownerAccountColumns = `id, username, password_hash, created_at, updated_at`
const ownerSessionColumns = `id, token_hash, expires_at, created_at`

// CreateOwnerAccount inserts the single owner account (id = 1). A second setup
// returns ErrConflict.
func (s *Store) CreateOwnerAccount(ctx context.Context, params CreateOwnerAccountParams) (*OwnerAccount, error) {
	username, err := validateText("owner username", params.Username)
	if err != nil {
		return nil, err
	}
	passwordHash, err := validateText("owner password hash", params.PasswordHash)
	if err != nil {
		return nil, err
	}
	prefs := DefaultOwnerPreferences()
	if params.Preferences != nil {
		normalized, err := NormalizeOwnerPreferences(*params.Preferences)
		if err != nil {
			return nil, err
		}
		prefs = normalized
	}
	encodedPrefs, err := marshalOwnerPreferencesEnvelope("", "1", prefs)
	if err != nil {
		return nil, err
	}
	now := formatTextTimestamp(s.now())
	if err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO owner_account
			(id, username, password_hash, created_at, updated_at, preferences_json)
			VALUES (1, ?, ?, ?, ?, ?)`, username, passwordHash, now, now, encodedPrefs); err != nil {
			return fmt.Errorf("store: create owner account: %w", classifyError(err))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return s.GetOwnerAccount(ctx)
}

// GetOwnerAccount loads the single owner account. It returns ErrNotFound when
// setup has not run yet.
func (s *Store) GetOwnerAccount(ctx context.Context) (*OwnerAccount, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+ownerAccountColumns+` FROM owner_account WHERE id = 1`)
	return scanOwnerAccount(row)
}

// IsOwnerInitialized reports whether the owner account has been created.
func (s *Store) IsOwnerInitialized(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM owner_account WHERE id = 1`).Scan(&count); err != nil {
		return false, fmt.Errorf("store: check owner account: %w", classifyError(err))
	}
	return count > 0, nil
}

// UpdateOwnerAccount updates the single owner account and returns the stored
// row. It returns ErrNotFound when setup has not run yet.
func (s *Store) UpdateOwnerAccount(ctx context.Context, params UpdateOwnerAccountParams) (*OwnerAccount, error) {
	var updated *OwnerAccount
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		current, err := scanOwnerAccount(tx.QueryRowContext(ctx,
			`SELECT `+ownerAccountColumns+` FROM owner_account WHERE id = 1`))
		if err != nil {
			return err
		}
		if params.Username != nil {
			if current.Username, err = validateText("owner username", *params.Username); err != nil {
				return err
			}
		}
		if params.PasswordHash != nil {
			if current.PasswordHash, err = validateText("owner password hash", *params.PasswordHash); err != nil {
				return err
			}
		}
		updatedAt := formatTextTimestamp(s.now())
		if _, err := tx.ExecContext(ctx, `UPDATE owner_account
			SET username = ?, password_hash = ?, updated_at = ? WHERE id = 1`,
			current.Username, current.PasswordHash, updatedAt); err != nil {
			return fmt.Errorf("store: update owner account: %w", classifyError(err))
		}
		stored, err := scanOwnerAccount(tx.QueryRowContext(ctx,
			`SELECT `+ownerAccountColumns+` FROM owner_account WHERE id = 1`))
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

// UpdateOwnerPasswordAndRevokeSessions updates the owner password hash and
// deletes every existing owner session in one transaction. The caller must
// issue a fresh login after this succeeds.
func (s *Store) UpdateOwnerPasswordAndRevokeSessions(ctx context.Context, passwordHash string) (*OwnerAccount, int64, error) {
	passwordHash, err := validateText("owner password hash", passwordHash)
	if err != nil {
		return nil, 0, err
	}
	var (
		updated *OwnerAccount
		revoked int64
	)
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		updatedAt := formatTextTimestamp(s.now())
		result, err := tx.ExecContext(ctx, `UPDATE owner_account
			SET password_hash = ?, updated_at = ? WHERE id = 1`, passwordHash, updatedAt)
		if err != nil {
			return fmt.Errorf("store: update owner password: %w", classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: update owner password: %w", err)
		}
		if affected == 0 {
			return fmt.Errorf("store: owner account: %w", ErrNotFound)
		}
		stored, err := scanOwnerAccount(tx.QueryRowContext(ctx,
			`SELECT `+ownerAccountColumns+` FROM owner_account WHERE id = 1`))
		if err != nil {
			return err
		}
		updated = stored
		deleteResult, err := tx.ExecContext(ctx, `DELETE FROM owner_sessions`)
		if err != nil {
			return fmt.Errorf("store: revoke owner sessions: %w", classifyError(err))
		}
		revoked, err = deleteResult.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: revoke owner sessions: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return updated, revoked, nil
}

// DeleteOwnerAccount removes the owner account. It returns ErrNotFound when no
// account exists.
func (s *Store) DeleteOwnerAccount(ctx context.Context) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM owner_account WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("store: delete owner account: %w", classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete owner account: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("store: owner account: %w", ErrNotFound)
	}
	return nil
}

func scanOwnerAccount(row scanner) (*OwnerAccount, error) {
	var (
		account              OwnerAccount
		createdAt, updatedAt string
	)
	if err := row.Scan(&account.ID, &account.Username, &account.PasswordHash,
		&createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: owner account: %w", ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan owner account: %w", err)
	}
	var err error
	account.CreatedAt, err = parseTextTimestamp("owner account", "created_at", createdAt)
	if err != nil {
		return nil, err
	}
	account.UpdatedAt, err = parseTextTimestamp("owner account", "updated_at", updatedAt)
	if err != nil {
		return nil, err
	}
	return &account, nil
}

// CreateOwnerSession stores a new owner session. tokenHash must be the hex
// SHA-256 hash of the plaintext session token.
func (s *Store) CreateOwnerSession(ctx context.Context, params CreateOwnerSessionParams) (*OwnerSession, error) {
	tokenHash, err := validateText("owner session token hash", params.TokenHash)
	if err != nil {
		return nil, err
	}
	if params.ExpiresAt.IsZero() {
		return nil, fmt.Errorf("%w: owner session expires_at is required", ErrInvalid)
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO owner_sessions (`+ownerSessionColumns+`)
		VALUES (?, ?, ?, ?)`,
		id, tokenHash, formatTextTimestamp(params.ExpiresAt), formatTextTimestamp(now),
	); err != nil {
		return nil, fmt.Errorf("store: create owner session: %w", classifyError(err))
	}
	return s.GetOwnerSession(ctx, id)
}

// CreateOwnerSessionWithHash is an alias for CreateOwnerSession.
func (s *Store) CreateOwnerSessionWithHash(ctx context.Context, tokenHash string, expiresAt time.Time) (*OwnerSession, error) {
	return s.CreateOwnerSession(ctx, CreateOwnerSessionParams{TokenHash: tokenHash, ExpiresAt: expiresAt})
}

// GetOwnerSession loads a session by id.
func (s *Store) GetOwnerSession(ctx context.Context, id string) (*OwnerSession, error) {
	id = strings.TrimSpace(id)
	row := s.db.QueryRowContext(ctx, `SELECT `+ownerSessionColumns+` FROM owner_sessions WHERE id = ?`, id)
	return scanOwnerSession(row, id)
}

// GetOwnerSessionByTokenHash loads a session by its token hash without expiry
// verification. Use VerifyOwnerSession for authentication decisions.
func (s *Store) GetOwnerSessionByTokenHash(ctx context.Context, tokenHash string) (*OwnerSession, error) {
	tokenHash = strings.TrimSpace(tokenHash)
	row := s.db.QueryRowContext(ctx, `SELECT `+ownerSessionColumns+` FROM owner_sessions WHERE token_hash = ?`, tokenHash)
	return scanOwnerSession(row, "")
}

// VerifyOwnerSession resolves a token hash to its session using a constant-time
// comparison and rejects expired sessions. Expired rows are removed lazily.
func (s *Store) VerifyOwnerSession(ctx context.Context, tokenHash string, now time.Time) (*OwnerSession, error) {
	tokenHash = strings.TrimSpace(tokenHash)
	if tokenHash == "" {
		subtle.ConstantTimeCompare([]byte(dummySessionHash), []byte(tokenHash))
		return nil, ErrSessionInvalid
	}
	session, err := s.GetOwnerSessionByTokenHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			subtle.ConstantTimeCompare([]byte(dummySessionHash), []byte(tokenHash))
			return nil, ErrSessionInvalid
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(session.TokenHash), []byte(tokenHash)) != 1 {
		return nil, ErrSessionInvalid
	}
	if now.IsZero() {
		now = s.now()
	}
	if !session.ExpiresAt.After(now) {
		_ = s.DeleteOwnerSession(ctx, session.ID)
		return nil, ErrSessionExpired
	}
	return session, nil
}

// DeleteOwnerSession removes one session by id.
func (s *Store) DeleteOwnerSession(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	result, err := s.db.ExecContext(ctx, `DELETE FROM owner_sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete owner session: %w", classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete owner session: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("store: owner session: %w", ErrNotFound)
	}
	return nil
}

// DeleteOwnerSessionByTokenHash removes the session matching tokenHash.
func (s *Store) DeleteOwnerSessionByTokenHash(ctx context.Context, tokenHash string) error {
	tokenHash = strings.TrimSpace(tokenHash)
	result, err := s.db.ExecContext(ctx, `DELETE FROM owner_sessions WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return fmt.Errorf("store: delete owner session by token hash: %w", classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete owner session by token hash: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("store: owner session: %w", ErrNotFound)
	}
	return nil
}

// DeleteExpiredOwnerSessions removes sessions expiring at or before now.
func (s *Store) DeleteExpiredOwnerSessions(ctx context.Context, now time.Time) (int64, error) {
	if now.IsZero() {
		now = s.now()
	}
	result, err := s.db.ExecContext(ctx, `DELETE FROM owner_sessions WHERE expires_at <= ?`,
		formatTextTimestamp(now))
	if err != nil {
		return 0, fmt.Errorf("store: delete expired owner sessions: %w", classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: delete expired owner sessions: %w", err)
	}
	return affected, nil
}

// ListOwnerSessions returns every owner session ordered by creation time.
func (s *Store) ListOwnerSessions(ctx context.Context) ([]OwnerSession, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ownerSessionColumns+`
		FROM owner_sessions ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list owner sessions: %w", classifyError(err))
	}
	defer rows.Close()
	sessions := make([]OwnerSession, 0, 8)
	for rows.Next() {
		session, err := scanOwnerSession(rows, "")
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, *session)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list owner sessions: %w", err)
	}
	return sessions, nil
}

func scanOwnerSession(row scanner, id string) (*OwnerSession, error) {
	var (
		session              OwnerSession
		expiresAt, createdAt string
	)
	if err := row.Scan(&session.ID, &session.TokenHash, &expiresAt, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, fmt.Errorf("store: owner session: %w", ErrNotFound)
			}
			return nil, fmt.Errorf("store: owner session %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan owner session: %w", err)
	}
	var err error
	if session.ExpiresAt, err = parseTextTimestamp("owner session", "expires_at", expiresAt); err != nil {
		return nil, err
	}
	if session.CreatedAt, err = parseTextTimestamp("owner session", "created_at", createdAt); err != nil {
		return nil, err
	}
	return &session, nil
}
