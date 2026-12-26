package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const sourceColumns = `id, name, paths_json, excludes_json, agent_id, managed_by, created_at, updated_at`

// CreateSource inserts a reusable source definition. Paths must be a non-empty
// string list; excludes default to an empty list.
func (s *Store) CreateSource(ctx context.Context, params CreateSourceParams) (*Source, error) {
	name, err := validateName("source", params.Name)
	if err != nil {
		return nil, err
	}
	paths, err := normalizeStringList("source paths", params.Paths)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: source paths must contain at least one path", ErrInvalid)
	}
	excludes, err := normalizeStringList("source excludes", params.Excludes)
	if err != nil {
		return nil, err
	}
	agentID := strings.TrimSpace(params.AgentID)
	managedBy := strings.TrimSpace(params.ManagedBy)
	if managedBy == "" {
		managedBy = DefaultManagedBy
	}
	pathsJSON, err := marshalStringList("source paths", paths)
	if err != nil {
		return nil, err
	}
	excludesJSON, err := marshalStringList("source excludes", excludes)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := formatSourceTime(s.now())
	var created *Source
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if agentID != "" {
			if err := ensureAgentExistsTx(ctx, tx, agentID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sources (`+sourceColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			id, name, pathsJSON, excludesJSON, agentID, managedBy, now, now,
		); err != nil {
			return fmt.Errorf("store: create source %q: %w", name, classifyError(err))
		}
		stored, err := scanSource(tx.QueryRowContext(ctx,
			`SELECT `+sourceColumns+` FROM sources WHERE id = ?`, id), id)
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

// GetSource loads a source by id.
func (s *Store) GetSource(ctx context.Context, id string) (*Source, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+sourceColumns+` FROM sources WHERE id = ?`, id)
	return scanSource(row, id)
}

// GetSourceByName loads a source by its unique name.
func (s *Store) GetSourceByName(ctx context.Context, name string) (*Source, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+sourceColumns+` FROM sources WHERE name = ?`, trimmed)
	return scanSource(row, trimmed)
}

// ListSources returns every source ordered by name.
func (s *Store) ListSources(ctx context.Context) ([]Source, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sourceColumns+` FROM sources ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list sources: %w", err)
	}
	defer rows.Close()

	sources := make([]Source, 0, 8)
	for rows.Next() {
		source, err := scanSource(rows, "")
		if err != nil {
			return nil, err
		}
		sources = append(sources, *source)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list sources: %w", err)
	}
	return sources, nil
}

// UpdateSource applies the non-nil fields and returns the stored row.
func (s *Store) UpdateSource(ctx context.Context, id string, params UpdateSourceParams) (*Source, error) {
	var updated *Source
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		source, err := scanSource(tx.QueryRowContext(ctx,
			`SELECT `+sourceColumns+` FROM sources WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if params.Name != nil {
			if source.Name, err = validateName("source", *params.Name); err != nil {
				return err
			}
		}
		if params.Paths != nil {
			paths, err := normalizeStringList("source paths", *params.Paths)
			if err != nil {
				return err
			}
			if len(paths) == 0 {
				return fmt.Errorf("%w: source paths must contain at least one path", ErrInvalid)
			}
			source.Paths = paths
		}
		if params.Excludes != nil {
			if source.Excludes, err = normalizeStringList("source excludes", *params.Excludes); err != nil {
				return err
			}
		}
		agentChanged := false
		if params.AgentID != nil {
			nextAgentID := strings.TrimSpace(*params.AgentID)
			if nextAgentID != "" {
				if err := ensureAgentExistsTx(ctx, tx, nextAgentID); err != nil {
					return err
				}
			}
			agentChanged = source.AgentID != nextAgentID
			if agentChanged {
				sourceOwner := strings.TrimSpace(source.ManagedBy)
				conflicts, err := foreignNonUIBackups(ctx, tx, id, sourceOwner)
				if err != nil {
					return fmt.Errorf("store: check cross-manager backups for source %q: %w", id, err)
				}
				if len(conflicts) > 0 {
					return fmt.Errorf("%w: cannot change agent for source %q (managed_by %q) because it is referenced by backups managed by another owner: %s",
						ErrConflict, source.Name, sourceOwner, strings.Join(conflicts, ", "))
				}
			}
			source.AgentID = nextAgentID
		}
		if params.ManagedBy != nil {
			managedBy := strings.TrimSpace(*params.ManagedBy)
			if managedBy == "" {
				return fmt.Errorf("%w: source managed_by must not be empty", ErrInvalid)
			}
			source.ManagedBy = managedBy
		}
		pathsJSON, err := marshalStringList("source paths", source.Paths)
		if err != nil {
			return err
		}
		excludesJSON, err := marshalStringList("source excludes", source.Excludes)
		if err != nil {
			return err
		}
		source.UpdatedAt = s.now().UTC()
		if _, err := tx.ExecContext(ctx, `UPDATE sources
			SET name = ?, paths_json = ?, excludes_json = ?, agent_id = ?, managed_by = ?, updated_at = ?
			WHERE id = ?`,
			source.Name, pathsJSON, excludesJSON, source.AgentID, source.ManagedBy,
			formatSourceTime(source.UpdatedAt), id,
		); err != nil {
			return fmt.Errorf("store: update source %q: %w", id, classifyError(err))
		}
		// Keep the denormalised mirror on bound backups in sync so legacy
		// readers of backups.sources/excludes see the same source of truth.
		if _, err := tx.ExecContext(ctx, `UPDATE backups
			SET sources = ?, excludes = ?
			WHERE source_id = ?`,
			pathsJSON, excludesJSON, id,
		); err != nil {
			return fmt.Errorf("store: sync backups for source %q: %w", id, classifyError(err))
		}
		// Keep bound backups' inherited agent_id consistent in the same
		// transaction when the source's execution host changes.
		if agentChanged {
			if _, err := tx.ExecContext(ctx, `UPDATE backups
				SET agent_id = ?
				WHERE source_id = ?`,
				nullableStringID(source.AgentID), id,
			); err != nil {
				return fmt.Errorf("store: sync backup agents for source %q: %w", id, classifyError(err))
			}
		}
		stored, err := scanSource(tx.QueryRowContext(ctx,
			`SELECT `+sourceColumns+` FROM sources WHERE id = ?`, id), id)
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

// DeleteSource removes a source that is not referenced by any backup. A
// referenced source returns ErrConflict and is never implicitly unbound.
func (s *Store) DeleteSource(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM sources WHERE id = ?`, id).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("store: source %q: %w", id, ErrNotFound)
			}
			return fmt.Errorf("store: load source %q: %w", id, classifyError(err))
		}
		names, err := referencingBackupNames(ctx, tx,
			`SELECT name FROM backups WHERE source_id = ? ORDER BY name`, id)
		if err != nil {
			return fmt.Errorf("store: check source %q backups: %w", id, err)
		}
		if len(names) > 0 {
			return fmt.Errorf("%w: source %q is referenced by backups: %s",
				ErrConflict, name, strings.Join(names, ", "))
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("store: delete source %q: %w", id, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: delete source %q: %w", id, err)
		}
		if affected == 0 {
			return fmt.Errorf("store: source %q: %w", id, ErrNotFound)
		}
		return nil
	})
}

