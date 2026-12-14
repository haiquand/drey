package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const planColumns = `id, name, repo_id, sources, excludes, tags, retention, schedule_json, created_at, updated_at`

// CreatePlan inserts a plan. Sources, excludes and tags must be non-empty
// string lists; retention must be a JSON object. A missing repository surfaces
// as ErrConflict through the foreign key.
func (s *Store) CreatePlan(ctx context.Context, params CreatePlanParams) (*Plan, error) {
	name, err := validateName("plan", params.Name)
	if err != nil {
		return nil, err
	}
	repoID, err := validateText("plan repository id", params.RepoID)
	if err != nil {
		return nil, err
	}
	plan := &Plan{Name: name, RepoID: repoID}
	if plan.Sources, err = normalizeStringList("sources", params.Sources); err != nil {
		return nil, err
	}
	if plan.Excludes, err = normalizeStringList("excludes", params.Excludes); err != nil {
		return nil, err
	}
	if plan.Tags, err = normalizeStringList("tags", params.Tags); err != nil {
		return nil, err
	}
	if plan.Retention, err = normalizeObject("retention", params.Retention); err != nil {
		return nil, err
	}
	schedule := Schedule{}
	if params.Schedule != nil {
		schedule = *params.Schedule
	}
	if plan.Schedule, err = normalizeSchedule("plan", schedule); err != nil {
		return nil, err
	}
	sources, err := marshalStringList("sources", plan.Sources)
	if err != nil {
		return nil, err
	}
	excludes, err := marshalStringList("excludes", plan.Excludes)
	if err != nil {
		return nil, err
	}
	tags, err := marshalStringList("tags", plan.Tags)
	if err != nil {
		return nil, err
	}
	retention, err := marshalObject("retention", plan.Retention)
	if err != nil {
		return nil, err
	}
	scheduleJSON, err := marshalSchedule("plan", plan.Schedule)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO plans (`+planColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, plan.Name, plan.RepoID, sources, excludes, tags, retention, scheduleJSON, now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create plan %q: %w", plan.Name, classifyError(err))
	}
	return s.GetPlan(ctx, id)
}

// GetPlan loads a plan by id.
func (s *Store) GetPlan(ctx context.Context, id string) (*Plan, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM plans WHERE id = ?`, id)
	return scanPlan(row, id)
}

// GetPlanByName loads a plan by its unique name.
func (s *Store) GetPlanByName(ctx context.Context, name string) (*Plan, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM plans WHERE name = ?`, strings.TrimSpace(name))
	return scanPlan(row, strings.TrimSpace(name))
}

// ListPlans returns every plan ordered by name.
func (s *Store) ListPlans(ctx context.Context) ([]Plan, error) {
	return s.queryPlans(ctx, `SELECT `+planColumns+` FROM plans ORDER BY name`)
}

// ListPlansByRepo returns the plans of a repository ordered by name.
func (s *Store) ListPlansByRepo(ctx context.Context, repoID string) ([]Plan, error) {
	return s.queryPlans(ctx, `SELECT `+planColumns+` FROM plans WHERE repo_id = ? ORDER BY name`,
		strings.TrimSpace(repoID))
}

// UpdatePlan applies the non-nil fields and returns the stored row.
func (s *Store) UpdatePlan(ctx context.Context, id string, params UpdatePlanParams) (*Plan, error) {
	var updated *Plan
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		plan, err := scanPlan(tx.QueryRowContext(ctx,
			`SELECT `+planColumns+` FROM plans WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if plan.Name, err = validateName("plan", *params.Name); err != nil {
				return err
			}
		}
		if params.RepoID != nil {
			if plan.RepoID, err = validateText("plan repository id", *params.RepoID); err != nil {
				return err
			}
		}
		if params.Sources != nil {
			if plan.Sources, err = normalizeStringList("sources", *params.Sources); err != nil {
				return err
			}
		}
		if params.Excludes != nil {
			if plan.Excludes, err = normalizeStringList("excludes", *params.Excludes); err != nil {
				return err
			}
		}
		if params.Tags != nil {
			if plan.Tags, err = normalizeStringList("tags", *params.Tags); err != nil {
				return err
			}
		}
		if params.Retention != nil {
			if plan.Retention, err = normalizeObject("retention", *params.Retention); err != nil {
				return err
			}
		}
		if params.Schedule != nil {
			if plan.Schedule, err = normalizeSchedule("plan", *params.Schedule); err != nil {
				return err
			}
		}
		sources, err := marshalStringList("sources", plan.Sources)
		if err != nil {
			return err
		}
		excludes, err := marshalStringList("excludes", plan.Excludes)
		if err != nil {
			return err
		}
		tags, err := marshalStringList("tags", plan.Tags)
		if err != nil {
			return err
		}
		retention, err := marshalObject("retention", plan.Retention)
		if err != nil {
			return err
		}
		scheduleJSON, err := marshalSchedule("plan", plan.Schedule)
		if err != nil {
			return err
		}
		plan.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE plans
			SET name = ?, repo_id = ?, sources = ?, excludes = ?, tags = ?, retention = ?, schedule_json = ?, updated_at = ?
			WHERE id = ?`,
			plan.Name, plan.RepoID, sources, excludes, tags, retention, scheduleJSON, toMillis(plan.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update plan %q: %w", id, classifyError(err))
		}
		// Re-read so the returned value has the same canonical JSON shape as
		// GetPlan (numbers in retention become float64, for example).
		stored, err := scanPlan(tx.QueryRowContext(ctx,
			`SELECT `+planColumns+` FROM plans WHERE id = ?`, id), id)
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

// DeletePlan removes a plan; its runs cascade.
func (s *Store) DeletePlan(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM plans WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete plan %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete plan %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: plan %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryPlans(ctx context.Context, query string, args ...any) ([]Plan, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	defer rows.Close()

	plans := make([]Plan, 0, 8)
	for rows.Next() {
		plan, err := scanPlan(rows, "")
		if err != nil {
			return nil, err
		}
		plans = append(plans, *plan)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	return plans, nil
}

func scanPlan(row scanner, id string) (*Plan, error) {
	var (
		plan                 Plan
		sources, excludes    string
		tags, retention      string
		scheduleJSON         string
		createdAt, updatedAt int64
	)
	if err := row.Scan(&plan.ID, &plan.Name, &plan.RepoID, &sources, &excludes,
		&tags, &retention, &scheduleJSON, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: plan %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan plan: %w", err)
	}
	var err error
	if plan.Sources, err = parseStringList("sources", sources); err != nil {
		return nil, err
	}
	if plan.Excludes, err = parseStringList("excludes", excludes); err != nil {
		return nil, err
	}
	if plan.Tags, err = parseStringList("tags", tags); err != nil {
		return nil, err
	}
	if plan.Retention, err = parseObject("retention", retention); err != nil {
		return nil, err
	}
	if plan.Schedule, err = parseSchedule("plan", scheduleJSON); err != nil {
		return nil, err
	}
	plan.CreatedAt = toTime(createdAt)
	plan.UpdatedAt = toTime(updatedAt)
	return &plan, nil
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
