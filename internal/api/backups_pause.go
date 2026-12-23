package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

type pauseAllResponse struct {
	Paused                bool `json:"paused"`
	AffectedCount         int  `json:"affected_count"`
	GitopsUnaffectedCount int  `json:"gitops_unaffected_count"`
}

type resumeAllResponse struct {
	Paused        bool `json:"paused"`
	AffectedCount int  `json:"affected_count"`
}

type pauseAllOutput struct{ Body pauseAllResponse }
type resumeAllOutput struct{ Body resumeAllResponse }

func (s *Server) registerBackupPauseOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "pauseAllBackups",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/backups/pause-all",
		Summary:     "Pause all UI-managed backup schedules globally",
		Tags:        []string{"backups"},
	}, s.pauseAllBackups)
	huma.Register(api, huma.Operation{
		OperationID: "resumeAllBackups",
		Method:      http.MethodPost,
		Path:        apiPrefix + "/backups/resume-all",
		Summary:     "Resume UI-managed backup schedules globally",
		Tags:        []string{"backups"},
	}, s.resumeAllBackups)
}

func countScheduledBackupScopes(backups []store.Backup) (affected, gitops int) {
	for i := range backups {
		backup := &backups[i]
		if !backup.Schedule.Active() {
			continue
		}
		if isGitManaged(backup.ManagedBy) {
			gitops++
		} else {
			affected++
		}
	}
	return affected, gitops
}

func countScheduledJobScopes(jobs []store.Job) (affected, gitops int) {
	for i := range jobs {
		job := &jobs[i]
		if !job.Schedule.Active() {
			continue
		}
		if isGitManaged(job.ManagedBy) {
			gitops++
		} else {
			affected++
		}
	}
	return affected, gitops
}

func (s *Server) applyBackupPauseSetting(paused bool) {
	if notifier, ok := s.schedules.(interface{ SetBackupsPaused(bool) }); ok {
		notifier.SetBackupsPaused(paused)
	}
}

func (s *Server) pauseAllBackups(ctx context.Context, _ *struct{}) (*pauseAllOutput, error) {
	backups, err := s.store.ListBackups(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	affected, gitops := countScheduledBackupScopes(backups)
	jobAffected, jobGitops := countScheduledJobScopes(jobs)
	affected += jobAffected
	gitops += jobGitops
	if err := s.store.SetBackupsPaused(ctx, true); err != nil {
		return nil, apiError(err)
	}
	s.applyBackupPauseSetting(true)
	s.recordAdminAudit(ctx, "backups.pause_all", "backup", "all", "all backups", map[string]any{
		"paused":                  true,
		"affected_count":          affected,
		"gitops_unaffected_count": gitops,
	})
	return &pauseAllOutput{Body: pauseAllResponse{
		Paused:                true,
		AffectedCount:         affected,
		GitopsUnaffectedCount: gitops,
	}}, nil
}

func (s *Server) resumeAllBackups(ctx context.Context, _ *struct{}) (*resumeAllOutput, error) {
	backups, err := s.store.ListBackups(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	jobs, err := s.store.ListJobs(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	affected, _ := countScheduledBackupScopes(backups)
	jobAffected, _ := countScheduledJobScopes(jobs)
	affected += jobAffected
	if err := s.store.SetBackupsPaused(ctx, false); err != nil {
		return nil, apiError(err)
	}
	s.applyBackupPauseSetting(false)
	s.recordAdminAudit(ctx, "backups.resume_all", "backup", "all", "all backups", map[string]any{
		"paused":         false,
		"affected_count": affected,
	})
	return &resumeAllOutput{Body: resumeAllResponse{
		Paused:        false,
		AffectedCount: affected,
	}}, nil
}
