package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Owner preference enum values.
const (
	PreferenceLanguageSystem = "system"
	PreferenceLanguageZH     = "zh"
	PreferenceLanguageEN     = "en"

	PreferenceThemeSystem = "system"
	PreferenceThemeLight  = "light"
	PreferenceThemeDark   = "dark"

	PreferenceTimeDisplayRelative = "relative"
	PreferenceTimeDisplayAbsolute = "absolute"

	PreferenceTimeFormat24h = "24h"
	PreferenceTimeFormat12h = "12h"

	maxPreferenceTimezoneLength = 128
)

// OwnerPreferences is the user-level UI preference document stored in
// owner_account.preferences_json. Timezone is an IANA name; an empty value
// means follow the server default and is never locked by the server TZ env.
type OwnerPreferences struct {
	Language    string `json:"language"`
	Theme       string `json:"theme"`
	TimeDisplay string `json:"time_display"`
	TimeFormat  string `json:"time_format"`
	Timezone    string `json:"timezone"`
}

// DefaultOwnerPreferences returns the documented preference defaults.
func DefaultOwnerPreferences() OwnerPreferences {
	return OwnerPreferences{
		Language:    PreferenceLanguageSystem,
		Theme:       PreferenceThemeSystem,
		TimeDisplay: PreferenceTimeDisplayRelative,
		TimeFormat:  PreferenceTimeFormat24h,
		Timezone:    "",
	}
}

// NormalizeOwnerPreferences validates enum fields/timezone and fills defaults
// for omitted/empty fields. Invalid values return ErrInvalid.
func NormalizeOwnerPreferences(in OwnerPreferences) (OwnerPreferences, error) {
	out := in
	out.Language = strings.TrimSpace(out.Language)
	if out.Language == "" {
		out.Language = PreferenceLanguageSystem
	}
	switch out.Language {
	case PreferenceLanguageSystem, PreferenceLanguageZH, PreferenceLanguageEN:
	default:
		return OwnerPreferences{}, fmt.Errorf("%w: language must be zh, en or system", ErrInvalid)
	}
	out.Theme = strings.TrimSpace(out.Theme)
	if out.Theme == "" {
		out.Theme = PreferenceThemeSystem
	}
	switch out.Theme {
	case PreferenceThemeSystem, PreferenceThemeLight, PreferenceThemeDark:
	default:
		return OwnerPreferences{}, fmt.Errorf("%w: theme must be light, dark or system", ErrInvalid)
	}
	out.TimeDisplay = strings.TrimSpace(out.TimeDisplay)
	if out.TimeDisplay == "" {
		out.TimeDisplay = PreferenceTimeDisplayRelative
	}
	switch out.TimeDisplay {
	case PreferenceTimeDisplayRelative, PreferenceTimeDisplayAbsolute:
	default:
		return OwnerPreferences{}, fmt.Errorf("%w: time_display must be relative or absolute", ErrInvalid)
	}
	out.TimeFormat = strings.TrimSpace(out.TimeFormat)
	if out.TimeFormat == "" {
		out.TimeFormat = PreferenceTimeFormat24h
	}
	switch out.TimeFormat {
	case PreferenceTimeFormat24h, PreferenceTimeFormat12h:
	default:
		return OwnerPreferences{}, fmt.Errorf("%w: time_format must be 24h or 12h", ErrInvalid)
	}
	rawTimezone := out.Timezone
	if rawTimezone != "" && strings.TrimSpace(rawTimezone) == "" {
		return OwnerPreferences{}, fmt.Errorf("%w: timezone must be a valid IANA name or empty", ErrInvalid)
	}
	out.Timezone = strings.TrimSpace(rawTimezone)
	if out.Timezone != "" {
		if len(out.Timezone) > maxPreferenceTimezoneLength {
			return OwnerPreferences{}, fmt.Errorf("%w: timezone is too long", ErrInvalid)
		}
		for i := 0; i < len(out.Timezone); i++ {
			if b := out.Timezone[i]; b < 0x20 || b == 0x7f {
				return OwnerPreferences{}, fmt.Errorf("%w: timezone must not contain control characters", ErrInvalid)
			}
		}
		if _, err := time.LoadLocation(out.Timezone); err != nil {
			return OwnerPreferences{}, fmt.Errorf("%w: timezone must be a valid IANA timezone", ErrInvalid)
		}
	}
	return out, nil
}

// GetOwnerPreferences loads the single owner's preferences. Missing rows,
// empty JSON objects and unparseable documents all yield defaults.
func (s *Store) GetOwnerPreferences(ctx context.Context) (*OwnerPreferences, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT preferences_json FROM owner_account WHERE id = 1`).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			defaults := DefaultOwnerPreferences()
			return &defaults, nil
		}
		return nil, fmt.Errorf("store: load owner preferences: %w", classifyError(err))
	}
	prefs := decodeOwnerPreferencesEnvelope(raw, "1")
	normalized, err := NormalizeOwnerPreferences(prefs)
	if err != nil {
		defaults := DefaultOwnerPreferences()
		return &defaults, nil
	}
	return &normalized, nil
}

// SetOwnerPreferences validates and persists the single owner's preferences,
// preserving any other account keys in the envelope for future multi-user
// expansion.
func (s *Store) SetOwnerPreferences(ctx context.Context, prefs OwnerPreferences) (*OwnerPreferences, error) {
	normalized, err := NormalizeOwnerPreferences(prefs)
	if err != nil {
		return nil, err
	}
	var storedOwner int
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM owner_account WHERE id = 1`).Scan(&storedOwner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: owner account: %w", ErrNotFound)
		}
		return nil, fmt.Errorf("store: load owner account: %w", classifyError(err))
	}
	var existing string
	if err := s.db.QueryRowContext(ctx, `SELECT preferences_json FROM owner_account WHERE id = 1`).Scan(&existing); err != nil {
		return nil, fmt.Errorf("store: load owner preferences: %w", classifyError(err))
	}
	encoded, err := marshalOwnerPreferencesEnvelope(existing, "1", normalized)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE owner_account SET preferences_json = ? WHERE id = 1`, encoded); err != nil {
		return nil, fmt.Errorf("store: save owner preferences: %w", classifyError(err))
	}
	return &normalized, nil
}

func marshalOwnerPreferencesEnvelope(existingRaw, accountID string, prefs OwnerPreferences) (string, error) {
	document := map[string]json.RawMessage{}
	if strings.TrimSpace(existingRaw) != "" {
		_ = json.Unmarshal([]byte(existingRaw), &document)
	}
	if document == nil {
		document = map[string]json.RawMessage{}
	}
	encodedPrefs, err := json.Marshal(prefs)
	if err != nil {
		return "", fmt.Errorf("%w: encode owner preferences: %v", ErrInvalid, err)
	}
	document[accountID] = encodedPrefs
	encoded, err := json.Marshal(document)
	if err != nil {
		return "", fmt.Errorf("%w: encode owner preferences: %v", ErrInvalid, err)
	}
	return string(encoded), nil
}

func decodeOwnerPreferencesEnvelope(raw, accountID string) OwnerPreferences {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || envelope == nil {
		return DefaultOwnerPreferences()
	}
	entry, ok := envelope[accountID]
	if !ok || len(entry) == 0 {
		return DefaultOwnerPreferences()
	}
	var prefs OwnerPreferences
	if err := json.Unmarshal(entry, &prefs); err != nil {
		return DefaultOwnerPreferences()
	}
	return prefs
}
