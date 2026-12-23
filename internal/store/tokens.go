package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	repoTokenColumns = `id, repo_id, name, token_prefix, token_fingerprint, token_hash, append_only, created_at, revoked_at, last_used_at`
	// repoTokenTouchWindow throttles last_used_at writes for repository tokens
	// so a busy Agent does not write SQLite on every restart request.
	repoTokenTouchWindow = time.Minute
)

// Token-related errors.
var (
	// ErrTokenInvalid reports a token that does not match any stored hash.
	ErrTokenInvalid = errors.New("store: invalid token")
	// ErrTokenRevoked reports a well-formed token that has been revoked.
	ErrTokenRevoked = errors.New("store: token revoked")
	// ErrTokenExpired reports a personal access token past its expires_at.
	ErrTokenExpired = errors.New("store: token expired")
)

// dummyTokenHash is compared against for unknown tokens so verification costs
// the same whether or not the token exists.
var dummyTokenHash = strings.Repeat("0", sha256.Size*2)

// CreateRepoToken mints a token for a repository. Only the SHA-256 hash is
// stored; the plaintext is returned exactly once and cannot be recovered.
func (s *Store) CreateRepoToken(ctx context.Context, repoID, name string, appendOnly bool) (*RepoToken, string, error) {
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return nil, "", fmt.Errorf("%w: token repository id must not be empty", ErrInvalid)
	}
	name, err := validateName("token", name)
	if err != nil {
		return nil, "", err
	}
	generated, err := generateRepoToken()
	if err != nil {
		return nil, "", err
	}
	id, err := newID()
	if err != nil {
		return nil, "", err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO repo_tokens (`+repoTokenColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL)`,
		id, repoID, name, generated.prefix, generated.fingerprint, generated.hash, appendOnly, s.nowMillis(),
	); err != nil {
		return nil, "", fmt.Errorf("store: create token %q: %w", name, classifyError(err))
	}
	token, err := s.GetRepoToken(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return token, generated.plaintext, nil
}

// GetRepoToken loads a token by id.
func (s *Store) GetRepoToken(ctx context.Context, id string) (*RepoToken, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+repoTokenColumns+` FROM repo_tokens WHERE id = ?`, id)
	return scanRepoToken(row, id)
}

// ListRepoTokens returns the tokens of a repository ordered by creation time.
// The plaintext and the hash are never part of the returned model's JSON.
func (s *Store) ListRepoTokens(ctx context.Context, repoID string) ([]RepoToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+repoTokenColumns+`
		FROM repo_tokens WHERE repo_id = ? ORDER BY created_at, name`, strings.TrimSpace(repoID))
	if err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	defer rows.Close()

	tokens := make([]RepoToken, 0, 8)
	for rows.Next() {
		token, err := scanRepoToken(rows, "")
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, *token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	return tokens, nil
}

// VerifyRepoToken resolves a plaintext token to its row using a constant-time
// comparison of the SHA-256 hash. Revoked tokens return ErrTokenRevoked and
// unknown tokens return ErrTokenInvalid.
func (s *Store) VerifyRepoToken(ctx context.Context, plaintext string) (*RepoToken, error) {
	sum := sha256.Sum256([]byte(plaintext))
	computed := hex.EncodeToString(sum[:])

	row := s.db.QueryRowContext(ctx, `SELECT `+repoTokenColumns+` FROM repo_tokens WHERE token_hash = ?`, computed)
	token, err := scanRepoToken(row, "")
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
		return nil, fmt.Errorf("store: token %q: %w", token.ID, ErrTokenRevoked)
	}
	return token, nil
}

