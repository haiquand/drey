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
	hookColumns       = `id, name, type, config_json, secret_ciphertext, managed_by, enabled, created_at, updated_at`
	hookSecretPurpose = "hook-secret"
)

// hookSecretAAD returns the row-bound AAD component for a hook secret.
func hookSecretAAD(hookID string) string {
	return strings.TrimSpace(hookID)
}

// CreateHook inserts an HTTP hook, sealing the optional plaintext secret with
// the hook id as AAD. The returned read model only reports HasSecret.
func (s *Store) CreateHook(ctx context.Context, params CreateHookParams) (*Hook, error) {
	name, err := validateName("hook", params.Name)
	if err != nil {
		return nil, err
	}
	if !params.Type.valid() {
		return nil, fmt.Errorf("%w: hook type %q must be %q", ErrInvalid, string(params.Type), HookTypeHTTP)
	}
	config, err := normalizeObject("hook config", params.Config)
	if err != nil {
		return nil, err
	}
	configJSON, err := marshalObject("hook config", config)
	if err != nil {
		return nil, err
	}
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	var secretCiphertext any
	if len(params.Secret) > 0 {
		if s.key == nil {
			return nil, fmt.Errorf("store: create hook: %w", ErrNoSecretKey)
		}
		sealed, err := s.key.EncryptWithContext(params.Secret, hookSecretPurpose, hookSecretAAD(id))
		if err != nil {
			return nil, fmt.Errorf("store: seal hook secret: %w", err)
		}
		secretCiphertext = []byte(sealed)
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO hooks (`+hookColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(params.Type), configJSON, secretCiphertext, managedBy, boolInt(params.Enabled), now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create hook %q: %w", name, classifyError(err))
	}
	return s.GetHook(ctx, id)
}

// GetHook loads a hook by id. The sealed secret is never part of the read model.
func (s *Store) GetHook(ctx context.Context, id string) (*Hook, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+hookColumns+` FROM hooks WHERE id = ?`, id)
	hook, _, err := scanHook(row, id)
	return hook, err
}

// GetHookByName loads a hook by its unique name.
func (s *Store) GetHookByName(ctx context.Context, name string) (*Hook, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+hookColumns+` FROM hooks WHERE name = ?`, trimmed)
	hook, _, err := scanHook(row, trimmed)
	return hook, err
}

// ListHooks returns every hook ordered by name.
func (s *Store) ListHooks(ctx context.Context) ([]Hook, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+hookColumns+` FROM hooks ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list hooks: %w", classifyError(err))
	}
	defer rows.Close()

	hooks := make([]Hook, 0, 8)
	for rows.Next() {
		hook, _, err := scanHook(rows, "")
		if err != nil {
			return nil, err
		}
		hooks = append(hooks, *hook)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list hooks: %w", err)
	}
	return hooks, nil
}

// UpdateHook applies the non-nil fields and returns the stored read model. A
// non-nil Secret replaces the sealed secret; an empty non-nil Secret removes it.
func (s *Store) UpdateHook(ctx context.Context, id string, params UpdateHookParams) (*Hook, error) {
	var updated *Hook
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		hook, secretCiphertext, err := scanHook(tx.QueryRowContext(ctx,
			`SELECT `+hookColumns+` FROM hooks WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if hook.Name, err = validateName("hook", *params.Name); err != nil {
				return err
			}
		}
		if params.Type != nil {
			if !params.Type.valid() {
				return fmt.Errorf("%w: hook type %q must be %q", ErrInvalid, string(*params.Type), HookTypeHTTP)
			}
			hook.Type = *params.Type
		}
		if params.Config != nil {
			if hook.Config, err = normalizeObject("hook config", *params.Config); err != nil {
				return err
			}
		}
		if params.Enabled != nil {
			hook.Enabled = *params.Enabled
		}
		if params.ManagedBy != nil {
			if hook.ManagedBy, err = validateText("hook managed_by", *params.ManagedBy); err != nil {
				return err
			}
		}
		if params.Secret != nil {
			switch {
			case len(params.Secret) == 0:
				secretCiphertext = nil
			case s.key == nil:
				return fmt.Errorf("store: update hook: %w", ErrNoSecretKey)
			default:
				sealed, err := s.key.EncryptWithContext(params.Secret, hookSecretPurpose, hookSecretAAD(id))
				if err != nil {
					return fmt.Errorf("store: seal hook secret: %w", err)
				}
				secretCiphertext = sealed
			}
		}
		configJSON, err := marshalObject("hook config", hook.Config)
		if err != nil {
			return err
		}
		hook.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE hooks
			SET name = ?, type = ?, config_json = ?, secret_ciphertext = ?, managed_by = ?, enabled = ?, updated_at = ?
			WHERE id = ?`,
			hook.Name, string(hook.Type), configJSON, nullableCiphertext(secretCiphertext),
			hook.ManagedBy, boolInt(hook.Enabled), toMillis(hook.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update hook %q: %w", id, classifyError(err))
		}
		updated, _, err = scanHook(tx.QueryRowContext(ctx,
			`SELECT `+hookColumns+` FROM hooks WHERE id = ?`, id), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteHook removes a hook and prunes its id from the global notification
// targets in the same transaction. If the global_notification_hooks setting is
// present but corrupt JSON, deletion fails closed so the setting is never
// silently discarded or left referencing a deleted hook.
func (s *Store) DeleteHook(ctx context.Context, id string) error {
	target := strings.TrimSpace(id)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM hooks WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("store: delete hook %q: %w", id, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: delete hook %q: %w", id, err)
		}
		if affected == 0 {
			return fmt.Errorf("store: hook %q: %w", id, ErrNotFound)
		}
		return s.pruneHookFromNotificationSettingsTx(ctx, tx, target)
	})
}

// DecryptHookSecret opens the sealed secret of a hook for internal callers.
// Plaintext is never stored in the Hook read model or exposed over the API.
func (s *Store) DecryptHookSecret(ctx context.Context, id string) ([]byte, error) {
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt hook secret: %w", ErrNoSecretKey)
	}
	var ciphertext []byte
	err := s.db.QueryRowContext(ctx, `SELECT secret_ciphertext FROM hooks WHERE id = ?`, id).Scan(&ciphertext)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("store: hook %q: %w", id, ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("store: load hook %q secret: %w", id, err)
	case len(ciphertext) == 0:
		return nil, fmt.Errorf("%w: hook %q has no stored secret", ErrInvalid, id)
	}
	plaintext, err := s.key.DecryptWithContext(secret.Ciphertext(ciphertext), hookSecretPurpose, hookSecretAAD(id))
	if err != nil {
		return nil, fmt.Errorf("store: decrypt hook %q secret: %w", id, err)
	}
	return plaintext, nil
}

func scanHook(row scanner, id string) (*Hook, secret.Ciphertext, error) {
	var (
		hook               Hook
		hookType, config   string
		secretCiphertext   []byte
		enabled            int
		createdAt, updated int64
	)
	if err := row.Scan(&hook.ID, &hook.Name, &hookType, &config, &secretCiphertext,
		&hook.ManagedBy, &enabled, &createdAt, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, nil, ErrNotFound
			}
			return nil, nil, fmt.Errorf("store: hook %q: %w", id, ErrNotFound)
		}
		return nil, nil, fmt.Errorf("store: scan hook: %w", err)
	}
	hook.Type = HookType(hookType)
	var err error
	if hook.Config, err = parseObject("hook config", config); err != nil {
		return nil, nil, err
	}
	hook.HasSecret = len(secretCiphertext) > 0
	hook.Enabled = enabled != 0
	hook.CreatedAt = toTime(createdAt)
	hook.UpdatedAt = toTime(updated)
	return &hook, secret.Ciphertext(secretCiphertext), nil
}

func nullableCiphertext(value secret.Ciphertext) any {
	if value.Empty() {
		return nil
	}
	return []byte(value)
}
