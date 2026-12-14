package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const jobColumns = `id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at`

// CreateJob inserts a reusable job definition.
func (s *Store) CreateJob(ctx context.Context, params CreateJobParams) (*Job, error) {
	name, err := validateName("job", params.Name)
	if err != nil {
		return nil, err
	}
	if !params.Mode.valid() {
		return nil, fmt.Errorf("%w: job mode %q must be %q or %q",
			ErrInvalid, string(params.Mode), JobModeGraph, JobModeStages)
	}
	definition, err := normalizeObject("job definition", params.Definition)
	if err != nil {
		return nil, err
	}
	hooks, err := normalizeObject("job hooks", params.Hooks)
	if err != nil {
		return nil, err
	}
	schedule := Schedule{}
	if params.Schedule != nil {
		schedule = *params.Schedule
	}
	if schedule, err = normalizeSchedule("job", schedule); err != nil {
		return nil, err
	}
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	definitionJSON, err := marshalObject("job definition", definition)
	if err != nil {
		return nil, err
	}
	hooksJSON, err := marshalObject("job hooks", hooks)
	if err != nil {
		return nil, err
	}
	scheduleJSON, err := marshalSchedule("job", schedule)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(params.Mode), definitionJSON, hooksJSON, scheduleJSON, managedBy, now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create job %q: %w", name, classifyError(err))
	}
	return s.GetJob(ctx, id)
}

// GetJob loads a job by id.
func (s *Store) GetJob(ctx context.Context, id string) (*Job, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	return scanJob(row, id)
}

// GetJobByName loads a job by its unique name.
func (s *Store) GetJobByName(ctx context.Context, name string) (*Job, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE name = ?`, trimmed)
	return scanJob(row, trimmed)
}

// ListJobs returns every job ordered by name.
func (s *Store) ListJobs(ctx context.Context) ([]Job, error) {
	return s.queryJobs(ctx, `SELECT `+jobColumns+` FROM jobs ORDER BY name`)
}

// UpdateJob applies the non-nil fields and returns the stored row.
func (s *Store) UpdateJob(ctx context.Context, id string, params UpdateJobParams) (*Job, error) {
	var updated *Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		job, err := scanJob(tx.QueryRowContext(ctx,
			`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if job.Name, err = validateName("job", *params.Name); err != nil {
				return err
			}
		}
		if params.Mode != nil {
			if !params.Mode.valid() {
				return fmt.Errorf("%w: job mode %q must be %q or %q",
					ErrInvalid, string(*params.Mode), JobModeGraph, JobModeStages)
			}
			job.Mode = *params.Mode
		}
		if params.Definition != nil {
			if job.Definition, err = normalizeObject("job definition", *params.Definition); err != nil {
				return err
			}
		}
		if params.Hooks != nil {
			if job.Hooks, err = normalizeObject("job hooks", *params.Hooks); err != nil {
				return err
			}
		}
		if params.Schedule != nil {
			if job.Schedule, err = normalizeSchedule("job", *params.Schedule); err != nil {
				return err
			}
		}
		if params.ManagedBy != nil {
			if job.ManagedBy, err = validateText("job managed_by", *params.ManagedBy); err != nil {
				return err
			}
		}
		definitionJSON, err := marshalObject("job definition", job.Definition)
		if err != nil {
			return err
		}
		hooksJSON, err := marshalObject("job hooks", job.Hooks)
		if err != nil {
			return err
		}
		scheduleJSON, err := marshalSchedule("job", job.Schedule)
		if err != nil {
			return err
		}
		job.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE jobs
			SET name = ?, mode = ?, definition_json = ?, hooks_json = ?, schedule_json = ?, managed_by = ?, updated_at = ?
			WHERE id = ?`,
			job.Name, string(job.Mode), definitionJSON, hooksJSON, scheduleJSON, job.ManagedBy,
			toMillis(job.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update job %q: %w", id, classifyError(err))
		}
		stored, err := scanJob(tx.QueryRowContext(ctx,
			`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id), id)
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

// DeleteJob removes a job. Historical job runs are kept and
// lose their job association.
func (s *Store) DeleteJob(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete job %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete job %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: job %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryJobs(ctx context.Context, query string, args ...any) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]Job, 0, 8)
	for rows.Next() {
		job, err := scanJob(rows, "")
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list jobs: %w", err)
	}
	return jobs, nil
}

func scanJob(row scanner, id string) (*Job, error) {
	var (
		job                  Job
		mode                 string
		definition, hooks    string
		scheduleJSON         string
		createdAt, updatedAt int64
	)
	if err := row.Scan(&job.ID, &job.Name, &mode, &definition, &hooks,
		&scheduleJSON, &job.ManagedBy, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: job %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan job: %w", err)
	}
	job.Mode = JobMode(mode)
	var err error
	if job.Definition, err = parseObject("job definition", definition); err != nil {
		return nil, err
	}
	if job.Hooks, err = parseObject("job hooks", hooks); err != nil {
		return nil, err
	}
	if job.Schedule, err = parseSchedule("job", scheduleJSON); err != nil {
		return nil, err
	}
	job.CreatedAt = toTime(createdAt)
	job.UpdatedAt = toTime(updatedAt)
	return &job, nil
}
