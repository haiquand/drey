package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/haiquand/drey/internal/secret"
)

// SettingSopsAgeKey is the app_settings key holding the sealed SOPS age
// private key.
const SettingSopsAgeKey = "sops_age_private_key"

const sopsAgeKeyPurpose = "sops-age-private-key"

type sopsAgeKeyDocument struct {
	Sealed    string    `json:"sealed"`
	UpdatedAt time.Time `json:"updated_at"`
}

// GetSopsAgeKey reports whether a stored sealed age key exists and when it was
// last updated. The key material is never returned.
func (s *Store) GetSopsAgeKey(ctx context.Context) (configured bool, updatedAt *time.Time, err error) {
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, SettingSopsAgeKey).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil, nil
		}
		return false, nil, fmt.Errorf("store: load sops age key: %w", classifyError(err))
	}
	var doc sopsAgeKeyDocument
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return false, nil, fmt.Errorf("store: stored sops age key is invalid JSON: %w", err)
		}
	}
	if strings.TrimSpace(doc.Sealed) == "" {
		return false, nil, nil
	}
	if !doc.UpdatedAt.IsZero() {
		at := doc.UpdatedAt.UTC()
		updatedAt = &at
	}
	return true, updatedAt, nil
}

// SetSopsAgeKey seals the private key with AES-256-GCM under a distinct
// purpose/AAD and persists it.
func (s *Store) SetSopsAgeKey(ctx context.Context, privateKey []byte) (time.Time, error) {
	if len(privateKey) == 0 {
		return time.Time{}, fmt.Errorf("%w: sops age private key must not be empty", ErrInvalid)
	}
	if s.key == nil {
		return time.Time{}, fmt.Errorf("store: seal sops age key: %w", ErrNoSecretKey)
	}
	sealed, err := s.key.EncryptWithContext(privateKey, sopsAgeKeyPurpose, SettingSopsAgeKey)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: seal sops age key: %w", err)
	}
	now := s.now().UTC()
	doc := sopsAgeKeyDocument{
		Sealed:    base64.StdEncoding.EncodeToString([]byte(sealed)),
		UpdatedAt: now,
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: encode sops age key: %v", ErrInvalid, err)
	}
	if _, err := s.SetAppSetting(ctx, SettingSopsAgeKey, string(encoded)); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

// DeleteSopsAgeKey clears the stored key. Clearing an absent key is a no-op.
func (s *Store) DeleteSopsAgeKey(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, SettingSopsAgeKey)
	if err != nil {
		return fmt.Errorf("store: delete sops age key: %w", classifyError(err))
	}
	return nil
}

// DecryptSopsAgeKey opens the stored sealed private key for in-memory use by
// the GitOps SOPS engine. It returns (nil, nil) when no key is stored.
func (s *Store) DecryptSopsAgeKey(ctx context.Context) ([]byte, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, SettingSopsAgeKey).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("store: load sops age key: %w", classifyError(err))
	}
	var doc sopsAgeKeyDocument
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return nil, fmt.Errorf("store: stored sops age key is invalid JSON: %w", err)
		}
	}
	if strings.TrimSpace(doc.Sealed) == "" {
		return nil, nil
	}
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt sops age key: %w", ErrNoSecretKey)
	}
	sealed, err := base64.StdEncoding.DecodeString(doc.Sealed)
	if err != nil {
		return nil, fmt.Errorf("store: decode sops age key: %w", ErrInvalid)
	}
	plaintext, err := s.key.DecryptWithContext(secret.Ciphertext(sealed), sopsAgeKeyPurpose, SettingSopsAgeKey)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt sops age key: %w", err)
	}
	return plaintext, nil
}
