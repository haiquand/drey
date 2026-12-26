package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const backupColumns = `id, name, repo_id, source_id, agent_id, managed_by, sources, excludes, iexcludes, exclude_files, exclude_caches, exclude_if_present, exclude_larger_than, one_file_system, host, compression, skip_if_unchanged, limit_upload, limit_download, read_concurrency, tags, retention, schedule_json, last_run_id, last_run_status, last_snapshot_id, last_snapshot_size, last_run_at, created_at, updated_at`

// BackupLastRunNever is the initial last_run_status for a backup without runs.
const BackupLastRunNever = "never_run"

// DefaultBackupCompression is the default restic --compression mode.
const DefaultBackupCompression = "auto"

var resticSizePattern = regexp.MustCompile(`^[0-9]+(?:[kKmMgGtT](?:i?[bB]?)?|[bB])?$`)

// CreateBackup inserts a backup. Sources, excludes and tags must be string
// lists; retention must be a JSON object. A missing repository surfaces as
// ErrConflict through the foreign key.
func (s *Store) CreateBackup(ctx context.Context, params CreateBackupParams) (*Backup, error) {
	name, err := validateName("backup", params.Name)
	if err != nil {
		return nil, err
	}
	repoID, err := validateText("backup repository id", params.RepoID)
	if err != nil {
		return nil, err
	}
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	backup := &Backup{
		Name:            name,
		RepoID:          repoID,
		SourceID:        strings.TrimSpace(params.SourceID),
		AgentID:         strings.TrimSpace(params.AgentID),
		ManagedBy:       managedBy,
		ExcludeCaches:   params.ExcludeCaches,
		OneFileSystem:   params.OneFileSystem,
		SkipIfUnchanged: params.SkipIfUnchanged,
		LimitUpload:     params.LimitUpload,
		LimitDownload:   params.LimitDownload,
		ReadConcurrency: params.ReadConcurrency,
		LastRunStatus:   BackupLastRunNever,
	}
	if backup.Sources, err = normalizeStringList("sources", params.Sources); err != nil {
		return nil, err
	}
	if backup.Excludes, err = normalizeStringList("excludes", params.Excludes); err != nil {
		return nil, err
	}
	if backup.IExcludes, err = normalizeStringList("iexcludes", params.IExcludes); err != nil {
		return nil, err
	}
	if backup.ExcludeFiles, err = normalizeStringList("exclude_files", params.ExcludeFiles); err != nil {
		return nil, err
	}
	if backup.ExcludeIfPresent, err = normalizeStringList("exclude_if_present", params.ExcludeIfPresent); err != nil {
		return nil, err
	}
	if backup.ExcludeLargerThan, err = normalizeExcludeLargerThan(params.ExcludeLargerThan); err != nil {
		return nil, err
	}
	if backup.Host, err = normalizeBackupHost(params.Host); err != nil {
		return nil, err
	}
	if backup.Compression, err = normalizeBackupCompression(params.Compression); err != nil {
		return nil, err
	}
	if err = validateBackupLimits(backup.LimitUpload, backup.LimitDownload, backup.ReadConcurrency); err != nil {
		return nil, err
	}
	if backup.Tags, err = normalizeStringList("tags", params.Tags); err != nil {
		return nil, err
	}
	if backup.Retention, err = normalizeObject("retention", params.Retention); err != nil {
		return nil, err
	}
	schedule := Schedule{}
	if params.Schedule != nil {
		schedule = *params.Schedule
	}
	if backup.Schedule, err = normalizeSchedule("backup", schedule); err != nil {
		return nil, err
	}
	sources, err := marshalStringList("sources", backup.Sources)
	if err != nil {
		return nil, err
	}
	excludes, err := marshalStringList("excludes", backup.Excludes)
	if err != nil {
		return nil, err
	}
	iexcludes, err := marshalStringList("iexcludes", backup.IExcludes)
	if err != nil {
		return nil, err
	}
	excludeFiles, err := marshalStringList("exclude_files", backup.ExcludeFiles)
	if err != nil {
		return nil, err
	}
	excludeIfPresent, err := marshalStringList("exclude_if_present", backup.ExcludeIfPresent)
	if err != nil {
		return nil, err
	}
	tags, err := marshalStringList("tags", backup.Tags)
	if err != nil {
		return nil, err
	}
	retention, err := marshalObject("retention", backup.Retention)
	if err != nil {
		return nil, err
	}
	scheduleJSON, err := marshalSchedule("backup", backup.Schedule)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	var created *Backup
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if backup.SourceID != "" {
			sourceAgentID, found, err := lookupSourceAgentIDTx(ctx, tx, backup.SourceID)
			if err != nil {
				return err
			}
			if found && sourceAgentID != "" {
				if backup.AgentID != "" && backup.AgentID != sourceAgentID {
					return fmt.Errorf("%w: backup agent_id conflicts with bound source agent_id", ErrInvalid)
				}
				backup.AgentID = sourceAgentID
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO backups (`+backupColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, '', 0, NULL, ?, ?)`,
			id, backup.Name, backup.RepoID, nullableStringID(backup.SourceID), nullableStringID(backup.AgentID), backup.ManagedBy,
			sources, excludes, iexcludes, excludeFiles, boolToInt(backup.ExcludeCaches), excludeIfPresent, backup.ExcludeLargerThan, boolToInt(backup.OneFileSystem),
			backup.Host, backup.Compression, boolToInt(backup.SkipIfUnchanged), backup.LimitUpload, backup.LimitDownload, backup.ReadConcurrency,
			tags, retention, scheduleJSON, BackupLastRunNever, now, now,
		); err != nil {
			return fmt.Errorf("store: create backup %q: %w", backup.Name, classifyError(err))
		}
		stored, err := scanBackup(tx.QueryRowContext(ctx,
			`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		created = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// GetBackup loads a backup by id.
func (s *Store) GetBackup(ctx context.Context, id string) (*Backup, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+backupColumns+` FROM backups WHERE id = ?`, id)
	return scanBackup(row, id)
}

// GetBackupByName loads a backup by its unique name.
func (s *Store) GetBackupByName(ctx context.Context, name string) (*Backup, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+backupColumns+` FROM backups WHERE name = ?`, strings.TrimSpace(name))
	return scanBackup(row, strings.TrimSpace(name))
}

// ListBackups returns every backup ordered by name.
func (s *Store) ListBackups(ctx context.Context) ([]Backup, error) {
	return s.queryBackups(ctx, `SELECT `+backupColumns+` FROM backups ORDER BY name`)
}

// ListBackupsByRepo returns the backups of a repository ordered by name.
func (s *Store) ListBackupsByRepo(ctx context.Context, repoID string) ([]Backup, error) {
	return s.queryBackups(ctx, `SELECT `+backupColumns+` FROM backups WHERE repo_id = ? ORDER BY name`,
		strings.TrimSpace(repoID))
}

// UpdateBackup applies the non-nil fields and returns the stored row.
func (s *Store) UpdateBackup(ctx context.Context, id string, params UpdateBackupParams) (*Backup, error) {
	var updated *Backup
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		backup, err := scanBackup(tx.QueryRowContext(ctx,
			`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if backup.Name, err = validateName("backup", *params.Name); err != nil {
				return err
			}
		}
		if params.RepoID != nil {
			if backup.RepoID, err = validateText("backup repository id", *params.RepoID); err != nil {
				return err
			}
		}
		if params.SourceID != nil {
			backup.SourceID = strings.TrimSpace(*params.SourceID)
		}
		explicitAgentID := ""
		if params.AgentID != nil {
			explicitAgentID = strings.TrimSpace(*params.AgentID)
			backup.AgentID = explicitAgentID
		}
		if backup.SourceID != "" {
			sourceAgentID, found, err := lookupSourceAgentIDTx(ctx, tx, backup.SourceID)
			if err != nil {
				return err
			}
			if found && sourceAgentID != "" {
				if params.AgentID != nil && explicitAgentID != "" && explicitAgentID != sourceAgentID {
					return fmt.Errorf("%w: backup agent_id conflicts with bound source agent_id", ErrInvalid)
				}
				backup.AgentID = sourceAgentID
			}
		}
		if params.ManagedBy != nil {
			if backup.ManagedBy, err = validateText("backup managed_by", *params.ManagedBy); err != nil {
				return err
			}
		}
		if params.Sources != nil {
			if backup.Sources, err = normalizeStringList("sources", *params.Sources); err != nil {
				return err
			}
		}
		if params.Excludes != nil {
			if backup.Excludes, err = normalizeStringList("excludes", *params.Excludes); err != nil {
				return err
			}
		}
		if params.IExcludes != nil {
			if backup.IExcludes, err = normalizeStringList("iexcludes", *params.IExcludes); err != nil {
				return err
			}
		}
		if params.ExcludeFiles != nil {
			if backup.ExcludeFiles, err = normalizeStringList("exclude_files", *params.ExcludeFiles); err != nil {
				return err
			}
		}
		if params.ExcludeCaches != nil {
			backup.ExcludeCaches = *params.ExcludeCaches
		}
		if params.ExcludeIfPresent != nil {
			if backup.ExcludeIfPresent, err = normalizeStringList("exclude_if_present", *params.ExcludeIfPresent); err != nil {
				return err
			}
		}
		if params.ExcludeLargerThan != nil {
			if backup.ExcludeLargerThan, err = normalizeExcludeLargerThan(*params.ExcludeLargerThan); err != nil {
				return err
			}
		}
		if params.OneFileSystem != nil {
			backup.OneFileSystem = *params.OneFileSystem
		}
		if params.Host != nil {
			if backup.Host, err = normalizeBackupHost(*params.Host); err != nil {
				return err
			}
		}
		if params.Compression != nil {
			if backup.Compression, err = normalizeBackupCompression(*params.Compression); err != nil {
				return err
			}
		}
		if params.SkipIfUnchanged != nil {
			backup.SkipIfUnchanged = *params.SkipIfUnchanged
		}
		if params.LimitUpload != nil {
			backup.LimitUpload = *params.LimitUpload
		}
		if params.LimitDownload != nil {
			backup.LimitDownload = *params.LimitDownload
		}
		if params.ReadConcurrency != nil {
			backup.ReadConcurrency = *params.ReadConcurrency
		}
		if err = validateBackupLimits(backup.LimitUpload, backup.LimitDownload, backup.ReadConcurrency); err != nil {
			return err
		}
		if params.Tags != nil {
			if backup.Tags, err = normalizeStringList("tags", *params.Tags); err != nil {
				return err
			}
		}
		if params.Retention != nil {
			if backup.Retention, err = normalizeObject("retention", *params.Retention); err != nil {
				return err
			}
		}
		if params.Schedule != nil {
			if backup.Schedule, err = normalizeSchedule("backup", *params.Schedule); err != nil {
				return err
			}
		}
		sources, err := marshalStringList("sources", backup.Sources)
		if err != nil {
			return err
		}
		excludes, err := marshalStringList("excludes", backup.Excludes)
		if err != nil {
			return err
		}
		iexcludes, err := marshalStringList("iexcludes", backup.IExcludes)
		if err != nil {
			return err
		}
		excludeFiles, err := marshalStringList("exclude_files", backup.ExcludeFiles)
		if err != nil {
			return err
		}
		excludeIfPresent, err := marshalStringList("exclude_if_present", backup.ExcludeIfPresent)
		if err != nil {
			return err
		}
		tags, err := marshalStringList("tags", backup.Tags)
		if err != nil {
			return err
		}
		retention, err := marshalObject("retention", backup.Retention)
		if err != nil {
			return err
		}
		scheduleJSON, err := marshalSchedule("backup", backup.Schedule)
		if err != nil {
			return err
		}
		backup.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE backups
			SET name = ?, repo_id = ?, source_id = ?, agent_id = ?, managed_by = ?,
			    sources = ?, excludes = ?, iexcludes = ?, exclude_files = ?, exclude_caches = ?,
			    exclude_if_present = ?, exclude_larger_than = ?, one_file_system = ?,
			    host = ?, compression = ?, skip_if_unchanged = ?,
			    limit_upload = ?, limit_download = ?, read_concurrency = ?,
			    tags = ?, retention = ?, schedule_json = ?, updated_at = ?
			WHERE id = ?`,
			backup.Name, backup.RepoID, nullableStringID(backup.SourceID), nullableStringID(backup.AgentID), backup.ManagedBy,
			sources, excludes, iexcludes, excludeFiles, boolToInt(backup.ExcludeCaches),
			excludeIfPresent, backup.ExcludeLargerThan, boolToInt(backup.OneFileSystem),
			backup.Host, backup.Compression, boolToInt(backup.SkipIfUnchanged),
			backup.LimitUpload, backup.LimitDownload, backup.ReadConcurrency,
			tags, retention, scheduleJSON, toMillis(backup.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update backup %q: %w", id, classifyError(err))
		}
		// Re-read so the returned value has the same canonical JSON shape as
		// GetBackup (numbers in retention become float64, for example).
		stored, err := scanBackup(tx.QueryRowContext(ctx,
			`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		updated = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// DeleteBackup removes a backup; its runs cascade.
func (s *Store) DeleteBackup(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM backups WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete backup %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete backup %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: backup %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryBackups(ctx context.Context, query string, args ...any) ([]Backup, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list backups: %w", err)
	}
	defer rows.Close()

	backups := make([]Backup, 0, 8)
	for rows.Next() {
		backup, err := scanBackup(rows, "")
		if err != nil {
			return nil, err
		}
		backups = append(backups, *backup)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list backups: %w", err)
	}
	return backups, nil
}

func scanBackup(row scanner, id string) (*Backup, error) {
	var (
		backup                                    Backup
		sourceID                                  sql.NullString
		agentID                                   sql.NullString
		sources, excludes                         string
		iexcludes, excludeFiles, excludeIfPresent string
		excludeCaches, oneFileSystem, skipUnch    int
		tags, retention                           string
		scheduleJSON                              string
		lastRunID                                 sql.NullString
		lastRunStatus                             string
		lastSnapshotID                            string
		lastSnapshotSize                          int64
		lastRunAt                                 sql.NullInt64
		createdAt, updatedAt                      int64
	)
	if err := row.Scan(&backup.ID, &backup.Name, &backup.RepoID, &sourceID, &agentID, &backup.ManagedBy,
		&sources, &excludes, &iexcludes, &excludeFiles, &excludeCaches, &excludeIfPresent, &backup.ExcludeLargerThan, &oneFileSystem,
		&backup.Host, &backup.Compression, &skipUnch, &backup.LimitUpload, &backup.LimitDownload, &backup.ReadConcurrency,
		&tags, &retention, &scheduleJSON, &lastRunID, &lastRunStatus, &lastSnapshotID, &lastSnapshotSize, &lastRunAt,
		&createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: backup %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan backup: %w", err)
	}
	if sourceID.Valid {
		backup.SourceID = sourceID.String
	}
	if agentID.Valid {
		backup.AgentID = agentID.String
	}
	var err error
	if backup.Sources, err = parseStringList("sources", sources); err != nil {
		return nil, err
	}
	if backup.Excludes, err = parseStringList("excludes", excludes); err != nil {
		return nil, err
	}
	if backup.IExcludes, err = parseStringList("iexcludes", iexcludes); err != nil {
		return nil, err
	}
	if backup.ExcludeFiles, err = parseStringList("exclude_files", excludeFiles); err != nil {
		return nil, err
	}
	if backup.ExcludeIfPresent, err = parseStringList("exclude_if_present", excludeIfPresent); err != nil {
		return nil, err
	}
	backup.ExcludeCaches = excludeCaches != 0
	backup.OneFileSystem = oneFileSystem != 0
	backup.SkipIfUnchanged = skipUnch != 0
	if strings.TrimSpace(backup.Compression) == "" {
		backup.Compression = DefaultBackupCompression
	}
	if backup.Tags, err = parseStringList("tags", tags); err != nil {
		return nil, err
	}
	if backup.Retention, err = parseObject("retention", retention); err != nil {
		return nil, err
	}
	if backup.Schedule, err = parseSchedule("backup", scheduleJSON); err != nil {
		return nil, err
	}
	if lastRunID.Valid {
		backup.LastRunID = lastRunID.String
	}
	backup.LastRunStatus = strings.TrimSpace(lastRunStatus)
	if backup.LastRunStatus == "" {
		backup.LastRunStatus = BackupLastRunNever
	}
	backup.LastSnapshotID = lastSnapshotID
	backup.LastSnapshotSize = lastSnapshotSize
	if lastRunAt.Valid {
		runAt := toTime(lastRunAt.Int64)
		backup.LastRunAt = &runAt
	}
	backup.CreatedAt = toTime(createdAt)
	backup.UpdatedAt = toTime(updatedAt)
	return &backup, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func normalizeBackupCompression(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultBackupCompression, nil
	}
	switch trimmed {
	case "auto", "off", "max":
		return trimmed, nil
	default:
		return "", fmt.Errorf("%w: backup compression must be one of auto, off, max", ErrInvalid)
	}
}

func normalizeExcludeLargerThan(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !resticSizePattern.MatchString(trimmed) {
		return "", fmt.Errorf("%w: backup exclude_larger_than must be a valid restic size (e.g. 100M, 1G, 512B)", ErrInvalid)
	}
	return trimmed, nil
}

func normalizeBackupHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", fmt.Errorf("%w: backup host must not contain control characters", ErrInvalid)
	}
	return trimmed, nil
}

func validateBackupLimits(limitUpload, limitDownload, readConcurrency int) error {
	if limitUpload < 0 {
		return fmt.Errorf("%w: backup limit_upload must be >= 0", ErrInvalid)
	}
	if limitDownload < 0 {
		return fmt.Errorf("%w: backup limit_download must be >= 0", ErrInvalid)
	}
	if readConcurrency < 0 || readConcurrency > 32 {
		return fmt.Errorf("%w: backup read_concurrency must be 0 or between 1 and 32", ErrInvalid)
	}
	return nil
}

// normalizeStringList copies a list, defaulting nil to empty and rejecting
// entries that are blank.
func normalizeStringList(kind string, values []string) ([]string, error) {
	if values == nil {
		return []string{}, nil
	}
	if _, err := marshalStringList(kind, values); err != nil {
		return nil, err
	}
	out := make([]string, len(values))
	copy(out, values)
	return out, nil
}

// normalizeObject copies a JSON object, defaulting nil to an empty map.
func normalizeObject(kind string, value map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(value))
	for k, v := range value {
		if strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("%w: %s contains an empty key", ErrInvalid, kind)
		}
		out[k] = v
	}
	if _, err := marshalObject(kind, out); err != nil {
		return nil, err
	}
	return out, nil
}

// nullableStringID converts an optional ID string to a SQL NULL when empty.
func nullableStringID(id string) any {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	return strings.TrimSpace(id)
}

func lookupSourceAgentIDTx(ctx context.Context, tx *sql.Tx, sourceID string) (string, bool, error) {
	var agentID string
	err := tx.QueryRowContext(ctx, `SELECT agent_id FROM sources WHERE id = ?`, strings.TrimSpace(sourceID)).Scan(&agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: load source %q agent: %w", sourceID, classifyError(err))
	}
	return strings.TrimSpace(agentID), true, nil
}
