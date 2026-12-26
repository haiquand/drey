package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
)

// migration is a single, forward-only schema step. Statements and the optional
// data hook run in one transaction together with the PRAGMA user_version bump,
// so a failed migration leaves the database untouched.
type migration struct {
	version    int
	name       string
	statements []string
	data       func(context.Context, *sql.Tx) error
	// dataWithStore is used when a migration needs the Store's secret key
	// (for example to re-seal copied credentials under a new purpose/AAD).
	dataWithStore func(context.Context, *sql.Tx, *Store) error
}

// migrations must stay append-only: the version of each entry is its position
// plus one, and PRAGMA user_version tracks how many have been applied.
var migrations = []migration{
	{
		version: 1,
		name:    "initial schema",
		statements: []string{
			// repositories are the restic repositories Drey manages. origin
			// distinguishes repositories initialised by Drey ("init") from
			// pre-existing local restic repositories that were adopted
			// ("attach"). managed_by records who owns the resource so GitOps
			// sync never deletes UI-managed rows.
			`CREATE TABLE repositories (
				id                  TEXT PRIMARY KEY,
				name                TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				type                TEXT NOT NULL CHECK (type IN ('local', 'rest')),
				location            TEXT NOT NULL CHECK (length(trim(location)) > 0),
				managed_by          TEXT NOT NULL DEFAULT 'ui' CHECK (length(trim(managed_by)) > 0),
				origin              TEXT NOT NULL CHECK (origin IN ('init', 'attach')),
				password_ciphertext BLOB NOT NULL CHECK (length(password_ciphertext) > 0),
				created_at          INTEGER NOT NULL,
				updated_at          INTEGER NOT NULL
			)`,

			// repo_tokens authenticate Agents per repository. Only the SHA-256
			// hash of a token is stored; the plaintext is shown exactly once at
			// creation/rotation time.
			`CREATE TABLE repo_tokens (
				id                TEXT PRIMARY KEY,
				repo_id           TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				name              TEXT NOT NULL CHECK (length(trim(name)) > 0),
				token_prefix      TEXT NOT NULL,
				token_fingerprint TEXT NOT NULL,
				token_hash        TEXT NOT NULL UNIQUE,
				append_only       INTEGER NOT NULL DEFAULT 0 CHECK (append_only IN (0, 1)),
				created_at        INTEGER NOT NULL,
				revoked_at        INTEGER,
				UNIQUE (repo_id, name)
			)`,
			`CREATE INDEX idx_repo_tokens_repo_id ON repo_tokens(repo_id)`,
			`CREATE INDEX idx_repo_tokens_prefix ON repo_tokens(token_prefix)`,

			// plans describe what to back up and how long to keep it. sources,
			// excludes, tags and retention are JSON documents validated by the
			// store before they are written.
			`CREATE TABLE plans (
				id         TEXT PRIMARY KEY,
				name       TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				repo_id    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				sources    TEXT NOT NULL DEFAULT '[]',
				excludes   TEXT NOT NULL DEFAULT '[]',
				tags       TEXT NOT NULL DEFAULT '[]',
				retention  TEXT NOT NULL DEFAULT '{}',
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL
			)`,
			`CREATE INDEX idx_plans_repo_id ON plans(repo_id)`,

			// runs record every backup/restore/check/forget execution. plan_id is
			// NULL for ad-hoc runs that target a repository directly. A run left
			// in 'running' after a crash is recovered by MarkInterruptedRuns.
			`CREATE TABLE runs (
				id           TEXT PRIMARY KEY,
				plan_id      TEXT REFERENCES plans(id) ON DELETE CASCADE,
				repo_id      TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				operation    TEXT NOT NULL CHECK (length(trim(operation)) > 0),
				status       TEXT NOT NULL CHECK (status IN ('running', 'completed', 'completed_with_warnings', 'failed', 'interrupted', 'canceled')),
				exit_code    INTEGER,
				snapshot_id  TEXT NOT NULL DEFAULT '',
				summary_json TEXT NOT NULL DEFAULT '{}',
				error_msg    TEXT NOT NULL DEFAULT '',
				started_at   INTEGER NOT NULL,
				finished_at  INTEGER
			)`,
			`CREATE INDEX idx_runs_plan_id ON runs(plan_id)`,
			`CREATE INDEX idx_runs_repo_id ON runs(repo_id)`,
			`CREATE INDEX idx_runs_status ON runs(status)`,
		},
	},
	{
		version: 2,
		name:    "preserve runs when a plan is deleted",
		statements: []string{
			// SQLite cannot alter a foreign key in place. Rebuild the runs table
			// so plan_id uses ON DELETE SET NULL: deleting a plan keeps its
			// historical runs as ad-hoc rows, while repo_id still cascades.
			`CREATE TABLE runs_v2 (
				id           TEXT PRIMARY KEY,
				plan_id      TEXT REFERENCES plans(id) ON DELETE SET NULL,
				repo_id      TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				operation    TEXT NOT NULL CHECK (length(trim(operation)) > 0),
				status       TEXT NOT NULL CHECK (status IN ('running', 'completed', 'completed_with_warnings', 'failed', 'interrupted', 'canceled')),
				exit_code    INTEGER,
				snapshot_id  TEXT NOT NULL DEFAULT '',
				summary_json TEXT NOT NULL DEFAULT '{}',
				error_msg    TEXT NOT NULL DEFAULT '',
				started_at   INTEGER NOT NULL,
				finished_at  INTEGER
			)`,
			`INSERT INTO runs_v2 (
				id, plan_id, repo_id, operation, status, exit_code, snapshot_id,
				summary_json, error_msg, started_at, finished_at
			) SELECT
				id, plan_id, repo_id, operation, status, exit_code, snapshot_id,
				summary_json, error_msg, started_at, finished_at
			FROM runs`,
			`DROP TABLE runs`,
			`ALTER TABLE runs_v2 RENAME TO runs`,
			`CREATE INDEX idx_runs_plan_id ON runs(plan_id)`,
			`CREATE INDEX idx_runs_repo_id ON runs(repo_id)`,
			`CREATE INDEX idx_runs_status ON runs(status)`,
		},
	},
	{
		version: 3,
		name:    "procedures, schedules, hooks and procedure runs",
		statements: []string{
			// procedures are reusable workflow definitions. definition_json and
			// hooks_json are validated JSON objects; managed_by follows the same
			// ownership convention as repositories.
			`CREATE TABLE procedures (
				id              TEXT PRIMARY KEY,
				name            TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				mode            TEXT NOT NULL CHECK (mode IN ('graph', 'stages')),
				definition_json TEXT NOT NULL DEFAULT '{}',
				hooks_json      TEXT NOT NULL DEFAULT '{}',
				managed_by      TEXT NOT NULL DEFAULT 'ui' CHECK (length(trim(managed_by)) > 0),
				created_at      INTEGER NOT NULL,
				updated_at      INTEGER NOT NULL
			)`,

			// schedules drive procedure runs from cron expressions. A schedule
			// belongs to exactly one procedure and cascades with it.
			`CREATE TABLE schedules (
				id             TEXT PRIMARY KEY,
				name           TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				procedure_id   TEXT NOT NULL REFERENCES procedures(id) ON DELETE CASCADE,
				cron_expr      TEXT NOT NULL CHECK (length(trim(cron_expr)) > 0),
				timezone       TEXT NOT NULL DEFAULT 'UTC' CHECK (length(trim(timezone)) > 0),
				overlap_policy TEXT NOT NULL DEFAULT 'skip' CHECK (overlap_policy IN ('skip', 'queue')),
				enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
				last_run_at    INTEGER,
				next_run_at    INTEGER,
				created_at     INTEGER NOT NULL,
				updated_at     INTEGER NOT NULL
			)`,
			`CREATE INDEX idx_schedules_procedure_id ON schedules(procedure_id)`,
			`CREATE INDEX idx_schedules_next_run_at ON schedules(next_run_at)`,

			// procedure_runs are independent of the legacy restic runs table.
			// Deleting a procedure or schedule keeps the historical run and clears
			// the corresponding association.
			`CREATE TABLE procedure_runs (
				id           TEXT PRIMARY KEY,
				procedure_id TEXT REFERENCES procedures(id) ON DELETE SET NULL,
				schedule_id  TEXT REFERENCES schedules(id) ON DELETE SET NULL,
				trigger      TEXT NOT NULL CHECK (trigger IN ('manual', 'schedule')),
				status       TEXT NOT NULL CHECK (status IN ('running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted')),
				error_msg    TEXT NOT NULL DEFAULT '',
				started_at   INTEGER NOT NULL,
				finished_at  INTEGER
			)`,
			`CREATE INDEX idx_procedure_runs_status ON procedure_runs(status)`,
			`CREATE INDEX idx_procedure_runs_procedure_id ON procedure_runs(procedure_id)`,
			`CREATE INDEX idx_procedure_runs_schedule_id ON procedure_runs(schedule_id)`,

			// procedure_step_runs are the per-step state machine of a procedure
			// run. run_id links an action step to the underlying restic run while
			// preserving the step history if that run is deleted.
			`CREATE TABLE procedure_step_runs (
				id                TEXT PRIMARY KEY,
				procedure_run_id  TEXT NOT NULL REFERENCES procedure_runs(id) ON DELETE CASCADE,
				step_id           TEXT NOT NULL CHECK (length(trim(step_id)) > 0),
				action            TEXT NOT NULL CHECK (action IN ('plan', 'backup', 'check', 'forget', 'approval')),
				status            TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'skipped', 'timed_out', 'canceled', 'interrupted')),
				attempt           INTEGER NOT NULL DEFAULT 1 CHECK (attempt > 0),
				run_id            TEXT REFERENCES runs(id) ON DELETE SET NULL,
				output_json       TEXT NOT NULL DEFAULT '{}',
				approval_deadline INTEGER,
				approved_by       TEXT NOT NULL DEFAULT '',
				error_msg         TEXT NOT NULL DEFAULT '',
				started_at        INTEGER,
				finished_at       INTEGER,
				UNIQUE (procedure_run_id, step_id)
			)`,
			`CREATE INDEX idx_procedure_step_runs_status ON procedure_step_runs(status)`,
			`CREATE INDEX idx_procedure_step_runs_run_id ON procedure_step_runs(run_id)`,

			// hooks are HTTP webhooks. The optional signing secret is sealed with
			// the row id as AAD; the read model only exposes HasSecret.
			`CREATE TABLE hooks (
				id                TEXT PRIMARY KEY,
				name              TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				type              TEXT NOT NULL CHECK (type IN ('http')),
				config_json       TEXT NOT NULL DEFAULT '{}',
				secret_ciphertext BLOB,
				enabled           INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
				created_at        INTEGER NOT NULL,
				updated_at        INTEGER NOT NULL
			)`,
			`CREATE INDEX idx_hooks_enabled ON hooks(enabled)`,
		},
	},
	{
		version: 4,
		name:    "embed schedules in plans and procedures and add procedure run warnings",
		statements: []string{
			// Plans and procedures now own their cron trigger. The zero value is
			// an inactive schedule; enabled rows carry a 5-field cron expression.
			`ALTER TABLE plans ADD COLUMN schedule_json TEXT NOT NULL DEFAULT '{}'`,
			`ALTER TABLE procedures ADD COLUMN schedule_json TEXT NOT NULL DEFAULT '{}'`,

			// Preserve the legacy schedules rows inside their procedure. Only one
			// embedded schedule fits per procedure, so the deterministic first
			// enabled/oldest row becomes primary. Any overflow rows are copied to
			// legacy_schedules before the standalone table is dropped, so this
			// migration never silently loses schedule data.
			`UPDATE procedures SET schedule_json = (
				SELECT json_object(
					'enabled', json(CASE WHEN s.enabled = 1 THEN 'true' ELSE 'false' END),
					'cron_expr', s.cron_expr,
					'timezone', s.timezone,
					'overlap_policy', s.overlap_policy,
					'last_run_at', CASE WHEN s.last_run_at IS NULL THEN NULL
						ELSE strftime('%Y-%m-%dT%H:%M:%fZ', s.last_run_at / 1000.0, 'unixepoch') END,
					'next_run_at', CASE WHEN s.next_run_at IS NULL THEN NULL
						ELSE strftime('%Y-%m-%dT%H:%M:%fZ', s.next_run_at / 1000.0, 'unixepoch') END
				)
				FROM schedules s
				WHERE s.procedure_id = procedures.id
				ORDER BY s.enabled DESC, s.created_at, s.name
				LIMIT 1
			) WHERE EXISTS (SELECT 1 FROM schedules s WHERE s.procedure_id = procedures.id)`,

			// procedure_runs must lose its foreign key to schedules before the
			// table can be dropped. procedure_step_runs references procedure_runs,
			// so it is parked in a constraint-free copy first to avoid an implicit
			// cascading delete while the parent is rebuilt.
			`CREATE TABLE procedure_step_runs_keep AS SELECT * FROM procedure_step_runs`,
			`DROP TABLE procedure_step_runs`,

			`CREATE TABLE procedure_runs_v4 (
				id            TEXT PRIMARY KEY,
				procedure_id  TEXT REFERENCES procedures(id) ON DELETE SET NULL,
				schedule_id   TEXT,
				trigger       TEXT NOT NULL CHECK (trigger IN ('manual', 'schedule')),
				status        TEXT NOT NULL CHECK (status IN ('running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'canceled', 'interrupted')),
				error_msg     TEXT NOT NULL DEFAULT '',
				warnings_json TEXT NOT NULL DEFAULT '[]',
				started_at    INTEGER NOT NULL,
				finished_at   INTEGER
			)`,
			`INSERT INTO procedure_runs_v4 (
				id, procedure_id, schedule_id, trigger, status, error_msg, warnings_json,
				started_at, finished_at
			) SELECT
				id, procedure_id, schedule_id, trigger, status, error_msg, '[]',
				started_at, finished_at
			FROM procedure_runs`,
			`DROP TABLE procedure_runs`,
			`ALTER TABLE procedure_runs_v4 RENAME TO procedure_runs`,
			`CREATE INDEX idx_procedure_runs_status ON procedure_runs(status)`,
			`CREATE INDEX idx_procedure_runs_procedure_id ON procedure_runs(procedure_id)`,
			`CREATE INDEX idx_procedure_runs_schedule_id ON procedure_runs(schedule_id)`,

			`CREATE TABLE procedure_step_runs (
				id                TEXT PRIMARY KEY,
				procedure_run_id  TEXT NOT NULL REFERENCES procedure_runs(id) ON DELETE CASCADE,
				step_id           TEXT NOT NULL CHECK (length(trim(step_id)) > 0),
				action            TEXT NOT NULL CHECK (action IN ('plan', 'backup', 'check', 'forget', 'approval')),
				status            TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'skipped', 'timed_out', 'canceled', 'interrupted')),
				attempt           INTEGER NOT NULL DEFAULT 1 CHECK (attempt > 0),
				run_id            TEXT REFERENCES runs(id) ON DELETE SET NULL,
				output_json       TEXT NOT NULL DEFAULT '{}',
				approval_deadline INTEGER,
				approved_by       TEXT NOT NULL DEFAULT '',
				error_msg         TEXT NOT NULL DEFAULT '',
				started_at        INTEGER,
				finished_at       INTEGER,
				UNIQUE (procedure_run_id, step_id)
			)`,
			`INSERT INTO procedure_step_runs (
				id, procedure_run_id, step_id, action, status, attempt, run_id,
				output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
			) SELECT
				id, procedure_run_id, step_id, action, status, attempt, run_id,
				output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
			FROM procedure_step_runs_keep`,
			`DROP TABLE procedure_step_runs_keep`,
			`CREATE INDEX idx_procedure_step_runs_status ON procedure_step_runs(status)`,
			`CREATE INDEX idx_procedure_step_runs_run_id ON procedure_step_runs(run_id)`,

			// Extra legacy schedules cannot be represented in the single embedded
			// schedule_json object. Keep them verbatim in a recovery table instead
			// of silently discarding them when the old table is dropped.
			`CREATE TABLE legacy_schedules (
				id             TEXT PRIMARY KEY,
				name           TEXT NOT NULL,
				procedure_id   TEXT NOT NULL,
				cron_expr      TEXT NOT NULL,
				timezone       TEXT NOT NULL,
				overlap_policy TEXT NOT NULL,
				enabled        INTEGER NOT NULL,
				last_run_at    INTEGER,
				next_run_at    INTEGER,
				created_at     INTEGER NOT NULL,
				updated_at     INTEGER NOT NULL
			)`,
			`INSERT INTO legacy_schedules (
				id, name, procedure_id, cron_expr, timezone, overlap_policy, enabled,
				last_run_at, next_run_at, created_at, updated_at
			) SELECT
				s.id, s.name, s.procedure_id, s.cron_expr, s.timezone, s.overlap_policy,
				s.enabled, s.last_run_at, s.next_run_at, s.created_at, s.updated_at
			FROM schedules s
			WHERE s.id <> (
				SELECT p.id
				FROM schedules p
				WHERE p.procedure_id = s.procedure_id
				ORDER BY p.enabled DESC, p.created_at, p.name
				LIMIT 1
			)`,

			// The standalone schedules table is superseded by the embedded
			// schedule_json columns.
			`DROP TABLE schedules`,
		},
	},
	{
		version: 5,
		name:    "rename plans to backups and procedures to jobs",
		statements: []string{
			// Rename the parent tables first. SQLite rewrites foreign key
			// references in child tables when a table or column is renamed, so
			// the existing ON DELETE semantics are preserved without dropping
			// and recreating rows (which would trigger cascades).
			`ALTER TABLE plans RENAME TO backups`,
			`DROP INDEX idx_plans_repo_id`,
			`CREATE INDEX idx_backups_repo_id ON backups(repo_id)`,

			`ALTER TABLE procedures RENAME TO jobs`,

			`ALTER TABLE procedure_runs RENAME TO job_runs`,
			`ALTER TABLE job_runs RENAME COLUMN procedure_id TO job_id`,
			`DROP INDEX idx_procedure_runs_status`,
			`DROP INDEX idx_procedure_runs_procedure_id`,
			`DROP INDEX idx_procedure_runs_schedule_id`,
			`CREATE INDEX idx_job_runs_status ON job_runs(status)`,
			`CREATE INDEX idx_job_runs_job_id ON job_runs(job_id)`,
			`CREATE INDEX idx_job_runs_schedule_id ON job_runs(schedule_id)`,

			`ALTER TABLE procedure_step_runs RENAME TO job_step_runs`,
			`ALTER TABLE job_step_runs RENAME COLUMN procedure_run_id TO job_run_id`,
			`DROP INDEX idx_procedure_step_runs_status`,
			`DROP INDEX idx_procedure_step_runs_run_id`,
			`CREATE INDEX idx_job_step_runs_status ON job_step_runs(status)`,
			`CREATE INDEX idx_job_step_runs_run_id ON job_step_runs(run_id)`,

			`ALTER TABLE runs RENAME COLUMN plan_id TO backup_id`,
			`DROP INDEX idx_runs_plan_id`,
			`CREATE INDEX idx_runs_backup_id ON runs(backup_id)`,

			// Keep overflow legacy schedules intact while aligning the column
			// name with the new jobs terminology.
			`ALTER TABLE legacy_schedules RENAME COLUMN procedure_id TO job_id`,
		},
		data: migrateV5Data,
	},
	{
		version: 6,
		name:    "sources table and backup source references",
		statements: []string{
			// sources hold reusable backup source paths and excludes. Timestamps
			// are stored as ISO-8601 text, unlike the legacy millisecond columns.
			`CREATE TABLE sources (
				id            TEXT PRIMARY KEY,
				name          TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				paths_json    TEXT NOT NULL DEFAULT '[]',
				excludes_json TEXT NOT NULL DEFAULT '[]',
				managed_by    TEXT NOT NULL DEFAULT 'ui' CHECK (length(trim(managed_by)) > 0),
				created_at    TEXT NOT NULL,
				updated_at    TEXT NOT NULL
			)`,

			// Materialise one source per existing backup before rebuilding the
			// backups table. The mapping is kept until every row has been copied.
			`CREATE TABLE _v6_backup_sources (
				backup_id TEXT PRIMARY KEY,
				source_id TEXT NOT NULL
			)`,
			`INSERT INTO _v6_backup_sources (backup_id, source_id)
				SELECT id, lower(hex(randomblob(16))) FROM backups`,
			`INSERT INTO sources (id, name, paths_json, excludes_json, managed_by, created_at, updated_at)
				SELECT
					m.source_id,
					b.name,
					b.sources,
					b.excludes,
					'ui',
					strftime('%Y-%m-%dT%H:%M:%fZ', b.created_at / 1000.0, 'unixepoch'),
					strftime('%Y-%m-%dT%H:%M:%fZ', b.updated_at / 1000.0, 'unixepoch')
				FROM backups b
				JOIN _v6_backup_sources m ON m.backup_id = b.id`,

			`CREATE TABLE backups_v6 (
				id            TEXT PRIMARY KEY,
				name          TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				repo_id       TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				source_id     TEXT REFERENCES sources(id) ON DELETE RESTRICT,
				sources       TEXT NOT NULL DEFAULT '[]',
				excludes      TEXT NOT NULL DEFAULT '[]',
				tags          TEXT NOT NULL DEFAULT '[]',
				retention     TEXT NOT NULL DEFAULT '{}',
				schedule_json TEXT NOT NULL DEFAULT '{}',
				created_at    INTEGER NOT NULL,
				updated_at    INTEGER NOT NULL
			)`,
			`INSERT INTO backups_v6 (
				id, name, repo_id, source_id, sources, excludes, tags, retention,
				schedule_json, created_at, updated_at
			) SELECT
				b.id, b.name, b.repo_id, m.source_id, b.sources, b.excludes, b.tags,
				b.retention, b.schedule_json, b.created_at, b.updated_at
			FROM backups b
			LEFT JOIN _v6_backup_sources m ON m.backup_id = b.id`,

			// SQLite cannot add a foreign key column in place. Detach the tables
			// that reference backups/runs, swap in the rebuilt backups table, then
			// recreate runs and job_step_runs with their indexes and ON DELETE
			// semantics intact.
			`CREATE TABLE job_step_runs_keep AS SELECT * FROM job_step_runs`,
			`DROP TABLE job_step_runs`,
			`CREATE TABLE runs_keep AS SELECT * FROM runs`,
			`DROP TABLE runs`,
			`DROP TABLE backups`,
			`ALTER TABLE backups_v6 RENAME TO backups`,
			`CREATE INDEX idx_backups_repo_id ON backups(repo_id)`,
			`CREATE INDEX idx_backups_source_id ON backups(source_id)`,

			`CREATE TABLE runs (
				id           TEXT PRIMARY KEY,
				backup_id    TEXT REFERENCES backups(id) ON DELETE SET NULL,
				repo_id      TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				operation    TEXT NOT NULL CHECK (length(trim(operation)) > 0),
				status       TEXT NOT NULL CHECK (status IN ('running', 'completed', 'completed_with_warnings', 'failed', 'interrupted', 'canceled')),
				exit_code    INTEGER,
				snapshot_id  TEXT NOT NULL DEFAULT '',
				summary_json TEXT NOT NULL DEFAULT '{}',
				error_msg    TEXT NOT NULL DEFAULT '',
				started_at   INTEGER NOT NULL,
				finished_at  INTEGER
			)`,
			`INSERT INTO runs (
				id, backup_id, repo_id, operation, status, exit_code, snapshot_id,
				summary_json, error_msg, started_at, finished_at
			) SELECT
				id, backup_id, repo_id, operation, status, exit_code, snapshot_id,
				summary_json, error_msg, started_at, finished_at
			FROM runs_keep`,
			`DROP TABLE runs_keep`,
			`CREATE INDEX idx_runs_backup_id ON runs(backup_id)`,
			`CREATE INDEX idx_runs_repo_id ON runs(repo_id)`,
			`CREATE INDEX idx_runs_status ON runs(status)`,

			`CREATE TABLE job_step_runs (
				id                TEXT PRIMARY KEY,
				job_run_id        TEXT NOT NULL REFERENCES job_runs(id) ON DELETE CASCADE,
				step_id           TEXT NOT NULL CHECK (length(trim(step_id)) > 0),
				action            TEXT NOT NULL CHECK (action IN ('plan', 'backup', 'check', 'forget', 'approval')),
				status            TEXT NOT NULL CHECK (status IN ('pending', 'running', 'waiting_approval', 'completed', 'completed_with_warnings', 'failed', 'skipped', 'timed_out', 'canceled', 'interrupted')),
				attempt           INTEGER NOT NULL DEFAULT 1 CHECK (attempt > 0),
				run_id            TEXT REFERENCES runs(id) ON DELETE SET NULL,
				output_json       TEXT NOT NULL DEFAULT '{}',
				approval_deadline INTEGER,
				approved_by       TEXT NOT NULL DEFAULT '',
				error_msg         TEXT NOT NULL DEFAULT '',
				started_at        INTEGER,
				finished_at       INTEGER,
				UNIQUE (job_run_id, step_id)
			)`,
			`INSERT INTO job_step_runs (
				id, job_run_id, step_id, action, status, attempt, run_id,
				output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
			) SELECT
				id, job_run_id, step_id, action, status, attempt, run_id,
				output_json, approval_deadline, approved_by, error_msg, started_at, finished_at
			FROM job_step_runs_keep`,
			`DROP TABLE job_step_runs_keep`,
			`CREATE INDEX idx_job_step_runs_status ON job_step_runs(status)`,
			`CREATE INDEX idx_job_step_runs_run_id ON job_step_runs(run_id)`,

			`DROP TABLE _v6_backup_sources`,
		},
	},
	{
		version: 7,
		name:    "agents, repository grants and agent attribution on backups and runs",
		statements: []string{
			`CREATE TABLE IF NOT EXISTS agents (
				id                TEXT PRIMARY KEY,
				name              TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				token_prefix      TEXT NOT NULL,
				token_fingerprint TEXT NOT NULL,
				token_hash        TEXT NOT NULL UNIQUE,
				hostname          TEXT NOT NULL DEFAULT '',
				os                TEXT NOT NULL DEFAULT '',
				arch              TEXT NOT NULL DEFAULT '',
				version           TEXT NOT NULL DEFAULT '',
				last_seen_at      TEXT,
				revoked_at        TEXT,
				created_at        TEXT NOT NULL,
				updated_at        TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS agent_repo_grants (
				id         TEXT PRIMARY KEY,
				agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
				repo_id    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				permission TEXT NOT NULL CHECK (permission IN ('append_only', 'full')),
				created_at TEXT NOT NULL,
				UNIQUE (agent_id, repo_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_agent_repo_grants_agent_id ON agent_repo_grants(agent_id)`,
			`CREATE INDEX IF NOT EXISTS idx_agent_repo_grants_repo_id ON agent_repo_grants(repo_id)`,
		},
		data: migrateV7Data,
	},
	{
		version: 8,
		name:    "git syncs, audit logs and managed_by on backups and hooks",
		statements: []string{
			`CREATE TABLE IF NOT EXISTS git_syncs (
				id                    TEXT PRIMARY KEY,
				name                  TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				repo_url              TEXT NOT NULL CHECK (length(trim(repo_url)) > 0),
				branch                TEXT NOT NULL DEFAULT 'main' CHECK (length(trim(branch)) > 0),
				scan_paths_json       TEXT NOT NULL DEFAULT '["."]',
				auth_type             TEXT NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'token')),
				auth_secret_sealed    BLOB,
				webhook_secret_sealed BLOB,
				poll_interval_sec     INTEGER NOT NULL DEFAULT 0,
				auto_apply            INTEGER NOT NULL DEFAULT 0 CHECK (auto_apply IN (0, 1)),
				auto_apply_deletes    INTEGER NOT NULL DEFAULT 0 CHECK (auto_apply_deletes IN (0, 1)),
				enabled               INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
				last_commit_sha       TEXT NOT NULL DEFAULT '',
				last_status           TEXT NOT NULL DEFAULT 'idle',
				last_error            TEXT NOT NULL DEFAULT '',
				last_plan_json        TEXT NOT NULL DEFAULT '',
				last_synced_at        TEXT,
				created_at            TEXT NOT NULL,
				updated_at            TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS audit_logs (
				id            TEXT PRIMARY KEY,
				actor         TEXT NOT NULL CHECK (length(trim(actor)) > 0),
				action        TEXT NOT NULL CHECK (length(trim(action)) > 0),
				resource_type TEXT NOT NULL CHECK (length(trim(resource_type)) > 0),
				resource_id   TEXT NOT NULL DEFAULT '',
				resource_name TEXT NOT NULL DEFAULT '',
				trigger       TEXT NOT NULL DEFAULT 'manual',
				status        TEXT NOT NULL CHECK (status IN ('succeeded', 'pending_approval', 'failed', 'noop')),
				detail_json   TEXT NOT NULL DEFAULT '{}',
				error_msg     TEXT NOT NULL DEFAULT '',
				duration_ms   INTEGER NOT NULL DEFAULT 0,
				created_at    TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC)`,
			`CREATE INDEX IF NOT EXISTS idx_audit_logs_resource ON audit_logs(resource_type, resource_id, created_at DESC)`,
		},
		data: migrateV8Data,
	},
	{
		version: 9,
		name:    "owner auth, app settings and run logs",
		statements: []string{
			// Drey has exactly one owner account. The CHECK constraint enforces
			// the single-row (id = 1) invariant in SQLite itself.
			`CREATE TABLE IF NOT EXISTS owner_account (
				id            INTEGER PRIMARY KEY CHECK (id = 1),
				username      TEXT NOT NULL CHECK (length(trim(username)) > 0),
				password_hash TEXT NOT NULL CHECK (length(trim(password_hash)) > 0),
				created_at    TEXT NOT NULL,
				updated_at    TEXT NOT NULL
			)`,

			// Owner sessions store only the SHA-256 hash of the bearer/cookie
			// token. The plaintext is returned once at setup/login.
			`CREATE TABLE IF NOT EXISTS owner_sessions (
				id         TEXT PRIMARY KEY,
				token_hash TEXT NOT NULL UNIQUE,
				expires_at TEXT NOT NULL,
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_owner_sessions_expires_at ON owner_sessions(expires_at)`,

			`CREATE TABLE IF NOT EXISTS app_settings (
				key        TEXT PRIMARY KEY CHECK (length(trim(key)) > 0),
				value      TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,

			// run_logs keep the complete restic --json process output per run.
			// Deleting a run cascades its log row.
			`CREATE TABLE IF NOT EXISTS run_logs (
				run_id     TEXT PRIMARY KEY REFERENCES runs(id) ON DELETE CASCADE,
				content    TEXT NOT NULL,
				size_bytes INTEGER NOT NULL,
				created_at TEXT NOT NULL
			)`,
		},
	},
	{
		version: 10,
		name:    "owner API tokens",
		statements: []string{
			// Owner API tokens (drey_pat_) are personal access tokens for
			// automation. Only the SHA-256 hash is stored; the plaintext is
			// returned exactly once when the token is created.
			`CREATE TABLE IF NOT EXISTS owner_api_tokens (
				id                TEXT PRIMARY KEY,
				name              TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				token_prefix      TEXT NOT NULL,
				token_fingerprint TEXT NOT NULL,
				token_hash        TEXT NOT NULL UNIQUE,
				last_used_at      TEXT,
				revoked_at        TEXT,
				created_at        TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_owner_api_tokens_prefix ON owner_api_tokens(token_prefix)`,
		},
	},
	{
		version: 11,
		name:    "backup run summary, git providers and provider binding",
		statements: []string{
			`CREATE TABLE IF NOT EXISTS git_providers (
				id                   TEXT PRIMARY KEY,
				name                 TEXT NOT NULL UNIQUE CHECK (length(trim(name)) > 0),
				provider_type        TEXT NOT NULL DEFAULT 'generic' CHECK (provider_type IN ('github', 'gitea', 'forgejo', 'gitlab', 'generic')),
				base_url             TEXT NOT NULL DEFAULT '',
				auth_type            TEXT NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'token')),
				auth_secret_sealed   BLOB,
				created_at           TEXT NOT NULL,
				updated_at           TEXT NOT NULL
			)`,
		},
		dataWithStore: migrateV11DataWithStore,
	},
	{
		version: 12,
		name:    "repository REST auth and passive health cache",
		data:    migrateV12Data,
	},
	{
		version: 13,
		name:    "preferences, PAT expiry, git sync flags and job run numbers",
		data:    migrateV13Data,
	},
	{
		version: 14,
		name:    "lock agent repository grants to append_only",
		statements: []string{
			// Normalize any legacy full grants to append_only and tighten the
			// CHECK constraint so the database itself rejects re-introducing
			// full access. Rebuilding the table is lossless and idempotent.
			`DROP TABLE IF EXISTS agent_repo_grants_v14`,
			`CREATE TABLE agent_repo_grants_v14 (
				id         TEXT PRIMARY KEY,
				agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
				repo_id    TEXT NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
				permission TEXT NOT NULL CHECK (permission = 'append_only'),
				created_at TEXT NOT NULL,
				UNIQUE (agent_id, repo_id)
			)`,
			`INSERT INTO agent_repo_grants_v14 (id, agent_id, repo_id, permission, created_at)
			 SELECT id, agent_id, repo_id, 'append_only', created_at FROM agent_repo_grants`,
			`DROP TABLE agent_repo_grants`,
			`ALTER TABLE agent_repo_grants_v14 RENAME TO agent_repo_grants`,
			`CREATE INDEX IF NOT EXISTS idx_agent_repo_grants_agent_id ON agent_repo_grants(agent_id)`,
			`CREATE INDEX IF NOT EXISTS idx_agent_repo_grants_repo_id ON agent_repo_grants(repo_id)`,
		},
	},
	{
		version: 15,
		name:    "snapshot source_name on runs",
		data:    migrateV15Data,
	},
	{
		version: 16,
		name:    "add agent_id to sources",
		data:    migrateV16Data,
	},
	{
		version: 17,
		name:    "add restic backup options and exclusions",
		data:    migrateV17Data,
	},
	{
		version: 18,
		name:    "allow copy action in job_step_runs",
		data:    migrateV18Data,
	},
}

// migrateV8Data adds managed_by to the backups and hooks tables. SQLite has no
// ADD COLUMN IF NOT EXISTS, so the hook checks PRAGMA table_info first; combined
// with CREATE TABLE IF NOT EXISTS in the statements above this makes the v8
// upgrade safe to re-run.
func migrateV8Data(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []string{"backups", "hooks"} {
		if err := addColumnIfMissing(ctx, tx, table, "managed_by",
			`ALTER TABLE `+table+` ADD COLUMN managed_by TEXT NOT NULL DEFAULT 'ui' CHECK (length(trim(managed_by)) > 0)`); err != nil {
			return err
		}
	}
	return nil
}

// migrateV7Data adds the nullable agent_id columns to the legacy tables and
// creates their indexes. SQLite has no ADD COLUMN IF NOT EXISTS, so the hook
// checks PRAGMA table_info first; combined with CREATE TABLE IF NOT EXISTS in
// the statements above this makes the v7 upgrade safe to re-run.
func migrateV7Data(ctx context.Context, tx *sql.Tx) error {
	if err := addColumnIfMissing(ctx, tx, "backups", "agent_id",
		`ALTER TABLE backups ADD COLUMN agent_id TEXT REFERENCES agents(id) ON DELETE RESTRICT`); err != nil {
		return err
	}
	if err := addColumnIfMissing(ctx, tx, "runs", "agent_id",
		`ALTER TABLE runs ADD COLUMN agent_id TEXT`); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_backups_agent_id ON backups(agent_id)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_agent_id ON runs(agent_id)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create agent attribution index: %w", err)
		}
	}
	return nil
}

func addColumnIfMissing(ctx context.Context, tx *sql.Tx, table, column, alter string) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return fmt.Errorf("read columns of %s: %w", table, err)
	}
	found := false
	for rows.Next() {
		var (
			cid        int
			name       string
			ctype      string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &defaultV, &primaryKey); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan columns of %s: %w", table, err)
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate columns of %s: %w", table, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close columns of %s: %w", table, err)
	}
	if found {
		return nil
	}
	if _, err := tx.ExecContext(ctx, alter); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// legacyProcedureNamePlaceholder matches the v4 hook placeholder, including
// whitespace variants, so migrated body templates keep interpolating after the
// rename to {{job_name}}.
var legacyProcedureNamePlaceholder = regexp.MustCompile(`\{\{\s*procedure_name\s*\}\}`)

// migrateV5Data rewrites JSON documents that reference the old terminology:
// job step params plan_id -> backup_id, and hook body_template placeholders
// {{procedure_name}} -> {{job_name}}.
func migrateV5Data(ctx context.Context, tx *sql.Tx) error {
	if err := rewriteV5JobDefinitions(ctx, tx); err != nil {
		return err
	}
	return rewriteV5HookConfigs(ctx, tx)
}

func rewriteV5JobDefinitions(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, definition_json FROM jobs`)
	if err != nil {
		return fmt.Errorf("read job definitions: %w", err)
	}
	type jobUpdate struct {
		id         string
		definition string
	}
	var updates []jobUpdate
	for rows.Next() {
		var (
			id         string
			definition string
		)
		if err := rows.Scan(&id, &definition); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan job definition: %w", err)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(definition), &document); err != nil {
			_ = rows.Close()
			return fmt.Errorf("decode job %q definition: %w", id, err)
		}
		if !rewriteJobStepParams(document) {
			continue
		}
		encoded, err := json.Marshal(document)
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("encode job %q definition: %w", id, err)
		}
		updates = append(updates, jobUpdate{id: id, definition: string(encoded)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate job definitions: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close job definitions: %w", err)
	}
	for _, update := range updates {
		if _, err := tx.ExecContext(ctx,
			`UPDATE jobs SET definition_json = ? WHERE id = ?`,
			update.definition, update.id); err != nil {
			return fmt.Errorf("update job %q definition: %w", update.id, err)
		}
	}
	return nil
}

