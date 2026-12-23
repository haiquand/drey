package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// GitSyncDeleteReferences returns safe descriptions of external resources that
// reference entities owned by the given sync. Empty means cascade deletion is
// safe.
func (s *Store) GitSyncDeleteReferences(ctx context.Context, syncID string) ([]string, error) {
	var refs []string
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		cfg, _, _, err := scanGitSync(tx.QueryRowContext(ctx,
			`SELECT `+gitSyncColumns+` FROM git_syncs WHERE id = ?`, strings.TrimSpace(syncID)), strings.TrimSpace(syncID))
		if err != nil {
			return err
		}
		_, _, refs, err = gitSyncDeleteReferencesTx(ctx, tx, cfg)
		return err
	})
	return refs, err
}

// DeleteGitSyncCascade deletes a sync and its owned Drey database rows in
// reverse topological order. Any external reference returns ErrConflict naming
// the referencing resources and deletes nothing. Disk/restic data is never
// touched here.
func (s *Store) DeleteGitSyncCascade(ctx context.Context, syncID string) error {
	id := strings.TrimSpace(syncID)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		cfg, _, _, err := scanGitSync(tx.QueryRowContext(ctx,
			`SELECT `+gitSyncColumns+` FROM git_syncs WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		own, owned, refs, err := gitSyncDeleteReferencesTx(ctx, tx, cfg)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return fmt.Errorf("%w: cannot delete GitOps sync %q; referenced by %s",
				ErrConflict, cfg.Name, strings.Join(refs, "; "))
		}
		// Reverse topological order: jobs -> backups -> hooks -> sources ->
		// repositories -> the sync row. Runs/job_runs follow existing FK
		// semantics (SET NULL/CASCADE) rather than being blocked.
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM jobs WHERE managed_by = ?`, []any{own}},
			{`DELETE FROM backups WHERE managed_by = ?`, []any{own}},
			{`DELETE FROM hooks WHERE managed_by = ?`, []any{own}},
			{`DELETE FROM sources WHERE managed_by = ?`, []any{own}},
			{`DELETE FROM repositories WHERE managed_by = ?`, []any{own}},
			{`DELETE FROM git_syncs WHERE id = ?`, []any{cfg.ID}},
		} {
			if _, err := tx.ExecContext(ctx, statement.query, statement.args...); err != nil {
				return fmt.Errorf("store: delete git sync cascade: %w", classifyError(err))
			}
		}
		_ = owned
		return nil
	})
}

func gitSyncDeleteReferencesTx(ctx context.Context, tx *sql.Tx, cfg *GitSync) (string, map[string]map[string]string, []string, error) {
	own := "git:" + strings.TrimSpace(cfg.Name)
	owned := map[string]map[string]string{
		"repositories": {},
		"sources":      {},
		"hooks":        {},
		"backups":      {},
		"jobs":         {},
	}
	tables := []string{"repositories", "sources", "hooks", "backups", "jobs"}
	for _, table := range tables {
		rows, err := tx.QueryContext(ctx, `SELECT id, name FROM `+table+` WHERE managed_by = ?`, own)
		if err != nil {
			return "", nil, nil, fmt.Errorf("store: collect owned %s: %w", table, classifyError(err))
		}
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				_ = rows.Close()
				return "", nil, nil, fmt.Errorf("store: scan owned %s: %w", table, err)
			}
			owned[table][id] = name
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return "", nil, nil, fmt.Errorf("store: iterate owned %s: %w", table, err)
		}
		if err := rows.Close(); err != nil {
			return "", nil, nil, fmt.Errorf("store: close owned %s: %w", table, err)
		}
	}

	seen := map[string]struct{}{}
	var refs []string
	addRef := func(message string) {
		if _, dup := seen[message]; dup {
			return
		}
		seen[message] = struct{}{}
		refs = append(refs, message)
	}

	// External backups referencing owned repositories or sources.
	rows, err := tx.QueryContext(ctx, `SELECT name, COALESCE(repo_id, ''), COALESCE(source_id, '')
		FROM backups WHERE managed_by <> ? ORDER BY name`, own)
	if err != nil {
		return "", nil, nil, fmt.Errorf("store: scan external backups: %w", classifyError(err))
	}
	for rows.Next() {
		var name, repoID, sourceID string
		if err := rows.Scan(&name, &repoID, &sourceID); err != nil {
			_ = rows.Close()
			return "", nil, nil, fmt.Errorf("store: scan external backup: %w", err)
		}
		if repoName, ok := owned["repositories"][repoID]; ok {
			addRef(fmt.Sprintf("backup %q references repository %q", name, repoName))
		}
		if sourceName, ok := owned["sources"][sourceID]; ok {
			addRef(fmt.Sprintf("backup %q references source %q", name, sourceName))
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", nil, nil, fmt.Errorf("store: iterate external backups: %w", err)
	}
	if err := rows.Close(); err != nil {
		return "", nil, nil, fmt.Errorf("store: close external backups: %w", err)
	}

	// External jobs referencing owned backups/repositories/hooks/sources from
	// their stored definition or hook bindings.
	rows, err = tx.QueryContext(ctx, `SELECT name, definition_json, hooks_json
		FROM jobs WHERE managed_by <> ? ORDER BY name`, own)
	if err != nil {
		return "", nil, nil, fmt.Errorf("store: scan external jobs: %w", classifyError(err))
	}
	for rows.Next() {
		var name, definitionJSON, hooksJSON string
		if err := rows.Scan(&name, &definitionJSON, &hooksJSON); err != nil {
			_ = rows.Close()
			return "", nil, nil, fmt.Errorf("store: scan external job: %w", err)
		}
		var definition any
		if err := json.Unmarshal([]byte(definitionJSON), &definition); err != nil {
			definition = nil
		}
		ownedNames := ownedNamesByKind(owned)
		collectJobDefinitionReferences(definition, name, owned, ownedNames, addRef)
		var hooksValue any
		if err := json.Unmarshal([]byte(hooksJSON), &hooksValue); err != nil {
			hooksValue = nil
		}
		collectJobHookReferences(hooksValue, name, owned["hooks"], ownedNames["hooks"], addRef)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", nil, nil, fmt.Errorf("store: iterate external jobs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return "", nil, nil, fmt.Errorf("store: close external jobs: %w", err)
	}

	// Repository tokens and agent grants are external FK references to owned
	// repositories; block rather than silently revoking/removing them.
	tokenRows, err := tx.QueryContext(ctx, `SELECT t.name, r.name
		FROM repo_tokens t JOIN repositories r ON r.id = t.repo_id
		WHERE r.managed_by = ? ORDER BY t.name`, own)
	if err != nil {
		return "", nil, nil, fmt.Errorf("store: scan owned repository tokens: %w", classifyError(err))
	}
	for tokenRows.Next() {
		var tokenName, repoName string
		if err := tokenRows.Scan(&tokenName, &repoName); err != nil {
			_ = tokenRows.Close()
			return "", nil, nil, fmt.Errorf("store: scan repository token: %w", err)
		}
		addRef(fmt.Sprintf("repository token %q references repository %q", tokenName, repoName))
	}
	if err := tokenRows.Err(); err != nil {
		_ = tokenRows.Close()
		return "", nil, nil, fmt.Errorf("store: iterate repository tokens: %w", err)
	}
	if err := tokenRows.Close(); err != nil {
		return "", nil, nil, fmt.Errorf("store: close repository tokens: %w", err)
	}

	grantRows, err := tx.QueryContext(ctx, `SELECT g.agent_id, r.name
		FROM agent_repo_grants g JOIN repositories r ON r.id = g.repo_id
		WHERE r.managed_by = ? ORDER BY g.agent_id`, own)
	if err != nil {
		return "", nil, nil, fmt.Errorf("store: scan owned agent grants: %w", classifyError(err))
	}
	for grantRows.Next() {
		var agentID, repoName string
		if err := grantRows.Scan(&agentID, &repoName); err != nil {
			_ = grantRows.Close()
			return "", nil, nil, fmt.Errorf("store: scan agent grant: %w", err)
		}
		addRef(fmt.Sprintf("agent grant for agent %q references repository %q", agentID, repoName))
	}
	if err := grantRows.Err(); err != nil {
		_ = grantRows.Close()
		return "", nil, nil, fmt.Errorf("store: iterate agent grants: %w", err)
	}
	if err := grantRows.Close(); err != nil {
		return "", nil, nil, fmt.Errorf("store: close agent grants: %w", err)
	}

	sort.Strings(refs)
	return own, owned, refs, nil
}

