package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

const maxGlobalNotificationHooks = 32

type globalNotificationHooksResponse struct {
	OnWarning []string `json:"on_warning"`
	OnError   []string `json:"on_error"`
}

type globalNotificationHooksRequest struct {
	OnWarning []string `json:"on_warning,omitempty" doc:"Hook ids dispatched on warning run outcomes"`
	OnError   []string `json:"on_error,omitempty" doc:"Hook ids dispatched on failed run outcomes"`
}

type notificationSettingsOutput struct {
	Body globalNotificationHooksResponse
}
type updateNotificationSettingsInput struct {
	Body globalNotificationHooksRequest
}

type notificationTestRequest struct {
	Trigger string `json:"trigger,omitempty" doc:"Trigger to test: on_warning or on_error (default both)"`
	HookID  string `json:"hook_id,omitempty" doc:"Specific hook id to test (skips configured targets)"`
}

type notificationTestInput struct{ Body notificationTestRequest }

type notificationTestResult struct {
	Trigger    string `json:"trigger"`
	HookID     string `json:"hook_id"`
	StatusCode int    `json:"status_code"`
	DurationMS int64  `json:"duration_ms"`
}

type notificationTestResponse struct {
	Tested  int                      `json:"tested"`
	Results []notificationTestResult `json:"results"`
}

type notificationTestOutput struct{ Body notificationTestResponse }

type globalHookDispatcher interface {
	Dispatch(ctx context.Context, trigger hooks.Trigger, hookIDs []string, payload hooks.Payload) error
}

