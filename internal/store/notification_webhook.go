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

// SettingGlobalNotificationWebhook is the app_settings key holding the single
// built-in global notification webhook configuration (enabled/url/events and
// sealed secret metadata in one JSON document).
const SettingGlobalNotificationWebhook = "global_notification_webhook"

const (
	globalNotificationWebhookSecretPurpose = "global-notification-webhook-secret"
	notificationEventOnError               = "on_error"
)

// GlobalNotificationWebhook is the secret-free read model of the built-in
// global notification webhook.
type GlobalNotificationWebhook struct {
	Enabled        bool
	URL            string
	HasSecret      bool
	Events         []string
	LastTestAt     *time.Time
	LastTestOK     *bool
	LastDeliveryAt *time.Time
}

// SetGlobalNotificationWebhookParams updates the built-in webhook config.
// Secret nil preserves the currently sealed secret, an empty string clears it,
// and a non-empty value replaces it.
type SetGlobalNotificationWebhookParams struct {
	Enabled bool
	URL     string
	Events  []string
	Secret  *string
}

type notificationWebhookDocument struct {
	Enabled        bool       `json:"enabled"`
	URL            string     `json:"url"`
	Events         []string   `json:"events"`
	SecretSealed   string     `json:"secret_sealed,omitempty"`
	LastTestAt     *time.Time `json:"last_test_at,omitempty"`
	LastTestOK     *bool      `json:"last_test_ok,omitempty"`
	LastDeliveryAt *time.Time `json:"last_delivery_at,omitempty"`
}

func (d notificationWebhookDocument) readModel() *GlobalNotificationWebhook {
	events := d.Events
	if events == nil {
		events = []string{notificationEventOnError}
	}
	return &GlobalNotificationWebhook{
		Enabled:        d.Enabled,
		URL:            d.URL,
		HasSecret:      strings.TrimSpace(d.SecretSealed) != "",
		Events:         append([]string(nil), events...),
		LastTestAt:     d.LastTestAt,
		LastTestOK:     d.LastTestOK,
		LastDeliveryAt: d.LastDeliveryAt,
	}
}

func normalizeNotificationEvents(events []string) ([]string, error) {
	if len(events) == 0 {
		return []string{notificationEventOnError}, nil
	}
	seen := make(map[string]struct{}, len(events))
	out := make([]string, 0, len(events))
	for i, raw := range events {
		event := strings.TrimSpace(raw)
		if event == "" {
			return nil, fmt.Errorf("%w: events[%d] must not be empty", ErrInvalid, i)
		}
		if event != notificationEventOnError {
			return nil, fmt.Errorf("%w: events[%d] %q is not supported (only on_error)", ErrInvalid, i, event)
		}
		if _, dup := seen[event]; dup {
			continue
		}
		seen[event] = struct{}{}
		out = append(out, event)
	}
	return out, nil
}

func (s *Store) readNotificationWebhookDocument(ctx context.Context) (notificationWebhookDocument, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, SettingGlobalNotificationWebhook).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return notificationWebhookDocument{Events: []string{notificationEventOnError}}, nil
		}
		return notificationWebhookDocument{}, fmt.Errorf("store: load notification webhook: %w", classifyError(err))
	}
	var doc notificationWebhookDocument
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return notificationWebhookDocument{}, fmt.Errorf("store: stored notification webhook is invalid JSON: %w", err)
		}
	}
	if doc.Events == nil {
		doc.Events = []string{notificationEventOnError}
	}
	return doc, nil
}

// GetGlobalNotificationWebhook returns the built-in webhook read model.
func (s *Store) GetGlobalNotificationWebhook(ctx context.Context) (*GlobalNotificationWebhook, error) {
	doc, err := s.readNotificationWebhookDocument(ctx)
	if err != nil {
		return nil, err
	}
	return doc.readModel(), nil
}

