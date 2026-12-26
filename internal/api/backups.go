package api

import (
	"time"

	"github.com/haiquand/drey/internal/store"
)

type backupResponse struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	RepoID           string                `json:"repo_id,omitempty"`
	SourceID         string                `json:"source_id,omitempty"`
	AgentID          string                `json:"agent_id,omitempty"`
	ManagedBy        string                `json:"managed_by"`
	Sources          []string              `json:"sources"`
	Excludes         []string              `json:"excludes"`
	SkipIfUnchanged  bool                  `json:"skip_if_unchanged"`
	Tags             []string              `json:"tags"`
	Retention        map[string]any        `json:"retention"`
	Schedule         *scheduleResponse     `json:"schedule,omitempty"`
	LastRunID        string                `json:"last_run_id,omitempty"`
	LastRunStatus    string                `json:"last_run_status"`
	LastSnapshotID   string                `json:"last_snapshot_id"`
	LastSnapshotSize int64                 `json:"last_snapshot_size"`
	LastRunAt        *time.Time            `json:"last_run_at,omitempty"`
	ParentJobRun     *parentJobRunResponse `json:"parent_job_run,omitempty"`
	CreatedAt        time.Time             `json:"created_at"`
	UpdatedAt        time.Time             `json:"updated_at"`
}

type backupListResponse struct {
	Backups []backupResponse `json:"backups"`
}

type createBackupRequest struct {
	Name            string           `json:"name"`
	RepoID          string           `json:"repo_id,omitempty"`
	SourceID        string           `json:"source_id,omitempty"`
	AgentID         string           `json:"agent_id,omitempty"`
	ManagedBy       string           `json:"managed_by,omitempty"`
	Sources         []string         `json:"sources,omitempty"`
	Excludes        []string         `json:"excludes,omitempty"`
	SkipIfUnchanged bool             `json:"skip_if_unchanged,omitempty"`
	Tags            []string         `json:"tags,omitempty"`
	Retention       map[string]any   `json:"retention,omitempty"`
	Schedule        *scheduleRequest `json:"schedule,omitempty"`
}

type updateBackupRequest struct {
	Name            *string          `json:"name,omitempty"`
	RepoID          *string          `json:"repo_id,omitempty"`
	SourceID        *string          `json:"source_id,omitempty"`
	AgentID         *string          `json:"agent_id,omitempty"`
	ManagedBy       *string          `json:"managed_by,omitempty"`
	Sources         *[]string        `json:"sources,omitempty"`
	Excludes        *[]string        `json:"excludes,omitempty"`
	SkipIfUnchanged *bool            `json:"skip_if_unchanged,omitempty"`
	Tags            *[]string        `json:"tags,omitempty"`
	Retention       *map[string]any  `json:"retention,omitempty"`
	Schedule        *scheduleRequest `json:"schedule,omitempty"`
}

func toBackupResponse(backup *store.Backup) backupResponse {
	return backupResponse{
		ID:               backup.ID,
		Name:             backup.Name,
		RepoID:           backup.RepoID,
		SourceID:         backup.SourceID,
		AgentID:          backup.AgentID,
		ManagedBy:        backup.ManagedBy,
		Sources:          backup.Sources,
		Excludes:         backup.Excludes,
		SkipIfUnchanged:  backup.SkipIfUnchanged,
		Tags:             backup.Tags,
		Retention:        backup.Retention,
		Schedule:         toScheduleResponse(&backup.Schedule),
		LastRunID:        backup.LastRunID,
		LastRunStatus:    backup.LastRunStatus,
		LastSnapshotID:   backup.LastSnapshotID,
		LastSnapshotSize: backup.LastSnapshotSize,
		LastRunAt:        backup.LastRunAt,
		CreatedAt:        backup.CreatedAt,
		UpdatedAt:        backup.UpdatedAt,
	}
}