// rewriteJobStepParams walks graph and stages definitions and moves every
// step param plan_id to backup_id. When backup_id already exists it wins and
// the stale plan_id key is simply removed. It reports whether anything changed.
func rewriteJobStepParams(document map[string]any) bool {
	changed := false
	rewriteSteps := func(raw any) {
		steps, ok := raw.([]any)
		if !ok {
			return
		}
		for _, item := range steps {
			step, ok := item.(map[string]any)
			if !ok {
				continue
			}
			params, ok := step["params"].(map[string]any)
			if !ok {
				continue
			}
			value, exists := params["plan_id"]
			if !exists {
				continue
			}
			if _, alreadyRenamed := params["backup_id"]; !alreadyRenamed {
				params["backup_id"] = value
			}
			delete(params, "plan_id")
			changed = true
		}
	}

	rewriteSteps(document["steps"])
	if stages, ok := document["stages"].([]any); ok {
		for _, stage := range stages {
			switch typed := stage.(type) {
			case []any:
				rewriteSteps(typed)
			case map[string]any:
				rewriteSteps(typed["steps"])
			}
		}
	}
	return changed
}

func rewriteV5HookConfigs(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, config_json FROM hooks`)
	if err != nil {
		return fmt.Errorf("read hook configs: %w", err)
	}
	type hookUpdate struct {
		id     string
		config string
	}
	var updates []hookUpdate
	for rows.Next() {
		var (
			id     string
			config string
		)
		if err := rows.Scan(&id, &config); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan hook config: %w", err)
		}
		var document map[string]any
		if err := json.Unmarshal([]byte(config), &document); err != nil {
			_ = rows.Close()
			return fmt.Errorf("decode hook %q config: %w", id, err)
		}
		template, ok := document["body_template"].(string)
		if !ok {
			continue
		}
		rewritten := legacyProcedureNamePlaceholder.ReplaceAllString(template, "{{job_name}}")
		if rewritten == template {
			continue
		}
		document["body_template"] = rewritten
		encoded, err := json.Marshal(document)
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("encode hook %q config: %w", id, err)
		}
		updates = append(updates, hookUpdate{id: id, config: string(encoded)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate hook configs: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close hook configs: %w", err)
	}
	for _, update := range updates {
		if _, err := tx.ExecContext(ctx,
			`UPDATE hooks SET config_json = ? WHERE id = ?`,
			update.config, update.id); err != nil {
			return fmt.Errorf("update hook %q config: %w", update.id, err)
		}
	}
	return nil
}
