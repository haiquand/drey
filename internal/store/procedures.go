package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const procedureColumns = `id, name, mode, definition_json, hooks_json, schedule_json, managed_by, created_at, updated_at`

// CreateProcedure inserts a reusable procedure definition.
func (s *Store) CreateProcedure(ctx context.Context, params CreateProcedureParams) (*Procedure, error) {
	name, err := validateName("procedure", params.Name)
	if err != nil {
		return nil, err
	}
	if !params.Mode.valid() {
		return nil, fmt.Errorf("%w: procedure mode %q must be %q or %q",
			ErrInvalid, string(params.Mode), ProcedureModeGraph, ProcedureModeStages)
	}
	definition, err := normalizeObject("procedure definition", params.Definition)
	if err != nil {
		return nil, err
	}
	hooks, err := normalizeObject("procedure hooks", params.Hooks)
	if err != nil {
		return nil, err
	}
	schedule := Schedule{}
	if params.Schedule != nil {
		schedule = *params.Schedule
	}
	if schedule, err = normalizeSchedule("procedure", schedule); err != nil {
		return nil, err
	}
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	definitionJSON, err := marshalObject("procedure definition", definition)
	if err != nil {
		return nil, err
	}
	hooksJSON, err := marshalObject("procedure hooks", hooks)
	if err != nil {
		return nil, err
	}
	scheduleJSON, err := marshalSchedule("procedure", schedule)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO procedures (`+procedureColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(params.Mode), definitionJSON, hooksJSON, scheduleJSON, managedBy, now, now,
	); err != nil {
		return nil, fmt.Errorf("store: create procedure %q: %w", name, classifyError(err))
	}
	return s.GetProcedure(ctx, id)
}

// GetProcedure loads a procedure by id.
func (s *Store) GetProcedure(ctx context.Context, id string) (*Procedure, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+procedureColumns+` FROM procedures WHERE id = ?`, id)
	return scanProcedure(row, id)
}

// GetProcedureByName loads a procedure by its unique name.
func (s *Store) GetProcedureByName(ctx context.Context, name string) (*Procedure, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+procedureColumns+` FROM procedures WHERE name = ?`, trimmed)
	return scanProcedure(row, trimmed)
}

// ListProcedures returns every procedure ordered by name.
func (s *Store) ListProcedures(ctx context.Context) ([]Procedure, error) {
	return s.queryProcedures(ctx, `SELECT `+procedureColumns+` FROM procedures ORDER BY name`)
}

// UpdateProcedure applies the non-nil fields and returns the stored row.
func (s *Store) UpdateProcedure(ctx context.Context, id string, params UpdateProcedureParams) (*Procedure, error) {
	var updated *Procedure
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		procedure, err := scanProcedure(tx.QueryRowContext(ctx,
			`SELECT `+procedureColumns+` FROM procedures WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if procedure.Name, err = validateName("procedure", *params.Name); err != nil {
				return err
			}
		}
		if params.Mode != nil {
			if !params.Mode.valid() {
				return fmt.Errorf("%w: procedure mode %q must be %q or %q",
					ErrInvalid, string(*params.Mode), ProcedureModeGraph, ProcedureModeStages)
			}
			procedure.Mode = *params.Mode
		}
		if params.Definition != nil {
			if procedure.Definition, err = normalizeObject("procedure definition", *params.Definition); err != nil {
				return err
			}
		}
		if params.Hooks != nil {
			if procedure.Hooks, err = normalizeObject("procedure hooks", *params.Hooks); err != nil {
				return err
			}
		}
		if params.Schedule != nil {
			if procedure.Schedule, err = normalizeSchedule("procedure", *params.Schedule); err != nil {
				return err
			}
		}
		if params.ManagedBy != nil {
			if procedure.ManagedBy, err = validateText("procedure managed_by", *params.ManagedBy); err != nil {
				return err
			}
		}
		definitionJSON, err := marshalObject("procedure definition", procedure.Definition)
		if err != nil {
			return err
		}
		hooksJSON, err := marshalObject("procedure hooks", procedure.Hooks)
		if err != nil {
			return err
		}
		scheduleJSON, err := marshalSchedule("procedure", procedure.Schedule)
		if err != nil {
			return err
		}
		procedure.UpdatedAt = toTime(s.nowMillis())
		if _, err := tx.ExecContext(ctx, `UPDATE procedures
			SET name = ?, mode = ?, definition_json = ?, hooks_json = ?, schedule_json = ?, managed_by = ?, updated_at = ?
			WHERE id = ?`,
			procedure.Name, string(procedure.Mode), definitionJSON, hooksJSON, scheduleJSON, procedure.ManagedBy,
			toMillis(procedure.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update procedure %q: %w", id, classifyError(err))
		}
		stored, err := scanProcedure(tx.QueryRowContext(ctx,
			`SELECT `+procedureColumns+` FROM procedures WHERE id = ?`, id), id)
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

// DeleteProcedure removes a procedure. Historical procedure runs are kept and
// lose their procedure association.
func (s *Store) DeleteProcedure(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM procedures WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete procedure %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete procedure %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: procedure %q: %w", id, ErrNotFound)
	}
	return nil
}

func (s *Store) queryProcedures(ctx context.Context, query string, args ...any) ([]Procedure, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list procedures: %w", err)
	}
	defer rows.Close()

	procedures := make([]Procedure, 0, 8)
	for rows.Next() {
		procedure, err := scanProcedure(rows, "")
		if err != nil {
			return nil, err
		}
		procedures = append(procedures, *procedure)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list procedures: %w", err)
	}
	return procedures, nil
}

func scanProcedure(row scanner, id string) (*Procedure, error) {
	var (
		procedure            Procedure
		mode                 string
		definition, hooks    string
		scheduleJSON         string
		createdAt, updatedAt int64
	)
	if err := row.Scan(&procedure.ID, &procedure.Name, &mode, &definition, &hooks,
		&scheduleJSON, &procedure.ManagedBy, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: procedure %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan procedure: %w", err)
	}
	procedure.Mode = ProcedureMode(mode)
	var err error
	if procedure.Definition, err = parseObject("procedure definition", definition); err != nil {
		return nil, err
	}
	if procedure.Hooks, err = parseObject("procedure hooks", hooks); err != nil {
		return nil, err
	}
	if procedure.Schedule, err = parseSchedule("procedure", scheduleJSON); err != nil {
		return nil, err
	}
	procedure.CreatedAt = toTime(createdAt)
	procedure.UpdatedAt = toTime(updatedAt)
	return &procedure, nil
}
