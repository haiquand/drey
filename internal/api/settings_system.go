package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
	"github.com/haiquand/drey/internal/version"
)

type systemSettingsResponse struct {
	MaxConcurrentBackups          int    `json:"max_concurrent_backups"`
	MaxConcurrentBackupsEnvLocked bool   `json:"max_concurrent_backups_env_locked"`
	DefaultOverlap                string `json:"default_overlap"`
	ResticVersion                 string `json:"restic_version"`
	BuildCommit                   string `json:"build_commit"`
	UptimeSeconds                 int64  `json:"uptime_seconds"`
}

type systemSettingsOutput struct{ Body systemSettingsResponse }

type updateSystemSettingsRequest struct {
	MaxConcurrentBackups *int    `json:"max_concurrent_backups,omitempty"`
	DefaultOverlap       *string `json:"default_overlap,omitempty"`
}

type updateSystemSettingsInput struct{ Body updateSystemSettingsRequest }

func (s *Server) registerSystemSettingsOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "getSystemSettings",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/settings/system",
		Summary:     "Get runtime system settings",
		Tags:        []string{"settings"},
	}, s.getSystemSettings)
	huma.Register(api, huma.Operation{
		OperationID:  "updateSystemSettings",
		Method:       http.MethodPut,
		Path:         apiPrefix + "/settings/system",
		Summary:      "Update runtime system settings",
		Tags:         []string{"settings"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateSystemSettings)
}

func shortBuildCommit() string {
	commit := strings.TrimSpace(version.Commit)
	if commit == "" {
		return "dev"
	}
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

func (s *Server) systemSettingsResponse(ctx context.Context) (systemSettingsResponse, error) {
	limit := store.DefaultMaxConcurrentBackups
	envLocked := s.maxConcurrentEnv != nil
	if envLocked {
		limit = *s.maxConcurrentEnv
	} else {
		stored, err := s.store.GetMaxConcurrentBackups(ctx)
		if err != nil {
			return systemSettingsResponse{}, apiError(err)
		}
		limit = stored
	}
	overlap, err := s.store.GetDefaultOverlapPolicy(ctx)
	if err != nil {
		return systemSettingsResponse{}, apiError(err)
	}
	uptime := int64(0)
	if !s.startedAt.IsZero() {
		if seconds := int64(time.Since(s.startedAt).Seconds()); seconds > 0 {
			uptime = seconds
		}
	}
	resticVersion := s.resticVersion
	if strings.TrimSpace(resticVersion) == "" {
		resticVersion = "unknown"
	}
	return systemSettingsResponse{
		MaxConcurrentBackups:          limit,
		MaxConcurrentBackupsEnvLocked: envLocked,
		DefaultOverlap:                string(overlap),
		ResticVersion:                 resticVersion,
		BuildCommit:                   shortBuildCommit(),
		UptimeSeconds:                 uptime,
	}, nil
}

func (s *Server) getSystemSettings(ctx context.Context, _ *struct{}) (*systemSettingsOutput, error) {
	response, err := s.systemSettingsResponse(ctx)
	if err != nil {
		return nil, err
	}
	return &systemSettingsOutput{Body: response}, nil
}

func (s *Server) updateSystemSettings(ctx context.Context, in *updateSystemSettingsInput) (*systemSettingsOutput, error) {
	changed := make([]string, 0, 2)
	var (
		setMax     *int
		setOverlap *store.ScheduleOverlapPolicy
	)
	// Validate both optional fields (including the env lock) before writing or
	// updating the runtime limiter.
	if in.Body.MaxConcurrentBackups != nil {
		value := *in.Body.MaxConcurrentBackups
		if value < store.MinMaxConcurrentBackups || value > store.MaxMaxConcurrentBackups {
			return nil, huma.Error400BadRequest("max_concurrent_backups must be between 1 and 16")
		}
		if s.maxConcurrentEnv != nil {
			if value != *s.maxConcurrentEnv {
				return nil, huma.Error409Conflict("max_concurrent_backups is locked by DREY_MAX_CONCURRENT_BACKUPS")
			}
		} else {
			current, err := s.store.GetMaxConcurrentBackups(ctx)
			if err != nil {
				return nil, apiError(err)
			}
			if current != value {
				setMax = &value
				changed = append(changed, "max_concurrent_backups")
			}
		}
	}
	if in.Body.DefaultOverlap != nil {
		raw := strings.TrimSpace(*in.Body.DefaultOverlap)
		policy := store.ScheduleOverlapPolicy(raw)
		if policy != store.ScheduleOverlapSkip && policy != store.ScheduleOverlapQueue {
			return nil, huma.Error400BadRequest("default_overlap must be skip or queue")
		}
		current, err := s.store.GetDefaultOverlapPolicy(ctx)
		if err != nil {
			return nil, apiError(err)
		}
		if current != policy {
			setOverlap = &policy
			changed = append(changed, "default_overlap")
		}
	}
	if setMax != nil || setOverlap != nil {
		if err := s.store.SetSystemSettings(ctx, setMax, setOverlap); err != nil {
			return nil, apiError(err)
		}
		if setMax != nil && s.backupLimiter != nil {
			s.backupLimiter.SetLimit(*setMax)
		}
	}
	if len(changed) > 0 {
		s.recordAdminAudit(ctx, "settings.system.update", "app_setting", "system", "system", map[string]any{
			"changed_fields": changed,
		})
	}
	response, err := s.systemSettingsResponse(ctx)
	if err != nil {
		return nil, err
	}
	return &systemSettingsOutput{Body: response}, nil
}
