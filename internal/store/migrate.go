package store

// migration is a single, forward-only schema step. Statements run in one
// transaction together with the PRAGMA user_version bump, so a failed migration
// leaves the database untouched.
type migration struct {
	version    int
	name       string
	statements []string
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
}