func (s *Server) registerNotificationOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getNotificationSettings",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/settings/notifications",
		Summary:     "Get global warning/error notification hook targets",
		Tags:        []string{"settings"},
	}, s.getNotificationSettings)
	huma.Register(api, huma.Operation{
		OperationID:  "updateNotificationSettings",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/settings/notifications",
		Summary:      "Update global warning/error notification hook targets",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateNotificationSettings)
	huma.Register(api, huma.Operation{
		OperationID:  "testNotificationSettings",
		Method:       http.MethodPost,
		Path:         apiPrefix + "/settings/notifications/test",
		Summary:      "Send a test delivery through configured notification hooks",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.testNotificationSettings)
}

func notificationResponse(cfg *store.GlobalNotificationHooks) globalNotificationHooksResponse {
	out := globalNotificationHooksResponse{OnWarning: []string{}, OnError: []string{}}
	if cfg == nil {
		return out
	}
	if cfg.OnWarning != nil {
		out.OnWarning = append([]string(nil), cfg.OnWarning...)
	}
	if cfg.OnError != nil {
		out.OnError = append([]string(nil), cfg.OnError...)
	}
	return out
}

func (s *Server) getNotificationSettings(ctx context.Context, _ *struct{}) (*notificationSettingsOutput, error) {
	cfg, err := s.store.GetGlobalNotificationHooks(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	return &notificationSettingsOutput{Body: notificationResponse(cfg)}, nil
}

func normalizeNotificationTargets(field string, ids []string) ([]string, error) {
	if len(ids) > maxGlobalNotificationHooks {
		return nil, huma.Error400BadRequest(field + " accepts at most 32 hook ids")
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for i, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, huma.Error400BadRequest(field + "[" + strconv.Itoa(i) + "] must not be empty")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func (s *Server) validateNotificationTargets(ctx context.Context, ids []string) error {
	for _, id := range ids {
		hook, err := s.store.GetHook(ctx, id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return huma.Error400BadRequest("notification target references an unknown hook")
			}
			return apiError(err)
		}
		if hook.Type != store.HookTypeHTTP {
			return huma.Error400BadRequest("notification target must be an http hook")
		}
		cfg, err := hooks.ParseConfig(hook.Config)
		if err != nil {
			if statusErr := hookValidationError(err); statusErr != nil {
				return statusErr
			}
			return huma.Error400BadRequest("notification target hook config is invalid: " + err.Error())
		}
		mode := hooks.AllowedHostsExternal
		if provider, ok := s.hooks.(interface{ AllowedHosts() hooks.AllowedHosts }); ok {
			mode = provider.AllowedHosts()
		} else if envMode, ok := hooks.AllowedHostsFromEnv(os.Getenv); ok {
			mode = envMode
		}
		parsed, err := url.Parse(cfg.URL)
		if err != nil || parsed.Hostname() == "" {
			return huma.Error400BadRequest("notification target hook URL is invalid")
		}
		if err := hooks.ValidateHostEgress(mode, parsed.Hostname()); err != nil {
			return huma.Error400BadRequest("notification target hook host is blocked by the hook egress policy")
		}
	}
	return nil
}

func (s *Server) updateNotificationSettings(ctx context.Context, in *updateNotificationSettingsInput) (*notificationSettingsOutput, error) {
	onWarning, err := normalizeNotificationTargets("on_warning", in.Body.OnWarning)
	if err != nil {
		return nil, err
	}
	onError, err := normalizeNotificationTargets("on_error", in.Body.OnError)
	if err != nil {
		return nil, err
	}
	if err := s.validateNotificationTargets(ctx, onWarning); err != nil {
		return nil, err
	}
	if err := s.validateNotificationTargets(ctx, onError); err != nil {
		return nil, err
	}
	updated, err := s.store.SetGlobalNotificationHooks(ctx, store.GlobalNotificationHooks{
		OnWarning: onWarning,
		OnError:   onError,
	})
	if err != nil {
		return nil, apiError(err)
	}
	s.recordAdminAudit(ctx, "settings.notifications.update", "app_setting", store.SettingGlobalNotificationHooks, store.SettingGlobalNotificationHooks, map[string]any{
		"on_warning_count": len(updated.OnWarning),
		"on_error_count":   len(updated.OnError),
	})
	return &notificationSettingsOutput{Body: notificationResponse(updated)}, nil
}

func (s *Server) testNotificationSettings(ctx context.Context, in *notificationTestInput) (*notificationTestOutput, error) {
	if s.hooks == nil {
		return nil, huma.Error501NotImplemented("hook test is not configured")
	}
	trigger := strings.TrimSpace(in.Body.Trigger)
	hookID := strings.TrimSpace(in.Body.HookID)
	type target struct {
		trigger string
		hookID  string
	}
	var targets []target
	if hookID != "" {
		if trigger != "" && trigger != "on_warning" && trigger != "on_error" && trigger != "on_success" && trigger != "on_failure" && trigger != "on_start" {
			return nil, huma.Error400BadRequest("trigger must be on_warning, on_error, on_success, on_failure or on_start")
		}
		if trigger == "" {
			trigger = "on_warning"
		}
		targets = append(targets, target{trigger: trigger, hookID: hookID})
	}
	if len(targets) == 0 {
		cfg, err := s.store.GetGlobalNotificationHooks(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		wantWarning := trigger == "" || trigger == "on_warning"
		wantError := trigger == "" || trigger == "on_error"
		if trigger != "" && trigger != "on_warning" && trigger != "on_error" {
			return nil, huma.Error400BadRequest("trigger must be on_warning or on_error")
		}
		if wantWarning {
			for _, id := range cfg.OnWarning {
				targets = append(targets, target{trigger: "on_warning", hookID: id})
			}
		}
		if wantError {
			for _, id := range cfg.OnError {
				targets = append(targets, target{trigger: "on_error", hookID: id})
			}
		}
		if len(targets) == 0 {
			return nil, huma.Error400BadRequest("no notification hooks are configured")
		}
	}
	response := notificationTestResponse{Results: make([]notificationTestResult, 0, len(targets))}
	for _, item := range targets {
		if _, err := s.store.GetHook(ctx, item.hookID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, huma.Error400BadRequest("notification target references an unknown hook")
			}
			return nil, apiError(err)
		}
		result, err := s.hooks.TestHook(ctx, item.hookID)
		if err != nil {
			return nil, hookTestHTTPError(err)
		}
		response.Results = append(response.Results, notificationTestResult{
			Trigger:    item.trigger,
			HookID:     item.hookID,
			StatusCode: result.StatusCode,
			DurationMS: result.Duration.Milliseconds(),
		})
	}
	response.Tested = len(response.Results)
	return &notificationTestOutput{Body: response}, nil
}

// NotifyRunFinalized dispatches best-effort global warning/error notifications
// for a persisted run. Failures never propagate to the caller or change run
// state. Dispatcher.Dispatch is non-blocking and audits delivery failures.
func (s *Server) NotifyRunFinalized(ctx context.Context, run *store.Run) {
	if s == nil || run == nil {
		return
	}
	if run.Status != store.RunStatusCompletedWithWarnings && run.Status != store.RunStatusFailed {
		return
	}
	name := ""
	if run.BackupID != nil && strings.TrimSpace(*run.BackupID) != "" {
		if backup, err := s.store.GetBackup(ctx, *run.BackupID); err == nil {
			name = backup.Name
		}
	}
	if name == "" {
		if repo, err := s.store.GetRepository(ctx, run.RepoID); err == nil {
			name = repo.Name
		}
	}
	s.NotifyRunOutcome(ctx, run.ID, name, run.Status, run.ErrorMsg)
}

// NotifyRunOutcome dispatches a global notification for a terminal run status
// without requiring the stored row to be loaded again.
func (s *Server) NotifyRunOutcome(ctx context.Context, runID, name string, status store.RunStatus, errorMsg string) {
	if s == nil || strings.TrimSpace(runID) == "" {
		return
	}
	if status != store.RunStatusCompletedWithWarnings && status != store.RunStatusFailed {
		return
	}
	dispatcher, ok := s.hooks.(globalHookDispatcher)
	if !ok || dispatcher == nil {
		return
	}
	cfg, err := s.store.GetGlobalNotificationHooks(ctx)
	if err != nil {
		s.logger.Warn("load global notification hooks failed", "error", err)
		return
	}
	trigger := hooks.TriggerError
	ids := cfg.OnError
	if status == store.RunStatusCompletedWithWarnings {
		trigger = hooks.TriggerWarning
		ids = cfg.OnWarning
	}
	if len(ids) == 0 {
		return
	}
	if err := dispatcher.Dispatch(ctx, trigger, ids, hooks.Payload{
		JobName:  name,
		RunID:    runID,
		Status:   string(status),
		ErrorMsg: errorMsg,
	}); err != nil {
		s.logger.Warn("dispatch global notification failed", "run_id", runID, "trigger", string(trigger), "error", err)
	}
}