// RotateRepoToken replaces a token's secret, keeping its id, name, repository
// and append_only flag. The previous plaintext stops working immediately.
// Rotating a revoked token returns ErrTokenRevoked.
func (s *Store) RotateRepoToken(ctx context.Context, id string) (*RepoToken, string, error) {
	generated, err := generateRepoToken()
	if err != nil {
		return nil, "", err
	}
	var rotated *RepoToken
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		token, err := scanRepoToken(tx.QueryRowContext(ctx,
			`SELECT `+repoTokenColumns+` FROM repo_tokens WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if token.Revoked() {
			return fmt.Errorf("store: token %q: %w", id, ErrTokenRevoked)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE repo_tokens
			SET token_prefix = ?, token_fingerprint = ?, token_hash = ?
			WHERE id = ?`,
			generated.prefix, generated.fingerprint, generated.hash, id,
		); err != nil {
			return fmt.Errorf("store: rotate token %q: %w", id, classifyError(err))
		}
		token.TokenPrefix = generated.prefix
		token.TokenFingerprint = generated.fingerprint
		token.TokenHash = generated.hash
		rotated = token
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return rotated, generated.plaintext, nil
}

// TouchRepoTokenLastUsed updates last_used_at, throttled to one write per
// minute per token. The first successful use always writes the timestamp and
// the SQL guard makes concurrent touches cheap. Revoked tokens are still
// touched if they are presented directly, but authentication rejects them
// before calling this method.
func (s *Store) TouchRepoTokenLastUsed(ctx context.Context, id string, now time.Time) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: repository token id must not be empty", ErrInvalid)
	}
	if now.IsZero() {
		now = s.now()
	}
	cutoff := formatTextTimestamp(now.Add(-repoTokenTouchWindow))
	result, err := s.db.ExecContext(ctx, `UPDATE repo_tokens SET last_used_at = ?
		WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		formatTextTimestamp(now), id, cutoff)
	if err != nil {
		return fmt.Errorf("store: touch repository token %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: touch repository token %q: %w", id, err)
	}
	if affected == 0 {
		if _, err := s.GetRepoToken(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// RevokeRepoToken marks a token as revoked. Revoking an already revoked token
// is a no-op, so the operation is safe to retry.
func (s *Store) RevokeRepoToken(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		token, err := scanRepoToken(tx.QueryRowContext(ctx,
			`SELECT `+repoTokenColumns+` FROM repo_tokens WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if token.Revoked() {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE repo_tokens SET revoked_at = ? WHERE id = ?`,
			s.nowMillis(), id); err != nil {
			return fmt.Errorf("store: revoke token %q: %w", id, classifyError(err))
		}
		return nil
	})
}

type generatedToken struct {
	plaintext   string
	prefix      string
	fingerprint string
	hash        string
}

func generateToken() (generatedToken, error) {
	return generatePrefixedToken(tokenScheme)
}

func generateRepoToken() (generatedToken, error) {
	return generatePrefixedToken(RepoTokenScheme)
}

func generatePrefixedToken(scheme string) (generatedToken, error) {
	return generatePrefixedTokenWithPrefixLen(scheme, tokenPrefixLen)
}

func generatePrefixedTokenWithPrefixLen(scheme string, prefixLen int) (generatedToken, error) {
	random := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return generatedToken{}, fmt.Errorf("store: generate token: %w", err)
	}
	plaintext := scheme + base64.RawURLEncoding.EncodeToString(random)
	if prefixLen <= 0 || prefixLen > len(plaintext) {
		prefixLen = tokenPrefixLen
	}
	sum := sha256.Sum256([]byte(plaintext))
	hash := hex.EncodeToString(sum[:])
	return generatedToken{
		plaintext:   plaintext,
		prefix:      plaintext[:prefixLen],
		fingerprint: hash[:tokenFingerprintLen],
		hash:        hash,
	}, nil
}

func scanRepoToken(row scanner, id string) (*RepoToken, error) {
	var (
		token      RepoToken
		appendOnly int
		createdAt  int64
		revokedAt  sql.NullInt64
		lastUsedAt sql.NullString
	)
	if err := row.Scan(&token.ID, &token.RepoID, &token.Name, &token.TokenPrefix,
		&token.TokenFingerprint, &token.TokenHash, &appendOnly, &createdAt, &revokedAt, &lastUsedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: token %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan token: %w", err)
	}
	token.AppendOnly = appendOnly != 0
	token.CreatedAt = toTime(createdAt)
	if revokedAt.Valid {
		revoked := toTime(revokedAt.Int64)
		token.RevokedAt = &revoked
	}
	if lastUsedAt.Valid && strings.TrimSpace(lastUsedAt.String) != "" {
		parsed, err := parseTextTimestamp("repository token", "last_used_at", lastUsedAt.String)
		if err != nil {
			return nil, err
		}
		token.LastUsedAt = &parsed
	}
	return &token, nil
}
