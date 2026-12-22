package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SettingBackupsPaused is the app_settings key holding the global backup
// scheduler pause switch ("true" or "false").
const SettingBackupsPaused = "backups_paused"

// AppSetting is one persisted key/value control-plane setting.
type AppSetting struct {
	Key       string
	Value     string
	UpdatedAt string
}

// SetAppSetting upserts one setting and returns the stored row.
func (s *Store) SetAppSetting(ctx context.Context, key, value string) (*AppSetting, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("%w: app setting key must not be empty", ErrInvalid)
	}
	now := formatTextTimestamp(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, now); err != nil {
		return nil, fmt.Errorf("store: set app setting %q: %w", key, classifyError(err))
	}
	return s.GetAppSetting(ctx, key)
}

// GetAppSetting loads one setting by key.
func (s *Store) GetAppSetting(ctx context.Context, key string) (*AppSetting, error) {
	key = strings.TrimSpace(key)
	var setting AppSetting
	err := s.db.QueryRowContext(ctx, `SELECT key, value, updated_at FROM app_settings WHERE key = ?`, key).
		Scan(&setting.Key, &setting.Value, &setting.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: app setting %q: %w", key, ErrNotFound)
		}
		return nil, fmt.Errorf("store: get app setting %q: %w", key, classifyError(err))
	}
	return &setting, nil
}

// DeleteAppSetting removes one setting.
func (s *Store) DeleteAppSetting(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	result, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, key)
	if err != nil {
		return fmt.Errorf("store: delete app setting %q: %w", key, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete app setting %q: %w", key, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: app setting %q: %w", key, ErrNotFound)
	}
	return nil
}

// ListAppSettings returns every setting ordered by key.
func (s *Store) ListAppSettings(ctx context.Context) ([]AppSetting, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value, updated_at FROM app_settings ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("store: list app settings: %w", classifyError(err))
	}
	defer rows.Close()
	settings := make([]AppSetting, 0, 8)
	for rows.Next() {
		var setting AppSetting
		if err := rows.Scan(&setting.Key, &setting.Value, &setting.UpdatedAt); err != nil {
			return nil, fmt.Errorf("store: scan app setting: %w", err)
		}
		settings = append(settings, setting)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list app settings: %w", err)
	}
	return settings, nil
}

// GetBackupsPaused reports the persisted global backup scheduler pause switch.
// A missing setting means not paused.
func (s *Store) GetBackupsPaused(ctx context.Context) (bool, error) {
	setting, err := s.GetAppSetting(ctx, SettingBackupsPaused)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	paused, err := strconv.ParseBool(strings.TrimSpace(setting.Value))
	if err != nil {
		return false, fmt.Errorf("%w: app setting %s must be true or false", ErrInvalid, SettingBackupsPaused)
	}
	return paused, nil
}

// SetBackupsPaused persists the global backup scheduler pause switch.
func (s *Store) SetBackupsPaused(ctx context.Context, paused bool) error {
	value := "false"
	if paused {
		value = "true"
	}
	_, err := s.SetAppSetting(ctx, SettingBackupsPaused, value)
	return err
}