func ensureAgentExistsTx(ctx context.Context, tx *sql.Tx, agentID string) error {
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE id = ?`, agentID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: agent %q: %w", agentID, ErrNotFound)
		}
		return fmt.Errorf("store: load agent %q: %w", agentID, classifyError(err))
	}
	return nil
}

// foreignNonUIBackups returns formatted "name (managed_by)" entries for bound
// backups whose managed_by is non-UI and differs from sourceOwner. UI-managed
// backups bound to a GitOps source continue to inherit source agent updates
// (see remote_source_test.go), while UI or foreign GitOps sources may never
// implicitly rewrite another GitOps manager's backup.
func foreignNonUIBackups(ctx context.Context, tx *sql.Tx, sourceID, sourceOwner string) ([]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT name, managed_by FROM backups
		 WHERE source_id = ? AND TRIM(managed_by) != '' AND TRIM(managed_by) != ? AND TRIM(managed_by) != ?
		 ORDER BY name`,
		sourceID, DefaultManagedBy, sourceOwner)
	if err != nil {
		return nil, classifyError(err)
	}
	defer rows.Close()
	var conflicts []string
	for rows.Next() {
		var name, owner string
		if err := rows.Scan(&name, &owner); err != nil {
			return nil, err
		}
		conflicts = append(conflicts, fmt.Sprintf("%s (%s)", name, strings.TrimSpace(owner)))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return conflicts, nil
}

func scanSource(row scanner, id string) (*Source, error) {
	var (
		source                  Source
		pathsJSON, excludesJSON string
		createdAt, updatedAt    string
	)
	if err := row.Scan(&source.ID, &source.Name, &pathsJSON, &excludesJSON,
		&source.AgentID, &source.ManagedBy, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: source %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan source: %w", err)
	}
	var err error
	if source.Paths, err = parseStringList("source paths", pathsJSON); err != nil {
		return nil, err
	}
	if source.Excludes, err = parseStringList("source excludes", excludesJSON); err != nil {
		return nil, err
	}
	if source.CreatedAt, err = parseSourceTime("created_at", createdAt); err != nil {
		return nil, err
	}
	if source.UpdatedAt, err = parseSourceTime("updated_at", updatedAt); err != nil {
		return nil, err
	}
	return &source, nil
}

func formatSourceTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseSourceTime(field, raw string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, fmt.Errorf("store: stored source %s is not a timestamp: %w", field, err)
	}
	return parsed.UTC(), nil
}
