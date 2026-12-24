package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

type notificationSettingsResponse struct {
	Enabled        bool       `json:"enabled"`
	URL            string     `json:"url"`
	HasSecret      bool       `json:"has_secret"`
	Events         []string   `json:"events"`
	LastTestAt     *time.Time `json:"last_test_at,omitempty"`
	LastTestOK     *bool      `json:"last_test_ok,omitempty"`
	LastDeliveryAt *time.Time `json:"last_delivery_at,omitempty"`
}

type notificationSettingsOutput struct{ Body notificationSettingsResponse }

type updateNotificationSettingsRequest struct {
	Enabled bool      `json:"enabled"`
	URL     string    `json:"url"`
	Events  *[]string `json:"events,omitempty"`
	Secret  *string   `json:"secret,omitempty"`
}

type updateNotificationSettingsInput struct {
	Body updateNotificationSettingsRequest
}

type notificationTestResultResponse struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	DurationMS int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

type notificationTestOutput struct {
	Body notificationTestResultResponse
}

func (s *Server) registerNotificationOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getNotificationSettings",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/settings/notifications",
		Summary:     "Get built-in global notification webhook settings",
		Tags:        []string{"settings"},
	}, s.getNotificationSettings)
	huma.Register(api, huma.Operation{
		OperationID:  "updateNotificationSettings",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/settings/notifications",
		Summary:      "Update built-in global notification webhook settings",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateNotificationSettings)
	huma.Register(api, huma.Operation{
		OperationID:  "testNotificationSettings",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/settings/notifications/test",
		Summary:      "Send a real test delivery through the built-in notification webhook",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.testNotificationSettings)
}

func toNotificationSettingsResponse(cfg *store.GlobalNotificationWebhook) notificationSettingsResponse {
	events := []string{"on_error"}
	if cfg != nil && cfg.Events != nil {
		events = append([]string(nil), cfg.Events...)
		if events == nil {
			events = []string{"on_error"}
		}
	}
	out := notificationSettingsResponse{Enabled: false, URL: "", HasSecret: false, Events: events}
	if cfg == nil {
		return out
	}
	out.Enabled = cfg.Enabled
	out.URL = cfg.URL
	out.HasSecret = cfg.HasSecret
	out.LastTestAt = cfg.LastTestAt
	out.LastTestOK = cfg.LastTestOK
	out.LastDeliveryAt = cfg.LastDeliveryAt
	return out
}

func (s *Server) getNotificationSettings(ctx context.Context, _ *struct{}) (*notificationSettingsOutput, error) {
	cfg, err := s.store.GetGlobalNotificationWebhook(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	return &notificationSettingsOutput{Body: toNotificationSettingsResponse(cfg)}, nil
}

func validateNotificationWebhookURL(raw string, mode hooks.AllowedHosts) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 2048 {
		return "", huma.Error400BadRequest("url is too long")
	}
	for i := 0; i < len(trimmed); i++ {
		if b := trimmed[i]; b < 0x20 || b == 0x7f {
			return "", huma.Error400BadRequest("url must not contain control characters")
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" {
		return "", huma.Error400BadRequest("url must be a valid absolute URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", huma.Error400BadRequest("url must use http or https")
	}
	if parsed.User != nil {
		return "", huma.Error400BadRequest("url must not embed credentials")
	}
	if err := hooks.ValidateHostEgress(mode, parsed.Hostname()); err != nil {
		return "", huma.Error400BadRequest("url host is blocked by the hook egress policy")
	}
	return trimmed, nil
}

func (s *Server) updateNotificationSettings(ctx context.Context, in *updateNotificationSettingsInput) (*notificationSettingsOutput, error) {
	rawURL := strings.TrimSpace(in.Body.URL)
	if in.Body.Enabled && rawURL == "" {
		return nil, huma.Error400BadRequest("url is required when notifications are enabled")
	}
	validatedURL, err := validateNotificationWebhookURL(rawURL, s.hookAllowedHosts)
	if err != nil {
		return nil, err
	}
	events := []string{"on_error"}
	if in.Body.Events != nil {
		events = append([]string(nil), (*in.Body.Events)...)
		if len(events) == 0 && in.Body.Enabled {
			return nil, huma.Error400BadRequest("events must not be empty when notifications are enabled")
		}
		if len(events) == 0 {
			events = []string{"on_error"}
		}
	}
	seen := map[string]struct{}{}
	normalizedEvents := make([]string, 0, len(events))
	for i, raw := range events {
		event := strings.TrimSpace(raw)
		if event == "" {
			return nil, huma.Error400BadRequest(fmt.Sprintf("events[%d] must not be empty", i))
		}
		if event != "on_error" {
			return nil, huma.Error400BadRequest("only the on_error event is supported")
		}
		if _, dup := seen[event]; dup {
			continue
		}
		seen[event] = struct{}{}
		normalizedEvents = append(normalizedEvents, event)
	}
	if in.Body.Enabled && len(normalizedEvents) == 0 {
		return nil, huma.Error400BadRequest("events must not be empty when notifications are enabled")
	}
	updated, err := s.store.SetGlobalNotificationWebhook(ctx, store.SetGlobalNotificationWebhookParams{
		Enabled: in.Body.Enabled,
		URL:     validatedURL,
		Events:  normalizedEvents,
		Secret:  in.Body.Secret,
	})
	if err != nil {
		if strings.Contains(err.Error(), "url is required") || strings.Contains(err.Error(), "events") {
			return nil, huma.Error400BadRequest(err.Error())
		}
		return nil, apiError(err)
	}
	secretChanged := in.Body.Secret != nil
	auditDetail := map[string]any{
		"enabled":        updated.Enabled,
		"has_secret":     updated.HasSecret,
		"secret_changed": secretChanged,
		"events":         updated.Events,
	}
	if parsed, parseErr := url.Parse(updated.URL); parseErr == nil && parsed.Host != "" {
		auditDetail["host"] = parsed.Host
	}
	s.recordAdminAudit(ctx, "settings.notifications.update", "app_setting", store.SettingGlobalNotificationWebhook, store.SettingGlobalNotificationWebhook, auditDetail)
	return &notificationSettingsOutput{Body: toNotificationSettingsResponse(updated)}, nil
}

func (s *Server) notificationSender() *hooks.Dispatcher {
	if s.notificationHooks == nil {
		s.notificationHooks = hooks.NewDispatcher(nil,
			hooks.WithAllowedHosts(s.hookAllowedHosts),
			hooks.WithTimeout(10*time.Second),
			hooks.WithLogger(s.logger))
	}
	return s.notificationHooks
}

func sanitizeNotificationError(message, rawURL, secret string) string {
	cleaned := strings.TrimSpace(message)
	if rawURL != "" {
		cleaned = strings.ReplaceAll(cleaned, rawURL, "***")
		if parsed, err := url.Parse(rawURL); err == nil {
			if parsed.RawQuery != "" {
				cleaned = strings.ReplaceAll(cleaned, parsed.RawQuery, "***")
			}
			if parsed.Path != "" && parsed.Path != "/" {
				cleaned = strings.ReplaceAll(cleaned, parsed.Path, "***")
			}
		}
	}
	if secret != "" {
		cleaned = strings.ReplaceAll(cleaned, secret, "***")
	}
	if len(cleaned) > 256 {
		cleaned = cleaned[:256]
	}
	return cleaned
}

func notificationTestPayload() []byte {
	encoded, _ := json.Marshal(map[string]any{
		"event":  "on_error",
		"status": "failed",
		"error":  "Drey test notification",
		"at":     time.Now().UTC().Format(time.RFC3339),
	})
	return encoded
}

func (s *Server) sendNotificationWebhook(ctx context.Context, cfg *store.GlobalNotificationWebhook, secret []byte, body []byte) (hooks.Result, error) {
	hookCfg := hooks.Config{
		Method:       hooks.MethodPost,
		URL:          cfg.URL,
		Headers:      map[string]string{"Content-Type": "application/json"},
		BodyTemplate: string(body),
		SecretHeader: hooks.DefaultSecretHeader,
		SecretPrefix: hooks.DefaultSecretPrefix,
	}
	return s.notificationSender().SendConfig(ctx, hookCfg, secret, hooks.Payload{})
}

func (s *Server) testNotificationSettings(ctx context.Context, _ *struct{}) (*notificationTestOutput, error) {
	cfg, err := s.store.GetGlobalNotificationWebhook(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	if cfg == nil || !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
		return nil, huma.Error400BadRequest("notification webhook is disabled or has no URL")
	}
	var secret []byte
	if cfg.HasSecret {
		secret, err = s.store.DecryptGlobalNotificationWebhookSecret(ctx)
		if err != nil {
			return nil, apiError(err)
		}
	}
	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	result, sendErr := s.sendNotificationWebhook(testCtx, cfg, secret, notificationTestPayload())
	duration := result.Duration
	if duration <= 0 {
		duration = time.Since(start)
	}
	ok := sendErr == nil && result.StatusCode >= 200 && result.StatusCode < 300
	now := time.Now().UTC()
	if _, recordErr := s.store.RecordGlobalNotificationWebhookTest(context.WithoutCancel(ctx), now, ok); recordErr != nil {
		s.logger.Warn("persist notification test state failed", "error", recordErr)
	}
	response := notificationTestResultResponse{
		OK:         ok,
		StatusCode: result.StatusCode,
		DurationMS: duration.Milliseconds(),
	}
	if !ok {
		message := "delivery failed"
		if sendErr != nil {
			message = sendErr.Error()
		} else if result.StatusCode != 0 {
			message = fmt.Sprintf("HTTP %d", result.StatusCode)
		}
		response.Error = sanitizeNotificationError(message, cfg.URL, string(secret))
	}
	return &notificationTestOutput{Body: response}, nil
}

// globalFailureNotification is the JSON payload posted to the built-in global
// notification webhook for backup/job failures.
type globalFailureNotification struct {
	Event      string `json:"event"`
	Status     string `json:"status"`
	Backup     string `json:"backup,omitempty"`
	Job        string `json:"job,omitempty"`
	Repository string `json:"repository,omitempty"`
	Source     string `json:"source,omitempty"`
	Error      string `json:"error,omitempty"`
	At         string `json:"at"`
}

func (s *Server) deliverGlobalFailure(payload globalFailureNotification) {
	if s == nil {
		return
	}
	payload.Status = "failed"
	if payload.At == "" {
		payload.At = time.Now().UTC().Format(time.RFC3339)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	baseCtx := s.baseCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(baseCtx, 15*time.Second)
		defer cancel()
		cfg, err := s.store.GetGlobalNotificationWebhook(ctx)
		if err != nil || cfg == nil || !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
			return
		}
		eventsAllowed := false
		for _, event := range cfg.Events {
			if event == "on_error" {
				eventsAllowed = true
				break
			}
		}
		if !eventsAllowed {
			return
		}
		var secret []byte
		if cfg.HasSecret {
			secret, err = s.store.DecryptGlobalNotificationWebhookSecret(ctx)
			if err != nil {
				s.logger.Warn("load notification webhook secret failed", "error", err)
				return
			}
		}
		result, sendErr := s.sendNotificationWebhook(ctx, cfg, secret, body)
		if sendErr != nil || result.StatusCode < 200 || result.StatusCode >= 300 {
			message := "delivery failed"
			if sendErr != nil {
				message = sanitizeNotificationError(sendErr.Error(), cfg.URL, string(secret))
			} else if result.StatusCode != 0 {
				message = fmt.Sprintf("HTTP %d", result.StatusCode)
			}
			s.logger.Warn("global notification delivery failed", "event", payload.Event, "error", message)
			return
		}
		if _, recordErr := s.store.RecordGlobalNotificationWebhookDelivery(ctx, time.Now().UTC()); recordErr != nil {
			s.logger.Warn("persist notification delivery state failed", "error", recordErr)
		}
	}()
}

// NotifyRunFinalized sends the built-in on_error webhook notification for a
// failed run. Delivery is best-effort and never changes run state.
func (s *Server) NotifyRunFinalized(ctx context.Context, run *store.Run) {
	if s == nil || run == nil || run.Status != store.RunStatusFailed {
		return
	}
	payload := globalFailureNotification{
		Event:  "backup.failed",
		Status: "failed",
		Error:  strings.TrimSpace(run.ErrorMsg),
	}
	if run.BackupID != nil && strings.TrimSpace(*run.BackupID) != "" {
		if backup, err := s.store.GetBackup(ctx, *run.BackupID); err == nil {
			payload.Backup = backup.Name
			if backup.SourceID != "" {
				if source, srcErr := s.store.GetSource(ctx, backup.SourceID); srcErr == nil {
					payload.Source = source.Name
				}
			}
		}
	}
	repoID := run.RepoID
	if backup, err := s.store.GetBackup(ctx, derefString(run.BackupID)); err == nil {
		repoID = backup.RepoID
	}
	if repo, err := s.store.GetRepository(ctx, repoID); err == nil {
		payload.Repository = repo.Name
	}
	s.deliverGlobalFailure(payload)
}

// NotifyRunOutcome dispatches the built-in global failure notification without
// re-loading the stored row first (used by remote-run call paths).
func (s *Server) NotifyRunOutcome(ctx context.Context, runID, name string, status store.RunStatus, errorMsg string) {
	if s == nil || strings.TrimSpace(runID) == "" || status != store.RunStatusFailed {
		return
	}
	payload := globalFailureNotification{
		Event:  "backup.failed",
		Status: "failed",
		Backup: strings.TrimSpace(name),
		Error:  strings.TrimSpace(errorMsg),
	}
	if run, err := s.store.GetRun(ctx, runID); err == nil {
		if run.BackupID != nil && strings.TrimSpace(*run.BackupID) != "" {
			if backup, err := s.store.GetBackup(ctx, *run.BackupID); err == nil {
				if payload.Backup == "" {
					payload.Backup = backup.Name
				}
				if backup.SourceID != "" {
					if source, srcErr := s.store.GetSource(ctx, backup.SourceID); srcErr == nil {
						payload.Source = source.Name
					}
				}
				if repo, repoErr := s.store.GetRepository(ctx, backup.RepoID); repoErr == nil {
					payload.Repository = repo.Name
				}
			}
		}
		if payload.Repository == "" {
			if repo, repoErr := s.store.GetRepository(ctx, run.RepoID); repoErr == nil {
				payload.Repository = repo.Name
			}
		}
	}
	s.deliverGlobalFailure(payload)
}

// NotifyJobRunOutcome dispatches the built-in global failure notification for a
// failed job run.
func (s *Server) NotifyJobRunOutcome(ctx context.Context, run *store.JobRun) {
	if s == nil || run == nil || run.Status != store.JobRunFailed {
		return
	}
	payload := globalFailureNotification{
		Event:  "job.failed",
		Status: "failed",
		Error:  strings.TrimSpace(run.ErrorMsg),
	}
	if run.JobID != nil && strings.TrimSpace(*run.JobID) != "" {
		if job, err := s.store.GetJob(ctx, *run.JobID); err == nil {
			payload.Job = job.Name
			backupID, repoID := jobReferenceIDs(job.Definition)
			if backupID != "" {
				if backup, err := s.store.GetBackup(ctx, backupID); err == nil {
					if payload.Repository == "" {
						if repo, repoErr := s.store.GetRepository(ctx, backup.RepoID); repoErr == nil {
							payload.Repository = repo.Name
						}
					}
					if backup.SourceID != "" {
						if source, srcErr := s.store.GetSource(ctx, backup.SourceID); srcErr == nil {
							payload.Source = source.Name
						}
					}
				}
			}
			if payload.Repository == "" && repoID != "" {
				if repo, repoErr := s.store.GetRepository(ctx, repoID); repoErr == nil {
					payload.Repository = repo.Name
				}
			}
		}
	}
	if payload.Error == "" && len(run.Warnings) > 0 {
		payload.Error = strings.TrimSpace(run.Warnings[0].Message)
	}
	s.deliverGlobalFailure(payload)
}

func jobReferenceIDs(value any) (backupID, repoID string) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if text, ok := item.(string); ok {
				switch key {
				case "backup_id":
					if backupID == "" {
						backupID = text
					}
				case "repo_id":
					if repoID == "" {
						repoID = text
					}
				}
			}
			b, r := jobReferenceIDs(item)
			if backupID == "" {
				backupID = b
			}
			if repoID == "" {
				repoID = r
			}
		}
	case []any:
		for _, item := range typed {
			b, r := jobReferenceIDs(item)
			if backupID == "" {
				backupID = b
			}
			if repoID == "" {
				repoID = r
			}
		}
	}
	return backupID, repoID
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
