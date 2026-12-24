package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// agentTokenScheme is the fixed prefix of generated Agent bearer tokens.
const agentTokenScheme = "drey_ag_"

const agentColumns = `id, name, token_prefix, token_fingerprint, token_hash,
	hostname, os, arch, version, last_seen_at, revoked_at, created_at, updated_at`

const agentSelectColumns = `id, name, token_prefix, token_fingerprint, token_hash,
	hostname, os, arch, version, last_seen_at, revoked_at, created_at, updated_at,
	(SELECT COUNT(*) FROM agent_repo_grants g WHERE g.agent_id = agents.id)`

const grantColumns = `id, agent_id, repo_id, permission, created_at`

// CreateAgent registers an agent and mints a high-entropy drey_ag_ token. Only
// the SHA-256 hash, 12-character prefix and 16-character fingerprint are stored;
// the plaintext is returned exactly once and cannot be recovered.
func (s *Store) CreateAgent(ctx context.Context, params CreateAgentParams) (*Agent, string, error) {
	name, err := validateName("agent", params.Name)
	if err != nil {
		return nil, "", err
	}
	generated, err := generatePrefixedToken(agentTokenScheme)
	if err != nil {
		return nil, "", err
	}
	id, err := newID()
	if err != nil {
		return nil, "", err
	}
	now := formatAgentTime(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO agents (`+agentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?)`,
		id, name, generated.prefix, generated.fingerprint, generated.hash,
		strings.TrimSpace(params.Hostname), strings.TrimSpace(params.OS),
		strings.TrimSpace(params.Arch), strings.TrimSpace(params.Version), now, now,
	); err != nil {
		return nil, "", fmt.Errorf("store: create agent %q: %w", name, classifyError(err))
	}
	agent, err := s.GetAgentByID(ctx, id)
	if err != nil {
		return nil, "", err
	}
	return agent, generated.plaintext, nil
}

// GetAgentByID loads an agent by id.
func (s *Store) GetAgentByID(ctx context.Context, id string) (*Agent, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+agentSelectColumns+` FROM agents WHERE id = ?`, strings.TrimSpace(id))
	return scanAgent(row, strings.TrimSpace(id))
}

// GetAgentByName loads an agent by its unique name.
func (s *Store) GetAgentByName(ctx context.Context, name string) (*Agent, error) {
	trimmed := strings.TrimSpace(name)
	row := s.db.QueryRowContext(ctx, `SELECT `+agentSelectColumns+` FROM agents WHERE name = ?`, trimmed)
	return scanAgent(row, trimmed)
}

// ListAgents returns every agent ordered by name. Token hashes are populated for
// internal use but never serialised; callers build masked response DTOs.
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+agentSelectColumns+` FROM agents ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("store: list agents: %w", err)
	}
	defer rows.Close()

	agents := make([]Agent, 0, 8)
	for rows.Next() {
		agent, err := scanAgent(rows, "")
		if err != nil {
			return nil, err
		}
		agents = append(agents, *agent)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list agents: %w", err)
	}
	return agents, nil
}

// VerifyAgentToken resolves a plaintext drey_ag_ token to its agent using a
// constant-time comparison of the SHA-256 hash. Revoked agents return
// ErrTokenRevoked and unknown tokens return ErrTokenInvalid.
func (s *Store) VerifyAgentToken(ctx context.Context, plaintext string) (*Agent, error) {
	sum := sha256.Sum256([]byte(plaintext))
	computed := hex.EncodeToString(sum[:])

	row := s.db.QueryRowContext(ctx, `SELECT `+agentSelectColumns+` FROM agents WHERE token_hash = ?`, computed)
	agent, err := scanAgent(row, "")
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// Burn the same comparison an existing agent would cost so the miss
			// path is not measurably faster.
			subtle.ConstantTimeCompare([]byte(dummyTokenHash), []byte(computed))
			return nil, ErrTokenInvalid
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(agent.TokenHash), []byte(computed)) != 1 {
		return nil, ErrTokenInvalid
	}
	if agent.Revoked() {
		return nil, fmt.Errorf("store: agent %q: %w", agent.ID, ErrTokenRevoked)
	}
	return agent, nil
}

// RevokeAgent marks an agent token as revoked. Revoking an already revoked
// agent is a no-op, so the operation is safe to retry.
func (s *Store) RevokeAgent(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		agent, err := scanAgent(tx.QueryRowContext(ctx,
			`SELECT `+agentSelectColumns+` FROM agents WHERE id = ?`, id), id)
		if err != nil {
			return err
		}
		if agent.Revoked() {
			return nil
		}
		now := formatAgentTime(s.now())
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET revoked_at = ?, updated_at = ? WHERE id = ?`,
			now, now, id); err != nil {
			return fmt.Errorf("store: revoke agent %q: %w", id, classifyError(err))
		}
		return nil
	})
}

