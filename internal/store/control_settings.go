package store

import (
	"context"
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
