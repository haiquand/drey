package api

import (
	"time"

	"github.com/haiquand/drey/internal/store"
)

type backupResponse struct {
	ID                string                `json:"id"`
	Name              string                `json:"name"`
	RepoID            string                `json:"repo_id,omitempty"`
	SourceID          string                `json:"source_id,omitempty"`
	AgentID           string                `json:"agent_id,omitempty"`
	ManagedBy         string                `json:"managed_by"`
	Sources           []string              `json:"sources"`
	Excludes          []string              `json:"excludes"`
	IExcludes         []string              `json:"iexcludes"`
	ExcludeFiles      []string              `json:"exclude_files"`
	ExcludeCaches     bool                  `json:"exclude_caches"`
	ExcludeIfPresent  []string              `json:"exclude_if_present"`
	ExcludeLargerThan string                `json:"exclude_larger_than"`
	OneFileSystem     bool                  `json:"one_file_system"`
	Host              string                `json:"host"`
	Compression       string                `json:"compression"`
	SkipIfUnchanged   bool                  `json:"skip_if_unchanged"`
	LimitUpload       int                   `json:"limit_upload"`
	LimitDownload     int                   `json:"limit_download"`
	ReadConcurrency   int                   `json:"read_concurrency"`
	Tags              []string              `json:"tags"`
	Retention         map[string]any        `json:"retention"`
	Schedule          *scheduleResponse     `json:"schedule,omitempty"`
	LastRunID         string                `json:"last_run_id,omitempty"`
	LastRunStatus     string                `json:"last_run_status"`
	LastSnapshotID    string                `json:"last_snapshot_id"`
	LastSnapshotSize  int64                 `json:"last_snapshot_size"`
	LastRunAt         *time.Time            `json:"last_run_at,omitempty"`
	ParentJobRun      *parentJobRunResponse `json:"parent_job_run,omitempty"`
	CreatedAt         time.Time             `json:"created_at"`
	UpdatedAt         time.Time             `json:"updated_at"`
}

type backupListResponse struct {
	Backups []backupResponse `json:"backups"`
}

type createBackupRequest struct {
	Name              string           `json:"name"`
	RepoID            string           `json:"repo_id,omitempty"`
	SourceID          string           `json:"source_id,omitempty"`
	AgentID           string           `json:"agent_id,omitempty"`
	ManagedBy         string           `json:"managed_by,omitempty"`
	Sources           []string         `json:"sources,omitempty"`
	Excludes          []string         `json:"excludes,omitempty"`
	IExcludes         []string         `json:"iexcludes,omitempty"`
	ExcludeFiles      []string         `json:"exclude_files,omitempty"`
	ExcludeCaches     bool             `json:"exclude_caches,omitempty"`
	ExcludeIfPresent  []string         `json:"exclude_if_present,omitempty"`
	ExcludeLargerThan string           `json:"exclude_larger_than,omitempty"`
	OneFileSystem     bool             `json:"one_file_system,omitempty"`
	Host              string           `json:"host,omitempty"`
	Compression       string           `json:"compression,omitempty"`
	SkipIfUnchanged   bool             `json:"skip_if_unchanged,omitempty"`
	LimitUpload       int              `json:"limit_upload,omitempty"`
	LimitDownload     int              `json:"limit_download,omitempty"`
	ReadConcurrency   int              `json:"read_concurrency,omitempty"`
	Tags              []string         `json:"tags,omitempty"`
	Retention         map[string]any   `json:"retention,omitempty"`
	Schedule          *scheduleRequest `json:"schedule,omitempty"`
}

type updateBackupRequest struct {
	Name              *string          `json:"name,omitempty"`
	RepoID            *string          `json:"repo_id,omitempty"`
	SourceID          *string          `json:"source_id,omitempty"`
	AgentID           *string          `json:"agent_id,omitempty"`
	ManagedBy         *string          `json:"managed_by,omitempty"`
	Sources           *[]string        `json:"sources,omitempty"`
	Excludes          *[]string        `json:"excludes,omitempty"`
	IExcludes         *[]string        `json:"iexcludes,omitempty"`
	ExcludeFiles      *[]string        `json:"exclude_files,omitempty"`
	ExcludeCaches     *bool            `json:"exclude_caches,omitempty"`
	ExcludeIfPresent  *[]string        `json:"exclude_if_present,omitempty"`
	ExcludeLargerThan *string          `json:"exclude_larger_than,omitempty"`
	OneFileSystem     *bool            `json:"one_file_system,omitempty"`
	Host              *string          `json:"host,omitempty"`
	Compression       *string          `json:"compression,omitempty"`
	SkipIfUnchanged   *bool            `json:"skip_if_unchanged,omitempty"`
	LimitUpload       *int             `json:"limit_upload,omitempty"`
	LimitDownload     *int             `json:"limit_download,omitempty"`
	ReadConcurrency   *int             `json:"read_concurrency,omitempty"`
	Tags              *[]string        `json:"tags,omitempty"`
	Retention         *map[string]any  `json:"retention,omitempty"`
	Schedule          *scheduleRequest `json:"schedule,omitempty"`
}

func toBackupResponse(backup *store.Backup) backupResponse {
	return backupResponse{
		ID:                backup.ID,
		Name:              backup.Name,
		RepoID:            backup.RepoID,
		SourceID:          backup.SourceID,
		AgentID:           backup.AgentID,
		ManagedBy:         backup.ManagedBy,
		Sources:           backup.Sources,
		Excludes:          backup.Excludes,
		IExcludes:         backup.IExcludes,
		ExcludeFiles:      backup.ExcludeFiles,
		ExcludeCaches:     backup.ExcludeCaches,
		ExcludeIfPresent:  backup.ExcludeIfPresent,
		ExcludeLargerThan: backup.ExcludeLargerThan,
		OneFileSystem:     backup.OneFileSystem,
		Host:              backup.Host,
		Compression:       backup.Compression,
		SkipIfUnchanged:   backup.SkipIfUnchanged,
		LimitUpload:       backup.LimitUpload,
		LimitDownload:     backup.LimitDownload,
		ReadConcurrency:   backup.ReadConcurrency,
		Tags:              backup.Tags,
		Retention:         backup.Retention,
		Schedule:          toScheduleResponse(&backup.Schedule),
		LastRunID:         backup.LastRunID,
		LastRunStatus:     backup.LastRunStatus,
		LastSnapshotID:    backup.LastSnapshotID,
		LastSnapshotSize:  backup.LastSnapshotSize,
		LastRunAt:         backup.LastRunAt,
		CreatedAt:         backup.CreatedAt,
		UpdatedAt:         backup.UpdatedAt,
	}
}
