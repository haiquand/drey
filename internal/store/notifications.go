package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// SettingGlobalNotificationHooks is the app_settings key holding the global
// warning/error notification hook targets.
const SettingGlobalNotificationHooks = "global_notification_hooks"

// GlobalNotificationHooks lists the hook ids dispatched for warning and error
// run finalization events. Each target references a Hook row whose secret is
// sealed by internal/secret.
type GlobalNotificationHooks struct {
	OnWarning []string `json:"on_warning"`
	OnError   []string `json:"on_error"`
}

func normalizeHookIDs(field string, ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for i, raw := range ids {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: %s[%d] must not be empty", ErrInvalid, field, i)
		}
		if _, duplicate := seen[trimmed]; duplicate {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

// GetGlobalNotificationHooks returns the persisted notification targets, or an
// empty configuration when the setting has never been written.
func (s *Store) GetGlobalNotificationHooks(ctx context.Context) (*GlobalNotificationHooks, error) {
	setting, err := s.GetAppSetting(ctx, SettingGlobalNotificationHooks)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return &GlobalNotificationHooks{OnWarning: []string{}, OnError: []string{}}, nil
		}
		return nil, err
	}
	var hooks GlobalNotificationHooks
	if err := json.Unmarshal([]byte(setting.Value), &hooks); err != nil {
		return nil, fmt.Errorf("store: app setting %s is not valid JSON: %w", SettingGlobalNotificationHooks, err)
	}
	if hooks.OnWarning == nil {
		hooks.OnWarning = []string{}
	}
	if hooks.OnError == nil {
		hooks.OnError = []string{}
	}
	return &hooks, nil
}

// SetGlobalNotificationHooks validates and persists the notification targets.
func (s *Store) SetGlobalNotificationHooks(ctx context.Context, hooks GlobalNotificationHooks) (*GlobalNotificationHooks, error) {
	onWarning, err := normalizeHookIDs("on_warning", hooks.OnWarning)
	if err != nil {
		return nil, err
	}
	onError, err := normalizeHookIDs("on_error", hooks.OnError)
	if err != nil {
		return nil, err
	}
	normalized := GlobalNotificationHooks{OnWarning: onWarning, OnError: onError}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: encode global notification hooks: %v", ErrInvalid, err)
	}
	if _, err := s.SetAppSetting(ctx, SettingGlobalNotificationHooks, string(encoded)); err != nil {
		return nil, err
	}
	return &normalized, nil
}
