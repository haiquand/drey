package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// App setting keys and limits for the global runtime controls.
const (
	SettingMaxConcurrentBackups = "max_concurrent_backups"
	SettingDefaultOverlap       = "default_overlap"

	DefaultMaxConcurrentBackups = 4
	MinMaxConcurrentBackups     = 1
	MaxMaxConcurrentBackups     = 16
)

// GetMaxConcurrentBackups returns the persisted global backup concurrency cap,
// or DefaultMaxConcurrentBackups when unset. Invalid stored values fall back to
// the default rather than preventing startup.
func (s *Store) GetMaxConcurrentBackups(ctx context.Context) (int, error) {
	setting, err := s.GetAppSetting(ctx, SettingMaxConcurrentBackups)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return DefaultMaxConcurrentBackups, nil
		}
		return 0, err
	}
	value, err := strconv.Atoi(strings.TrimSpace(setting.Value))
	if err != nil || value < MinMaxConcurrentBackups || value > MaxMaxConcurrentBackups {
		return DefaultMaxConcurrentBackups, nil
	}
	return value, nil
}

// SetMaxConcurrentBackups validates and persists the global backup concurrency cap.
func (s *Store) SetMaxConcurrentBackups(ctx context.Context, limit int) error {
	if limit < MinMaxConcurrentBackups || limit > MaxMaxConcurrentBackups {
		return fmt.Errorf("%w: max_concurrent_backups must be between %d and %d",
			ErrInvalid, MinMaxConcurrentBackups, MaxMaxConcurrentBackups)
	}
	_, err := s.SetAppSetting(ctx, SettingMaxConcurrentBackups, strconv.Itoa(limit))
	return err
}

// GetDefaultOverlapPolicy returns the persisted default overlap policy for new
// backups, defaulting to skip when unset or invalid.
func (s *Store) GetDefaultOverlapPolicy(ctx context.Context) (ScheduleOverlapPolicy, error) {
	setting, err := s.GetAppSetting(ctx, SettingDefaultOverlap)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ScheduleOverlapSkip, nil
		}
		return "", err
	}
	policy := ScheduleOverlapPolicy(strings.TrimSpace(setting.Value))
	if !policy.valid() {
		return ScheduleOverlapSkip, nil
	}
	return policy, nil
}

// SetDefaultOverlapPolicy validates and persists the default overlap policy.
func (s *Store) SetDefaultOverlapPolicy(ctx context.Context, policy ScheduleOverlapPolicy) error {
	if !policy.valid() {
		return fmt.Errorf("%w: default_overlap must be skip or queue", ErrInvalid)
	}
	_, err := s.SetAppSetting(ctx, SettingDefaultOverlap, string(policy))
	return err
}

// SetSystemSettings validates and persists the optional system settings in one
// transaction so a mixed update cannot partially persist.
func (s *Store) SetSystemSettings(ctx context.Context, maxConcurrentBackups *int, overlap *ScheduleOverlapPolicy) error {
	if maxConcurrentBackups != nil && (*maxConcurrentBackups < MinMaxConcurrentBackups || *maxConcurrentBackups > MaxMaxConcurrentBackups) {
		return fmt.Errorf("%w: max_concurrent_backups must be between %d and %d",
			ErrInvalid, MinMaxConcurrentBackups, MaxMaxConcurrentBackups)
	}
	if overlap != nil && !overlap.valid() {
		return fmt.Errorf("%w: default_overlap must be skip or queue", ErrInvalid)
	}
	if maxConcurrentBackups == nil && overlap == nil {
		return nil
	}
	now := formatTextTimestamp(s.now())
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if maxConcurrentBackups != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO app_settings (key, value, updated_at)
				VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				SettingMaxConcurrentBackups, strconv.Itoa(*maxConcurrentBackups), now); err != nil {
				return fmt.Errorf("store: save max_concurrent_backups: %w", classifyError(err))
			}
		}
		if overlap != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO app_settings (key, value, updated_at)
				VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				SettingDefaultOverlap, string(*overlap), now); err != nil {
				return fmt.Errorf("store: save default_overlap: %w", classifyError(err))
			}
		}
		return nil
	})
}
