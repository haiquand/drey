package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// OwnerAPITokenScheme is the fixed prefix of generated owner personal access
// tokens.
const OwnerAPITokenScheme = "drey_pat_"

// ownerAPITokenTouchWindow throttles last_used_at writes for personal access
// tokens so a busy automation client does not write SQLite on every request.
const ownerAPITokenTouchWindow = time.Minute

const ownerAPITokenColumns = `id, name, token_prefix, token_fingerprint, token_hash,
	last_used_at, revoked_at, expires_at, created_at`

// ownerAPITokenPrefixLen keeps the scheme plus 4 random characters so the
// masked display can show a stable suffixed tail.
const ownerAPITokenPrefixLen = len(OwnerAPITokenScheme) + 4

// OwnerAPIToken is a personal access token for the owner account. Only the
// SHA-256 hash is stored; the plaintext is returned once on creation.
type OwnerAPIToken struct {
	ID               string
	Name             string
	TokenPrefix      string
	TokenFingerprint string
	TokenHash        string `json:"-"`
	LastUsedAt       *time.Time
	RevokedAt        *time.Time
	ExpiresAt        *time.Time
	CreatedAt        time.Time
}

// Revoked reports whether the token has been revoked.
func (t OwnerAPIToken) Revoked() bool { return t.RevokedAt != nil }

// Masked returns the display form of the token, safe for lists and logs.
// New PATs render as drey_pat_••••xxxx (last four random characters); legacy
// shorter prefixes keep the previous <prefix>… form.
func (t OwnerAPIToken) Masked() string {
	if t.TokenPrefix == "" {
		return "…"
	}
	if strings.HasPrefix(t.TokenPrefix, OwnerAPITokenScheme) {
		randomPart := strings.TrimPrefix(t.TokenPrefix, OwnerAPITokenScheme)
		if len(randomPart) >= 4 {
			return OwnerAPITokenScheme + "••••" + randomPart[len(randomPart)-4:]
		}
	}
	return t.TokenPrefix + "…"
}

// CreateOwnerAPIToken mints a personal access token. Only the SHA-256 hash,
// 12-character prefix and 16-character fingerprint are stored; the plaintext is
// returned exactly once and cannot be recovered.
func (s *Store) CreateOwnerAPIToken(ctx context.Context, name string) (*OwnerAPIToken, string, error) {
	return s.CreateOwnerAPITokenWithExpiry(ctx, name, nil)
}

// CreateOwnerAPITokenWithExpiry mints a personal access token that expires at
// expiresAt (nil means never expires). Only the SHA-256 hash, prefix and
// fingerprint are stored; the plaintext is returned exactly once.
func (s *Store) CreateOwnerAPITokenWithExpiry(ctx context.Context, name string, expiresAt *time.Time) (*OwnerAPIToken, string, error) {
	name, err := validateName("API token", name)
	if err != nil {
		return nil, "", err
	}
	generated, err := generatePrefixedTokenWithPrefixLen(OwnerAPITokenScheme, ownerAPITokenPrefixLen)
	if err != nil {
		return nil, "", err
	}
	id, err := newID()
	if err != nil {
		return nil, "", err
	}
	now := formatTextTimestamp(s.now())
	var expiresValue any
	if expiresAt != nil {
		expiresValue = formatTextTimestamp(*expiresAt)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO owner_api_tokens (`+ownerAPITokenColumns+`)
		VALUES (?, ?, ?, ?, ?, NULL, NULL, ?, ?)`,
		id, name, generated.prefix, generated.fingerprint, generated.hash, expiresValue, now,
	); err != nil {
		return nil, "", fmt.Errorf("store: create API token %q: %w", name, classifyError(err))
	}
	token, err := s.GetOwnerAPIToken(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return token, generated.plaintext, nil
}

// GetOwnerAPIToken loads a personal access token by id.
func (s *Store) GetOwnerAPIToken(ctx context.Context, id string) (*OwnerAPIToken, error) {
	id = strings.TrimSpace(id)
	row := s.db.QueryRowContext(ctx, `SELECT `+ownerAPITokenColumns+`
		FROM owner_api_tokens WHERE id = ?`, id)
	return scanOwnerAPIToken(row, id)
}

// ListOwnerAPITokens returns every personal access token ordered by creation
// time and name. TokenHash is never part of the serialised model.
func (s *Store) ListOwnerAPITokens(ctx context.Context) ([]OwnerAPIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+ownerAPITokenColumns+`
		FROM owner_api_tokens ORDER BY created_at, name`)
	if err != nil {
		return nil, fmt.Errorf("store: list API tokens: %w", classifyError(err))
	}
	defer rows.Close()

	tokens := make([]OwnerAPIToken, 0, 8)
	for rows.Next() {
		token, err := scanOwnerAPIToken(rows, "")
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, *token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list API tokens: %w", err)
	}
	return tokens, nil
}

// VerifyOwnerAPIToken resolves a plaintext drey_pat_ token to its row using a
// constant-time comparison of the SHA-256 hash. Revoked tokens return
// ErrTokenRevoked and unknown tokens return ErrTokenInvalid.
//
// Legacy audit guard: a PAT whose created_at is strictly before the singleton
// owner account's created_at could only have been minted during the pre-fix
// vulnerable build window before setup. Such tokens are treated as revoked
// (and lazily marked revoked_at best-effort). A token created at or after the
// owner account timestamp is accepted. When no owner account exists yet the
// legacy check is skipped; requireAdmin still blocks token routes pre-setup.
func (s *Store) VerifyOwnerAPIToken(ctx context.Context, plaintext string) (*OwnerAPIToken, error) {
	sum := sha256.Sum256([]byte(plaintext))
	computed := hex.EncodeToString(sum[:])

	row := s.db.QueryRowContext(ctx, `SELECT `+ownerAPITokenColumns+`
		FROM owner_api_tokens WHERE token_hash = ?`, computed)
	token, err := scanOwnerAPIToken(row, "")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Burn the same comparison an existing token would cost so the
			// miss path is not measurably faster.
			subtle.ConstantTimeCompare([]byte(dummyTokenHash), []byte(computed))
			return nil, ErrTokenInvalid
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(token.TokenHash), []byte(computed)) != 1 {
		return nil, ErrTokenInvalid
	}
	if token.Revoked() {
		return nil, fmt.Errorf("store: API token %q: %w", token.ID, ErrTokenRevoked)
	}
	if token.ExpiresAt != nil && !token.ExpiresAt.After(s.now()) {
		return nil, fmt.Errorf("store: API token %q: %w", token.ID, ErrTokenExpired)
	}
	owner, err := s.GetOwnerAccount(ctx)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("store: verify API token owner: %w", err)
	}
	if err == nil && token.CreatedAt.Before(owner.CreatedAt) {
		_, _ = s.db.ExecContext(ctx, `UPDATE owner_api_tokens
			SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
			formatTextTimestamp(s.now()), token.ID)
		return nil, fmt.Errorf("store: API token %q: %w", token.ID, ErrTokenRevoked)
	}
	return token, nil
}