func ownedNamesByKind(owned map[string]map[string]string) map[string]map[string]string {
	out := make(map[string]map[string]string, len(owned))
	for kind, items := range owned {
		names := make(map[string]string, len(items))
		for id, name := range items {
			names[name] = id
		}
		out[kind] = names
	}
	return out
}

func collectJobDefinitionReferences(value any, jobName string, owned, ownedNames map[string]map[string]string, addRef func(string)) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if text, ok := item.(string); ok {
				switch key {
				case "backup_id":
					if name, found := owned["backups"][text]; found {
						addRef(fmt.Sprintf("job %q references backup %q", jobName, name))
					}
				case "backup_name":
					if _, found := ownedNames["backups"][text]; found {
						addRef(fmt.Sprintf("job %q references backup %q", jobName, text))
					}
				case "repo_id":
					if name, found := owned["repositories"][text]; found {
						addRef(fmt.Sprintf("job %q references repository %q", jobName, name))
					}
				case "repo_name":
					if _, found := ownedNames["repositories"][text]; found {
						addRef(fmt.Sprintf("job %q references repository %q", jobName, text))
					}
				case "source_id":
					if name, found := owned["sources"][text]; found {
						addRef(fmt.Sprintf("job %q references source %q", jobName, name))
					}
				case "source_name":
					if _, found := ownedNames["sources"][text]; found {
						addRef(fmt.Sprintf("job %q references source %q", jobName, text))
					}
				case "hook_id":
					if name, found := owned["hooks"][text]; found {
						addRef(fmt.Sprintf("job %q references hook %q", jobName, name))
					}
				case "hook_name":
					if _, found := ownedNames["hooks"][text]; found {
						addRef(fmt.Sprintf("job %q references hook %q", jobName, text))
					}
				}
			}
			collectJobDefinitionReferences(item, jobName, owned, ownedNames, addRef)
		}
	case []any:
		for _, item := range typed {
			collectJobDefinitionReferences(item, jobName, owned, ownedNames, addRef)
		}
	}
}

func collectJobHookReferences(value any, jobName string, ownedHooks map[string]string, ownedHookNames map[string]string, addRef func(string)) {
	switch typed := value.(type) {
	case map[string]any:
		for _, item := range typed {
			collectJobHookReferences(item, jobName, ownedHooks, ownedHookNames, addRef)
		}
	case []any:
		for _, item := range typed {
			collectJobHookReferences(item, jobName, ownedHooks, ownedHookNames, addRef)
		}
	case string:
		if name, found := ownedHooks[typed]; found {
			addRef(fmt.Sprintf("job %q references hook %q", jobName, name))
			return
		}
		if _, found := ownedHookNames[typed]; found {
			addRef(fmt.Sprintf("job %q references hook %q", jobName, typed))
		}
	}
}