// SetGlobalNotificationWebhook validates, seals the optional secret and
// persists the built-in webhook config while preserving last_test/delivery
// state.
func (s *Store) SetGlobalNotificationWebhook(ctx context.Context, params SetGlobalNotificationWebhookParams) (*GlobalNotificationWebhook, error) {
	urlValue := strings.TrimSpace(params.URL)
	if params.Enabled && urlValue == "" {
		return nil, fmt.Errorf("%w: url is required when notifications are enabled", ErrInvalid)
	}
	events, err := normalizeNotificationEvents(params.Events)
	if err != nil {
		return nil, err
	}
	doc, err := s.readNotificationWebhookDocument(ctx)
	if err != nil {
		return nil, err
	}
	doc.Enabled = params.Enabled
	doc.URL = urlValue
	doc.Events = events
	if params.Secret != nil {
		if *params.Secret == "" {
			doc.SecretSealed = ""
		} else {
			if s.key == nil {
				return nil, fmt.Errorf("store: seal notification webhook secret: %w", ErrNoSecretKey)
			}
			sealed, err := s.key.EncryptWithContext([]byte(*params.Secret), globalNotificationWebhookSecretPurpose, SettingGlobalNotificationWebhook)
			if err != nil {
				return nil, fmt.Errorf("store: seal notification webhook secret: %w", err)
			}
			doc.SecretSealed = base64.StdEncoding.EncodeToString([]byte(sealed))
		}
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: encode notification webhook: %v", ErrInvalid, err)
	}
	if _, err := s.SetAppSetting(ctx, SettingGlobalNotificationWebhook, string(encoded)); err != nil {
		return nil, err
	}
	return doc.readModel(), nil
}

// DecryptGlobalNotificationWebhookSecret opens the sealed built-in webhook
// secret. A webhook without a configured secret returns nil, nil.
func (s *Store) DecryptGlobalNotificationWebhookSecret(ctx context.Context) ([]byte, error) {
	doc, err := s.readNotificationWebhookDocument(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(doc.SecretSealed) == "" {
		return nil, nil
	}
	if s.key == nil {
		return nil, fmt.Errorf("store: decrypt notification webhook secret: %w", ErrNoSecretKey)
	}
	raw, err := base64.StdEncoding.DecodeString(doc.SecretSealed)
	if err != nil {
		return nil, fmt.Errorf("store: decode notification webhook secret: %w", ErrInvalid)
	}
	plaintext, err := s.key.DecryptWithContext(secret.Ciphertext(raw), globalNotificationWebhookSecretPurpose, SettingGlobalNotificationWebhook)
	if err != nil {
		return nil, fmt.Errorf("store: decrypt notification webhook secret: %w", err)
	}
	return plaintext, nil
}

// RecordGlobalNotificationWebhookTest updates last_test_at and last_test_ok.
func (s *Store) RecordGlobalNotificationWebhookTest(ctx context.Context, at time.Time, ok bool) (*GlobalNotificationWebhook, error) {
	doc, err := s.readNotificationWebhookDocument(ctx)
	if err != nil {
		return nil, err
	}
	at = at.UTC()
	okCopy := ok
	doc.LastTestAt = &at
	doc.LastTestOK = &okCopy
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: encode notification webhook: %v", ErrInvalid, err)
	}
	if _, err := s.SetAppSetting(ctx, SettingGlobalNotificationWebhook, string(encoded)); err != nil {
		return nil, err
	}
	return doc.readModel(), nil
}

// RecordGlobalNotificationWebhookDelivery updates last_delivery_at after a
// successful 2xx delivery.
func (s *Store) RecordGlobalNotificationWebhookDelivery(ctx context.Context, at time.Time) (*GlobalNotificationWebhook, error) {
	doc, err := s.readNotificationWebhookDocument(ctx)
	if err != nil {
		return nil, err
	}
	at = at.UTC()
	doc.LastDeliveryAt = &at
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: encode notification webhook: %v", ErrInvalid, err)
	}
	if _, err := s.SetAppSetting(ctx, SettingGlobalNotificationWebhook, string(encoded)); err != nil {
		return nil, err
	}
	return doc.readModel(), nil
}