// TouchOwnerAPIToken updates last_used_at, throttled to one write per minute
// per token. The first successful use always writes the timestamp.
func (s *Store) TouchOwnerAPIToken(ctx context.Context, id string, now time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: API token id must not be empty", ErrInvalid)
	}
	if now.IsZero() {
		now = s.now()
	}
	cutoff := formatTextTimestamp(now.Add(-ownerAPITokenTouchWindow))
	result, err := s.db.ExecContext(ctx, `UPDATE owner_api_tokens SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		formatTextTimestamp(now), id, cutoff)
	if err != nil {
		return fmt.Errorf("store: touch API token %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: touch API token %q: %w", id, err)
	}
	if affected == 0 {
		if _, err := s.GetOwnerAPIToken(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// RevokeOwnerAPIToken marks a personal access token as revoked. Revoking an
// already revoked token is a no-op, so the operation is safe to retry.
func (s *Store) RevokeOwnerAPIToken(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		token, err := scanOwnerAPIToken(tx.QueryRowContext(ctx,
			`SELECT `+ownerAPITokenColumns+` FROM owner_api_tokens WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if token.Revoked() {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE owner_api_tokens SET revoked_at = ? WHERE id = ?`,
			formatTextTimestamp(s.now()), id); err != nil {
			return fmt.Errorf("store: revoke API token %q: %w", id, classifyError(err))
		}
		return nil
	})
}

func scanOwnerAPIToken(row scanner, id string) (*OwnerAPIToken, error) {
	var (
		token                 OwnerAPIToken
		lastUsedAt, revokedAt sql.NullString
		expiresAt             sql.NullString
		createdAt             string
	)
	if err := row.Scan(&token.ID, &token.Name, &token.TokenPrefix,
		&token.TokenFingerprint, &token.TokenHash, &lastUsedAt, &revokedAt, &expiresAt, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, fmt.Errorf("store: API token: %w", ErrNotFound)
			}
			return nil, fmt.Errorf("store: API token %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan API token: %w", err)
	}
	if lastUsedAt.Valid && strings.TrimSpace(lastUsedAt.String) != "" {
		parsed, err := parseTextTimestamp("API token", "last_used_at", lastUsedAt.String)
		if err != nil {
			return nil, err
		}
		token.LastUsedAt = &parsed
	}
	if revokedAt.Valid && strings.TrimSpace(revokedAt.String) != "" {
		parsed, err := parseTextTimestamp("API token", "revoked_at", revokedAt.String)
		if err != nil {
			return nil, err
		}
		token.RevokedAt = &parsed
	}
	if expiresAt.Valid && strings.TrimSpace(expiresAt.String) != "" {
		parsed, err := parseTextTimestamp("API token", "expires_at", expiresAt.String)
		if err != nil {
			return nil, err
		}
		token.ExpiresAt = &parsed
	}
	parsedCreatedAt, err := parseTextTimestamp("API token", "created_at", createdAt)
	if err != nil {
		return nil, err
	}
	token.CreatedAt = parsedCreatedAt
	return &token, nil
}