// AgentBoundSource is one source referenced by a source-bound backup that is
// bound to an agent. PathCount is len(Source.Paths); Paths carries the raw
// source paths so the API can perform a best-effort missing-path check.
type AgentBoundSource struct {
	ID        string
	Name      string
	PathCount int
	Paths     []string
}

// AgentBoundBackup is one backup bound to an agent.
type AgentBoundBackup struct {
	ID         string
	Name       string
	LastStatus string
}

// GetAgentBoundResources returns the sources and backups bound to an agent,
// ordered by name. Sources are those referenced by the agent's backups via
// backups.source_id; both lists are empty when nothing is bound.
func (s *Store) GetAgentBoundResources(ctx context.Context, agentID string) ([]AgentBoundSource, []AgentBoundBackup, error) {
	agentID = strings.TrimSpace(agentID)
	backupRows, err := s.db.QueryContext(ctx, `SELECT id, name, last_run_status
		FROM backups WHERE agent_id = ? ORDER BY name, id`, agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("store: list agent bound backups: %w", classifyError(err))
	}
	backups := make([]AgentBoundBackup, 0, 8)
	for backupRows.Next() {
		var backup AgentBoundBackup
		if err := backupRows.Scan(&backup.ID, &backup.Name, &backup.LastStatus); err != nil {
			_ = backupRows.Close()
			return nil, nil, fmt.Errorf("store: scan agent bound backup: %w", err)
		}
		backups = append(backups, backup)
	}
	if err := backupRows.Err(); err != nil {
		_ = backupRows.Close()
		return nil, nil, fmt.Errorf("store: iterate agent bound backups: %w", err)
	}
	if err := backupRows.Close(); err != nil {
		return nil, nil, fmt.Errorf("store: close agent bound backups: %w", err)
	}

	sourceRows, err := s.db.QueryContext(ctx, `SELECT DISTINCT s.id, s.name, s.paths_json
		FROM sources s
		JOIN backups b ON b.source_id = s.id
		WHERE b.agent_id = ?
		ORDER BY s.name, s.id`, agentID)
	if err != nil {
		return nil, nil, fmt.Errorf("store: list agent bound sources: %w", classifyError(err))
	}
	sources := make([]AgentBoundSource, 0, 8)
	for sourceRows.Next() {
		var (
			source    AgentBoundSource
			pathsJSON string
		)
		if err := sourceRows.Scan(&source.ID, &source.Name, &pathsJSON); err != nil {
			_ = sourceRows.Close()
			return nil, nil, fmt.Errorf("store: scan agent bound source: %w", err)
		}
		paths, err := parseStringList("source paths", pathsJSON)
		if err != nil {
			_ = sourceRows.Close()
			return nil, nil, err
		}
		source.PathCount = len(paths)
		source.Paths = paths
		sources = append(sources, source)
	}
	if err := sourceRows.Err(); err != nil {
		_ = sourceRows.Close()
		return nil, nil, fmt.Errorf("store: iterate agent bound sources: %w", err)
	}
	if err := sourceRows.Close(); err != nil {
		return nil, nil, fmt.Errorf("store: close agent bound sources: %w", err)
	}
	return sources, backups, nil
}

// DeleteAgent removes an unbound agent; its repository grants cascade. The
// binding check and the delete run in one immediate transaction so a concurrent
// backup/source binding can never race past the check. Any Source or Backup
// reference returns ErrConflict listing the referencing names.
func (s *Store) DeleteAgent(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var agentName string
		err := tx.QueryRowContext(ctx, `SELECT name FROM agents WHERE id = ?`, id).Scan(&agentName)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: agent %q: %w", id, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("store: load agent %q: %w", id, classifyError(err))
		}
		backupNames, err := referencingBackupNames(ctx, tx,
			`SELECT name FROM backups WHERE agent_id = ? ORDER BY name, id`, id)
		if err != nil {
			return fmt.Errorf("store: check agent backup references %q: %w", id, err)
		}
		sourceNames, err := referencingBackupNames(ctx, tx,
			`SELECT DISTINCT s.name FROM sources s
			 JOIN backups b ON b.source_id = s.id
			 WHERE b.agent_id = ? ORDER BY s.name`, id)
		if err != nil {
			return fmt.Errorf("store: check agent source references %q: %w", id, err)
		}
		if len(backupNames) > 0 || len(sourceNames) > 0 {
			parts := make([]string, 0, 2)
			if len(sourceNames) > 0 {
				parts = append(parts, "sources: "+strings.Join(sourceNames, ", "))
			}
			if len(backupNames) > 0 {
				parts = append(parts, "backups: "+strings.Join(backupNames, ", "))
			}
			return fmt.Errorf("%w: agent %q is still bound to %s",
				ErrConflict, agentName, strings.Join(parts, "; "))
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("store: delete agent %q: %w", id, classifyError(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: delete agent %q: %w", id, err)
		}
		if affected == 0 {
			return fmt.Errorf("store: agent %q: %w", id, ErrNotFound)
		}
		return nil
	})
}

// UpdateAgentMetadata persists the host metadata reported in an Agent hello
// frame and refreshes its last-seen timestamp.
func (s *Store) UpdateAgentMetadata(ctx context.Context, id, hostname, osName, arch, version string) error {
	id = strings.TrimSpace(id)
	now := formatAgentTime(s.now())
	result, err := s.db.ExecContext(ctx,
		`UPDATE agents SET hostname = ?, os = ?, arch = ?, version = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(hostname), strings.TrimSpace(osName), strings.TrimSpace(arch), strings.TrimSpace(version),
		now, now, id)
	if err != nil {
		return fmt.Errorf("store: update agent metadata %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: update agent metadata %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: agent %q: %w", id, ErrNotFound)
	}
	return nil
}

// TouchAgentSeen updates an agent's last-seen timestamp.
func (s *Store) TouchAgentSeen(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	now := formatAgentTime(s.now())
	result, err := s.db.ExecContext(ctx,
		`UPDATE agents SET last_seen_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	if err != nil {
		return fmt.Errorf("store: touch agent %q: %w", id, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: touch agent %q: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: agent %q: %w", id, ErrNotFound)
	}
	return nil
}

// UpsertGrant creates or updates the grant for an agent/repository pair.
// Permission defaults to append_only when empty.
func (s *Store) UpsertGrant(ctx context.Context, params UpsertGrantParams) (*AgentRepoGrant, error) {
	agentID, err := validateText("grant agent id", params.AgentID)
	if err != nil {
		return nil, err
	}
	repoID, err := validateText("grant repository id", params.RepoID)
	if err != nil {
		return nil, err
	}
	permission := params.Permission
	if permission == "" {
		permission = GrantPermissionAppendOnly
	}
	if permission != GrantPermissionAppendOnly {
		return nil, fmt.Errorf("%w: grant permission %q must be append_only",
			ErrInvalid, string(permission))
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := formatAgentTime(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO agent_repo_grants (`+grantColumns+`)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(agent_id, repo_id) DO UPDATE SET permission = excluded.permission`,
		id, agentID, repoID, string(permission), now,
	); err != nil {
		return nil, fmt.Errorf("store: upsert grant for agent %q repository %q: %w",
			agentID, repoID, classifyError(err))
	}
	return s.GetGrant(ctx, agentID, repoID)
}

// GetGrant loads the grant for an agent/repository pair.
func (s *Store) GetGrant(ctx context.Context, agentID, repoID string) (*AgentRepoGrant, error) {
	agentID = strings.TrimSpace(agentID)
	repoID = strings.TrimSpace(repoID)
	row := s.db.QueryRowContext(ctx, `SELECT `+grantColumns+`
		FROM agent_repo_grants WHERE agent_id = ? AND repo_id = ?`, agentID, repoID)
	return scanGrant(row, agentID+"/"+repoID)
}

// DeleteGrant revokes the grant for an agent/repository pair.
func (s *Store) DeleteGrant(ctx context.Context, agentID, repoID string) error {
	agentID = strings.TrimSpace(agentID)
	repoID = strings.TrimSpace(repoID)
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM agent_repo_grants WHERE agent_id = ? AND repo_id = ?`, agentID, repoID)
	if err != nil {
		return fmt.Errorf("store: delete grant for agent %q repository %q: %w",
			agentID, repoID, classifyError(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete grant for agent %q repository %q: %w", agentID, repoID, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: grant for agent %q repository %q: %w", agentID, repoID, ErrNotFound)
	}
	return nil
}

// ListGrantsByAgent returns the repository grants of an agent ordered by
// repository id.
func (s *Store) ListGrantsByAgent(ctx context.Context, agentID string) ([]AgentRepoGrant, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+grantColumns+`
		FROM agent_repo_grants WHERE agent_id = ? ORDER BY repo_id`, strings.TrimSpace(agentID))
	if err != nil {
		return nil, fmt.Errorf("store: list agent grants: %w", err)
	}
	defer rows.Close()

	grants := make([]AgentRepoGrant, 0, 8)
	for rows.Next() {
		grant, err := scanGrant(rows, "")
		if err != nil {
			return nil, err
		}
		grants = append(grants, *grant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list agent grants: %w", err)
	}
	return grants, nil
}

func scanAgent(row scanner, id string) (*Agent, error) {
	var (
		agent                Agent
		lastSeen, revoked    sql.NullString
		createdAt, updatedAt string
	)
	if err := row.Scan(&agent.ID, &agent.Name, &agent.TokenPrefix,
		&agent.TokenFingerprint, &agent.TokenHash, &agent.Hostname, &agent.OS,
		&agent.Arch, &agent.Version, &lastSeen, &revoked, &createdAt, &updatedAt,
		&agent.GrantedRepoCount); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: agent %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan agent: %w", err)
	}
	var err error
	if agent.CreatedAt, err = parseAgentTime("created_at", createdAt); err != nil {
		return nil, err
	}
	if agent.UpdatedAt, err = parseAgentTime("updated_at", updatedAt); err != nil {
		return nil, err
	}
	if lastSeen.Valid && strings.TrimSpace(lastSeen.String) != "" {
		parsed, err := parseAgentTime("last_seen_at", lastSeen.String)
		if err != nil {
			return nil, err
		}
		agent.LastSeenAt = &parsed
	}
	if revoked.Valid && strings.TrimSpace(revoked.String) != "" {
		parsed, err := parseAgentTime("revoked_at", revoked.String)
		if err != nil {
			return nil, err
		}
		agent.RevokedAt = &parsed
	}
	return &agent, nil
}

func scanGrant(row scanner, id string) (*AgentRepoGrant, error) {
	var (
		grant     AgentRepoGrant
		perm      string
		createdAt string
	)
	if err := row.Scan(&grant.ID, &grant.AgentID, &grant.RepoID, &perm, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: grant %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan grant: %w", err)
	}
	grant.Permission = GrantPermission(perm)
	parsed, err := parseAgentTime("created_at", createdAt)
	if err != nil {
		return nil, err
	}
	grant.CreatedAt = parsed
	return &grant, nil
}

func formatAgentTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseAgentTime(field, raw string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, fmt.Errorf("store: stored agent %s is not a timestamp: %w", field, err)
	}
	return parsed.UTC(), nil
}
