# Drey

Drey is a self-hosted control plane for **Homelab and multi-machine [restic](https://restic.net/) backup and GitOps orchestration**. It gives you a single Web UI and API to manage restic repositories, backup sources, schedules, retention, jobs, and remote backup agents, while keeping repository credentials encrypted at rest and declarative configuration reproducible from Git.

## Architecture

- **`drey-server` (`cmd/server`)**: Central control plane with the embedded Web UI, authenticated API, GitOps Sync (including SOPS + age decryption), DAG job orchestration, scheduling, Agent WebSocket hub, notifications/hooks, and an append-only restic REST backend mounted at `/rest/` and `/rest/{repo}/...`.
- **`drey-agent` (`cmd/agent`)**: Lightweight daemon for remote machines. It connects outbound to `drey-server` over WebSocket, receives backup dispatches, and runs local `restic` with run-scoped access to granted repositories.
- **`cmd/desktop`**: Wails v3 + SvelteKit desktop shell kept in the repository for local/desktop development; the `v0.1.0` self-hosted deployment target is the headless `drey-server` + `drey-agent` pair.

## Quick Start with Docker Compose

The repository ships an out-of-the-box [`docker-compose.yml`](./docker-compose.yml) for `ghcr.io/haiquand/drey-server:latest`.

1. Start the server (no pre-generated key required for a fresh install):

   ```sh
   docker compose up -d
   ```

   On first boot against a brand-new database, Drey automatically generates a 32-byte encryption key at `/data/encryption.key` (`0600`). For production deployments, supply an explicit key via `DREY_ENCRYPTION_KEY_FILE` (recommended, separate secret mount) or `DREY_ENCRYPTION_KEY` (e.g. `openssl rand -hex 32`), and optionally set a first-run bootstrap gate (minimum 16 characters):

   ```sh
   export DREY_SETUP_TOKEN="$(openssl rand -hex 24)"
   ```

   The server listens on port `8000` and persists its SQLite database (`/data/data/drey.db`), encryption key (`/data/encryption.key`, when auto-generated), managed local restic repositories (`/data/restic-repos`), and GitOps working tree state (`/data/gitops`) in the `drey-data` volume mounted at `/data`. The restic cache remains inside the container filesystem (`/root/.cache/restic`) and is not part of the volume. By default the server image starts the source directory picker at `/sources` (`DREY_DEFAULT_SOURCE_DIR=/sources`), where you can mount host backup directories read-only.

2. Open `http://<host>:8000`.

   - On first boot Drey redirects to `/setup`. Create the single owner account; if `DREY_SETUP_TOKEN` is set, enter the same token in the setup form.
   - After setup, sign in at `/login`. The setup endpoint is permanently closed once the owner exists.

3. Upgrades and operations:

   ```sh
   docker compose pull
   docker compose up -d
   docker compose logs -f server
   ```

   The server image includes its own `HEALTHCHECK` using `drey-server healthcheck`, and prints its build version via `drey-server --version` (without requiring `DREY_ENCRYPTION_KEY` or other config). Neither image installs the `curl` or `wget` packages (`curl` is installed temporarily during the build and removed with `apk del`); `alpine:3.21` ships BusyBox, whose built-in `wget` applet may still appear in `PATH`, but `HEALTHCHECK` does not depend on `curl` or `wget`. Both images contain only the Drey binary, pinned `restic` (verified by SHA-256), `tzdata`, and `ca-certificates` — `sops`, `age`, and `git` are **not** installed. SOPS+age decryption runs in-process in pure Go via the official `github.com/getsops/sops/v3` SDK, and GitOps HTTPS/PAT pulls run in-process via `go-git/v5`.

## Configuration Reference

### `drey-server` environment variables

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `DREY_ENCRYPTION_KEY` | auto-generated on fresh DB | Optional 32-byte encryption key used for AES-256-GCM sealing of repository passwords, tokens, and other secrets. Accepts 64 hex characters, a base64 encoding of 32 bytes, or 32 raw bytes. Generate with `openssl rand -hex 32`. Mutually exclusive with `DREY_ENCRYPTION_KEY_FILE`. Invalid values (such as `CHANGE_ME`) fail fast without fallback. |
| `DREY_ENCRYPTION_KEY_FILE` | — | Path to a file containing the encryption key material (for example a Docker/Kubernetes secret or systemd `LoadCredential` mount; recommended in production to separate the key from `<DREY_DATA_DIR>`). Mutually exclusive with `DREY_ENCRYPTION_KEY`. |
| `DREY_LISTEN_ADDR` | `:8000` | HTTP listen address. Precedence: `--listen-addr` > `DREY_LISTEN_ADDR` > `:8000`. |
| `DREY_DATA_DIR` | `/var/lib/drey` | Root directory for Drey-owned state (`data/drey.db`, `restic-repos/`, `gitops/`). The server image sets `/data`. Self-backups overlapping this directory are rejected for local sources. |
| `DREY_DB_PATH` | `<DREY_DATA_DIR>/data/drey.db` | Optional explicit SQLite database filesystem path. Absolute paths are kept as-is; relative paths are resolved under `DREY_DATA_DIR`. `:memory:` and `file:` URIs are rejected. |
| `DREY_LOG_LEVEL` | `info` | `error`, `warn`, `info`, `debug`, or `trace` (alias `verb`, mapped to `slog.LevelDebug - 4`). Default `info` logs only key business and lifecycle events (no normal `2xx`/`3xx` HTTP or `/healthz` spam). `debug` adds routine HTTP requests (`/api/v1/*`, `/hooks/*`, `/rest/*`, doc routes), sanitized `exec.start`/`exec.done` metadata for `restic`, and structured `git.clone`/`git.fetch`/`git.reset` and `sops.decrypt` events. `trace` (`verb`) adds `/healthz`, static/SPA assets, WSS ping/pong heartbeats, and SSE broadcast details. |
| `DREY_LOG_FORMAT` | `text` | Log output format: `text` (`slog.NewTextHandler`, default) or `json` (`slog.NewJSONHandler`). |
| `TZ` | Host/container local timezone | Default timezone for schedules and UI display. The image ships `tzdata`; the compose example sets `Asia/Shanghai`. |
| `DREY_SETUP_TOKEN` | empty (disabled) | Optional first-run setup gate. Must be at least 16 characters. While the owner does not exist, non-public API routes require this token; the value is never logged. |
| `DREY_MAX_CONCURRENT_BACKUPS` | UI setting, default `4` | Optional integer `1`–`16`. When set, it overrides and locks the System → Max concurrent backups setting. |
| `DREY_BROWSE_ROOTS` | `/` | Comma-separated (or platform-list separated) absolute paths that `GET /api/v1/fs/tree` and the local source directory picker may browse (symlinks cannot escape these roots). Restrict this in production. |
| `DREY_DEFAULT_SOURCE_DIR` | `/` (Docker: `/sources`) | Optional default starting directory for `GET /api/v1/fs/tree` and the source directory picker (exposed in `GET /api/v1/state` as `default_source_dir`). Defaults to `/` on bare metal and `/sources` in `Dockerfile.server` / `docker-compose.yml`. When `DREY_BROWSE_ROOTS` is unset, browsing starts here if readable (with parent `..` and root `/` shortcuts); when `DREY_BROWSE_ROOTS` is set, the allowlist remains the strict boundary and falls back to the first allowed root if this path is outside or unavailable. |
| `DREY_RESTORE_UID` | — (unset) | Optional positive integer UID applied recursively to the restore target after a successful restore. Must be set together with `DREY_RESTORE_GID` (setting only one, `0`, negative, or non-numeric values fails startup). When both are unset, `restic restore` ownership is preserved. Symlinks are skipped (keeping restic's original owner), failed or canceled restores are not chowned, and partial chown errors promote the run to `completed_with_warnings`. |
| `DREY_RESTORE_GID` | — (unset) | Optional positive integer GID paired with `DREY_RESTORE_UID`. See `DREY_RESTORE_UID` for validation and symlink/error behavior. |
| `DREY_GITOPS_ONLY` | `false` | Set to `true` to enable strict GitOps-only mode (exposed in `GET /api/v1/state` as `gitops_only`). Rejects direct UI/API writes to `repositories`, `sources`, `backups`, and declarative `POST /api/v1/yaml/apply` bundles with `403 Forbidden` (`gitops_only_mode`), while keeping reads, manual runs, maintenance, snapshots, GitOps sync, auth, settings, and agents allowed. Conflict-free GitOps syncs auto-apply without manual confirmation while still enforcing safety guardrails (such as `DREY_ALLOW_INIT_NONEMPTY_DIR`). |
| `DREY_PUBLIC_URL` | empty | Optional `http://` or `https://` base URL advertised to remote Agents for built-in REST repositories and webhook URLs. |
| `DREY_TRUSTED_PROXIES` | loopback only | Comma-separated IPs/CIDRs allowed to assert `X-Forwarded-Proto` (for Secure cookies behind a reverse proxy). |
| `DREY_HOOK_ALLOWED_HOSTS` | `external` | Hook egress policy: `external` blocks private/loopback/link-local targets; `loopback` additionally permits loopback targets. Unknown values fail startup (fail-fast). Metadata/link-local addresses are always blocked. |
| `DREY_GITOPS_ALLOW_LOCAL_REPOS` | `false` | Boolean (`true`/`false`/`1`/`0`; invalid values fail startup) enabling local filesystem/`file://` GitOps repository URLs. Keep disabled in production (logs a startup warning when enabled). Local/`file://` pulls rely on host `git-upload-pack` and are therefore unavailable inside container images (which do not include `git`); `https://` + PAT is pure Go. |
| `DREY_ALLOW_INIT_NONEMPTY_DIR` | `false` | When `true`, declarative restic initialization in a non-empty directory is allowed only after exact repository-name confirmation (`confirm_repo_name`). Remains enforced in both default and `DREY_GITOPS_ONLY=true` modes. |
| `DREY_RESTIC_PATH` | `restic` | Path or name of the `restic` executable on the server host. |
| `DREY_HOST_NAME` | auto (`drey-server` in container, `os.Hostname()` on bare metal) | Stable `--host` value for local server backups when `backup.host` is not explicitly set (prevents Docker container ID churn from breaking restic parent snapshot matching). |
| `SOPS_AGE_KEY_FILE` | empty | Path to an age private key file for GitOps SOPS decryption. |
| `SOPS_AGE_KEY` | empty | Inline age private key for GitOps SOPS decryption (alternative to `SOPS_AGE_KEY_FILE`). When neither is set, the age key can be stored encrypted via Settings → Credentials. |

`drey-server server` also accepts CLI flags (`--listen-addr`, `--data-dir`, `--db`, `--restic`, `--public-url`, `--allow-init-nonempty-dir`, `--log-level`, `--log-format`), and the root command provides `--version` / `-v` plus offline subcommands (`fmt`, `lint`, `healthcheck`, `version`).

#### Encryption Key Resolution Order (`v0.1.5+`)

`drey-server` resolves its 32-byte AES-256-GCM encryption key in strict 3-tier order:

1. **Environment / Secret file (`DREY_ENCRYPTION_KEY` or `DREY_ENCRYPTION_KEY_FILE`)**: Mutually exclusive; any invalid, unreadable, or placeholder value (e.g. `CHANGE_ME`) fails fast without falling back.
2. **Persisted data-dir key (`<DREY_DATA_DIR>/encryption.key`)**: Loaded when neither env var is set. Invalid or unreadable files fail fast and are never overwritten. Permissions wider than `0600` (`mode & 0o077 != 0`) emit a `WARN` without blocking startup.
3. **Auto-generation on brand-new database only**: When neither env var is set, `<DREY_DATA_DIR>/encryption.key` does not exist, and the database file does not exist yet, Drey atomically writes a new 64-character lowercase hex key (`0600`) to `<DREY_DATA_DIR>/encryption.key`. **If a database file already exists without a key, startup fails fast and never generates a new key.**

Startup logs record only non-sensitive key metadata — `key_source` (`env`, `env_file`, `data_dir_file`, or `auto_generated`), `key_path` (when loaded from or generated in `<DREY_DATA_DIR>`), and the non-reversible `key_fingerprint` — never key plaintext. When using `auto_generated` or `data_dir_file`, back up `encryption.key` alongside your database and prefer `DREY_ENCRYPTION_KEY_FILE` for separate secret storage in production.

> **Breaking change from `v0.1.4`**: The legacy master-key environment variables from `v0.1.4` are no longer recognized. Migrate existing deployments to `DREY_ENCRYPTION_KEY` or `DREY_ENCRYPTION_KEY_FILE`.

### `drey-agent` environment variables

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `DREY_SERVER_URL` | — (required) | Site root URL of `drey-server`, e.g. `https://drey.example.com`. Scheme must be `http`, `https`, `ws`, or `wss`; do not embed credentials or append `/api/v1/agents/ws` (the agent derives the endpoint). |
| `DREY_AGENT_TOKEN` | — (one token source required) | Agent bearer token (`drey_ag_...`) created in the Drey UI. Mutually exclusive with `DREY_AGENT_TOKEN_FILE` (and with `--token-file`). |
| `DREY_AGENT_TOKEN_FILE` | — (one token source required) | Path to a file containing the agent token. Use a read-only `0600` file/secret mount; the agent warns when permissions are too permissive. Mutually exclusive with `DREY_AGENT_TOKEN`. |
| `DREY_LOG_LEVEL` | `info` | `error`, `warn`, `info`, `debug`, or `trace` (alias `verb`). Shares the same 5-level semantics as `drey-server`. |
| `DREY_LOG_FORMAT` | `text` | Log output format: `text` (default) or `json`. |
| `RESTIC_BIN` | `restic` | Path to the local `restic` executable (or pass `--restic-bin`). |
| `TZ` | Host/container local timezone | Timezone for local log timestamps and restic behavior; the agent image ships `tzdata`. |

`drey-agent` also accepts CLI flags: `--server`, `--token`, `--token-file`, `--restic-bin`, `--log-level`, `--log-format`, `--insecure-skip-verify` (opt-in for `wss://` only), and `--version`.

## Deploying `drey-agent`

Register an agent under **Agents → Register Agent**, copy the one-time `drey_ag_...` token, and grant it `append_only` access to the repositories it needs.

### Docker

The agent image `ghcr.io/haiquand/drey-agent:latest` contains only the static `drey-agent` binary, pinned `restic`, `ca-certificates`, and `tzdata` (no `git`, `sops`, or `age`).

```sh
docker run -d \
  --name drey-agent \
  --restart unless-stopped \
  -e DREY_SERVER_URL='https://drey.example.com' \
  -e DREY_AGENT_TOKEN_FILE='/run/secrets/drey_agent_token' \
  -e DREY_LOG_LEVEL='info' \
  -v /run/secrets/drey_agent_token:/run/secrets/drey_agent_token:ro \
  -v /path/to/backup:/data:ro \
  ghcr.io/haiquand/drey-agent:latest
```

- Pass the site root URL in `DREY_SERVER_URL`; do not append `/api/v1/agents/ws`.
- Prefer `DREY_AGENT_TOKEN_FILE` with a read-only `0600` secret mount, or supply `DREY_AGENT_TOKEN` from the shell/secret manager.
- Mount host backup data read-only as shown (`-v /path/to/backup:/data:ro`). Source paths configured in Drey for this agent refer to paths inside the agent container, such as `/data`.
- To run the agent next to the server via compose, set `DREY_SERVER_URL`, `DREY_AGENT_TOKEN` or `DREY_AGENT_TOKEN_FILE`, and start `docker compose --profile agent up -d`.

### Bare-metal systemd

Install the `drey-agent` Linux binary from the GitHub Release and ensure `restic` is available on the host, then create a unit such as `/etc/systemd/system/drey-agent.service`:

```ini
[Unit]
Description=Drey Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=/etc/drey/agent.env
ExecStart=/usr/local/bin/drey-agent
Restart=on-failure
RestartSec=5
# Run as a user that can read the backup sources (or keep root when required).
# User=drey
# Group=drey

[Install]
WantedBy=multi-user.target
```

Example `/etc/drey/agent.env`:

```sh
DREY_SERVER_URL=https://drey.example.com
DREY_AGENT_TOKEN_FILE=/etc/drey/agent-token
DREY_LOG_LEVEL=info
RESTIC_BIN=/usr/bin/restic
```

Protect the token file (`chmod 600 /etc/drey/agent-token`) and reload:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now drey-agent
sudo journalctl -u drey-agent -f
```

## Advanced Security & Deployment Guidance

### Docker non-root (`user:`) deployment

Both container images default to running as `root` so local backups can read host files owned by `root` out of the box. If your backup sources are readable by a dedicated UID/GID and you want to drop container privileges, create the host key file first (otherwise Docker will create an empty directory at the bind-mount path and startup will fail):

```sh
sudo install -d -m 0750 -o 1000 -g 1000 /srv/drey /srv/drey/data
sudo install -m 0600 -o 1000 -g 1000 /dev/null /srv/drey/encryption.key
openssl rand -hex 32 | sudo tee /srv/drey/encryption.key >/dev/null
```

Then set `user:` in Compose:

```yaml
services:
  server:
    user: "1000:1000"
    environment:
      # Prefer DREY_ENCRYPTION_KEY_FILE with a read-only 0600 secret mount:
      DREY_ENCRYPTION_KEY_FILE: "/run/secrets/drey_encryption_key"
      RESTIC_CACHE_DIR: "/data/.cache/restic"
    volumes:
      - /srv/drey/data:/data
      - /srv/drey/encryption.key:/run/secrets/drey_encryption_key:ro
      - /srv/backup-sources:/sources:ro
```

- Ensure the host `/data` bind mount (or named volume) is owned by `1000:1000` (`chown -R 1000:1000 /srv/drey/data`), `/srv/drey/encryption.key` is `chmod 600` and readable by UID/GID `1000:1000` (`chown 1000:1000 /srv/drey/encryption.key`), and every mounted source directory is readable by that UID/GID.
- Point `RESTIC_CACHE_DIR` (or `XDG_CACHE_HOME`) to a writable location inside `/data`, since the default `/root/.cache/restic` is not writable by non-root users.
- Trade-off: non-root shrinks container blast radius, while default `root` is required when backing up arbitrary root-owned host paths directly.

### Host directory `chown` and `DREY_RESTORE_UID`/`DREY_RESTORE_GID`

When running `drey-server` as `root` in Docker, restored files keep the original UID/GID recorded by `restic`. To automatically hand restored files back to a host user after a successful restore, set **both** positive integers:

```yaml
services:
  server:
    environment:
      DREY_RESTORE_UID: "1000"
      DREY_RESTORE_GID: "1000"
    volumes:
      - /srv/restores:/restores
```

- Only the current restore target directory is traversed recursively (confined with `os.Root`).
- Symlinks are skipped and keep restic's original ownership.
- Failed or canceled restores are never chowned; partial chown failures promote the run to `completed_with_warnings`.
- If you prefer not to set these variables, run `chown -R 1000:1000 /srv/restores/<subdir>` manually on the host after restoring.

### Bare-metal `systemd` least privilege (`CAP_DAC_READ_SEARCH`)

On Linux hosts, a bare-metal `drey-server` or `drey-agent` can read root-owned backup sources without running as full `root` by granting only `CAP_DAC_READ_SEARCH`:

```ini
[Service]
User=drey
Group=drey
AmbientCapabilities=CAP_DAC_READ_SEARCH
CapabilityBoundingSet=CAP_DAC_READ_SEARCH
NoNewPrivileges=true
EnvironmentFile=/etc/drey/server.env
ExecStart=/usr/local/bin/drey-server server
```

Make sure the `drey` user still owns its state directory (for `drey-server`, `DREY_DATA_DIR`). For `drey-agent`, keep its token file readable only by `drey` (`chmod 600` and `chown drey:drey`).

### v0.1.4 Features: Restic Backup Options, `restic copy` (3-2-1), and Official SOPS SDK

- **Backup exclusion & boundary rules (7 fields, all owned by `Backup`)**: `excludes` (`--exclude`), `iexcludes` (`--iexclude`), `exclude_files` (`--exclude-file`), `exclude_caches` (`--exclude-caches`), `exclude_if_present` (`--exclude-if-present`), `exclude_larger_than` (`--exclude-larger-than`, e.g. `100M` / `1G`), and `one_file_system` (`--one-file-system`). Available in the `/backups/new` and `/backups/[id]/config` collapsible **Advanced exclusions** panel, REST API, Bundle YAML, and Backup entity YAML. Multiple backups can share one `Source` with independent exclusion rules.
- **Backup runtime options**: `host` (`--host`, auto-derived as `backup.host` → `agent.name` → `DREY_HOST_NAME` → `drey-server` in containers → `os.Hostname()`), `compression` (`auto` | `off` | `max`), `skip_if_unchanged` (when restic exits `0` without creating a snapshot, the run succeeds and displays "No changes detected — snapshot creation skipped"), `limit_upload` / `limit_download` (KiB/s, `0` = unlimited), and `read_concurrency` (`0` = restic default `2`, or `1`–`32`).
- **`restic copy` & 3-2-1 cold-backup orchestration** (general-purpose, unprivileged, zero hardware coupling):
  - `POST /api/v1/repos` and Bundle YAML `repositories[]` accept optional `copy_chunker_params_from` (source repository name) to pass `--copy-chunker-params` at `init` time. The source repository location (including any URI-escaped REST Basic Auth userinfo) and password are injected exclusively via `RESTIC_FROM_REPOSITORY` and `RESTIC_FROM_PASSWORD` environment variables (never argv). When an unauthenticated REST source is paired with an authenticated REST destination, Drey writes explicit empty userinfo (`rest:https://:@host/...`) to `RESTIC_FROM_REPOSITORY` so restic does not send destination `RESTIC_REST_*` credentials to the source server.
  - `POST /api/v1/repos/{repoID}/copy` triggers a manual copy from a source repository into the target repository (also exposed via the **Copy snapshots** dialog on `/repositories/[id]`), acquiring `RepoLocker` locks in deterministic lexicographical order and recording `operation: "copy"` runs/logs in Activity (`maintenance`). Allowed in `DREY_GITOPS_ONLY=true` mode.
  - Job DAGs support `uses: copy` (`from_repo`, `to_repo`, optional `tags` / `hosts` / `paths` / `snapshot_ids`) and `continue_on: always` / `canceled` (scalar or array form) so cleanup steps such as HTTP sidecar `unmount` still run with a bounded context after upstream failures or cancellations.
- **Official `github.com/getsops/sops/v3` SDK**: Replaces the custom minimal SOPS YAML+age parser with the official SDK while keeping `SOPS_AGE_KEY` / `SOPS_AGE_KEY_FILE` / sealed Web UI age key modes, in-memory-only decryption, and `internal/redact` scrubbing unchanged. No `sops`/`age` binaries are installed in container images.
- **Full sanitized `DEBUG` observability**: With `DREY_LOG_LEVEL=debug`, `exec.start` logs every restic CLI flag (`--host`, `--compression`, `--skip-if-unchanged`, `--iexclude`, `--exclude-caches`, `--exclude-if-present`, `--exclude-larger-than`, `--one-file-system`, `--limit-upload`, `--limit-download`, `--read-concurrency`, `--copy-chunker-params`) while never logging environment values and redacting repository passwords, REST Basic Auth URL credentials, and `RESTIC_FROM_REPOSITORY`/`RESTIC_FROM_PASSWORD` values across all log levels.

### GitOps Transport & v0.1.3 Migration Note

- **`ssh://` removed**: Existing `v0.1.2` GitOps Sync configurations using `ssh://` URLs are no longer supported and fail fast during validation. Migrate them to `https://` with a Personal Access Token (`auth_type: "token"`).
- **Local paths / `file://`**: When `DREY_GITOPS_ALLOW_LOCAL_REPOS=true` is enabled (disabled by default), `go-git/v5`'s `file` transport invokes host `git-upload-pack` (explicit argument slice, no shell interpolation). Because the official `drey-server` container image omits `git`, local path / `file://` GitOps syncs are only usable on bare-metal hosts where `git` is installed; `https://` + PAT is pure Go and works in-container without `git`.
- **In-process SOPS+age**: SOPS+age YAML decryption runs purely in memory via the official `github.com/getsops/sops/v3` SDK without spawning `sops` or `age` binaries.

### GitOps Strict Mode (`DREY_GITOPS_ONLY=true`)

- **Default (`DREY_GITOPS_ONLY=false`)**: Co-existence mode. Manage resources directly in the UI/API, or mix GitOps-managed (read-only locked) and UI-managed resources and use `Copy YAML` to move changes into Git.
- **Strict (`DREY_GITOPS_ONLY=true`)**: Direct UI/API mutations to `repositories`, `sources`, `backups`, and declarative `POST /api/v1/yaml/apply` bundles are rejected with `403 Forbidden` (`gitops_only_mode`). Read-only views, manual `Run`, `check`/`unlock`/`restore`, repository tokens, `pause-all`/`resume-all`, Job approvals/rejections/cancels, Snapshots, GitOps Sync configuration/triggers, Auth, Settings, and Agents remain allowed. Conflict-free GitOps syncs auto-apply automatically without manual confirmation, while still respecting safety guardrails such as `DREY_ALLOW_INIT_NONEMPTY_DIR`.

### API Subtraction Note

Declarative resource management is converging on GitOps/YAML. The following legacy Job write endpoints and duplicate alias have been removed:

- `POST /api/v1/jobs`, `PUT /api/v1/jobs/{id}`, `DELETE /api/v1/jobs/{id}`
- `POST /api/v1/jobs/import-yaml`, `PUT /api/v1/jobs/{id}/yaml`, `POST /api/v1/jobs/format-yaml`
- Duplicate alias `PUT /api/v1/backups/{backupID}`

Read endpoints (`GET /api/v1/jobs`, `GET /api/v1/jobs/{id}`), manual run triggering (`POST /api/v1/jobs/{id}/run`), and `job-runs` approval/rejection/cancel endpoints remain available.

## Security and Trust Boundaries

- **Authentication**: Single-owner authentication with an HttpOnly `SameSite=Lax` `drey_session` cookie. Mutating cookie-authenticated `/api/v1` requests are protected by Go's `CrossOriginProtection`. Cookie-only admin routes (password change and personal API token CRUD) reject Bearer session tokens and `drey_pat_` personal access tokens with `403`. Personal access tokens are stored hashed and are shown in plaintext once at creation.
- **Append-only REST Server**: The restic REST backend mounted by `drey-server` is append-only. Repository tokens (`drey_rp_`) and remote Agent repository grants are always `append_only`; Agents can create snapshots but cannot delete or prune repository data through the REST backend. Run-scoped ephemeral `drey_ep_` credentials are short-lived and revoked immediately when the Agent disconnects, interrupting in-flight work.
- **Sealed credentials at rest**: Repository passwords, Agent tokens, webhook secrets, Git provider secrets, and optional stored SOPS keys are sealed with **AES-256-GCM** under the encryption key resolved from `DREY_ENCRYPTION_KEY`/`DREY_ENCRYPTION_KEY_FILE` or `<DREY_DATA_DIR>/encryption.key`. Plaintext secrets are never written to logs or persisted in the clear. One-time secrets (such as Agent tokens, webhook secrets, and personal access tokens) are returned in plaintext only at creation or rotation and are never returned again; all later API views expose only masked or fingerprint metadata. Repository passwords, Git provider secrets, and stored SOPS keys are never returned at all. Startup logs record only non-sensitive key metadata (`key_source`, `key_path` when applicable, and a short irreversible `key_fingerprint`), never key plaintext.
- **SOPS in-memory decryption**: GitOps bundles using SOPS are decrypted in memory using age identities merged from `SOPS_AGE_KEY` and `SOPS_AGE_KEY_FILE` (with multi-document YAML detection) or the sealed key stored under Settings → Credentials. `SOPS_AGE_KEY_CMD` and SSH keys are not supported. Decrypted documents are not written back to the Git workspace or returned unmasked; secrets are redacted in plans, YAML previews, logs, and audit records.
- **Sanitized DEBUG/TRACE logs**: `DREY_LOG_LEVEL=debug` or `trace` (alias `verb`; `DREY_LOG_FORMAT=text|json`) emits external command traces and transport diagnostics without ever printing environment variable values (`RESTIC_PASSWORD`, `RESTIC_REST_PASSWORD`, `SOPS_AGE_KEY`, `DREY_AGENT_TOKEN`, `DREY_ENCRYPTION_KEY`, `drey_pat_`, `drey_ag_`, `drey_ep_`, Git PATs), and credential-bearing URLs are redacted. At the default `info` level, normal HTTP requests and `/healthz` polls are silent to keep logs clean. GitOps sync cancellations and timeouts (`context.Canceled` / `context.DeadlineExceeded`) are logged at `DEBUG` rather than `ERROR`.
- **Fail-closed defaults**: External HTTP hooks block private, loopback, and metadata/link-local targets by default (`DREY_HOOK_ALLOWED_HOSTS=external`). Local GitOps repositories are disabled unless explicitly opted in. Local repository locations are immutable after creation. Self-backups that would include Drey's own state or repository directories are rejected. Feature/audit responses mask passwords as `***`, and env secret references are restricted to the `DREY_SECRET_*` allowlist.

## Local Development and Testing

Prerequisites are managed with [mise](https://mise.jdx.dev/) (Go, Node.js, pnpm, restic):

```sh
mise install
pnpm --dir web install
make web-build
```

### C toolchain (`gcc`) for `-race` tests

The Go race detector requires cgo and a C compiler. `make test` / the verification commands set `CGO_ENABLED=1`. Install `gcc` with your platform toolchain before running the Go test suite and verify:

```sh
gcc --version
CGO_ENABLED=1 go test -race ./...
```

Do not work around a missing compiler by disabling `-race`.

### Common commands

```sh
make test             # Go unit tests with the race detector (needs gcc/cgo)
make build-all        # Build bin/drey-server, bin/drey-agent, bin/drey-desktop
make check-arch       # Verify entrypoint isolation and internal/core purity
make check-contracts  # Verify OpenAPI document and generated TS schema are current
make web-test         # Vitest unit tests
make web-check        # svelte-check + TypeScript + Svelte guards
make web-build        # Build the static SPA into internal/assets/dist
make smoke-test       # Black-box Go smoke suite against bin/drey-server + real restic
make e2e-test         # Playwright E2E suite against temporary servers
make docker-smoke     # Build both Docker images, enforce size/tool gates, and run HTTPS+SOPS smoke
```

`make smoke-test` and `make e2e-test` build the web assets and server binary first, launch ephemeral servers with temporary data directories and random loopback ports, and use throw-away test credentials only. The `internal/gitops/git` and `internal/gitops/sync` unit-test fixtures require host `git` (and their HTTPS test fixtures, along with GitOps `smoke-test`/`docker-smoke` fixtures, also require host `git-http-backend`); `internal/gitops/sops` does not require `git`. CI runners provide both binaries, affected unit and smoke tests call `t.Skip` when they are absent, and the runtime container images do **not** include `git` because the HTTPS+PAT production path runs in pure Go. `make docker-smoke` builds both images, prints image sizes and warns if `drey-server` exceeds its soft threshold (default `140 MiB`, measured `133.5 MiB` due to transitive `getsops/sops/v3` SDK dependencies, overridable via `SERVER_SIZE_LIMIT_MIB`), asserts that neither image ships `sops`, `age`, `age-keygen`, or `git`, verifies the pinned `restic` version and built-in `drey-server healthcheck`, and runs an offline in-container HTTPS + PAT GitOps sync smoke test against SOPS+age encrypted YAML (both wrong-key sanitized failure and valid-key decrypt/apply plus `restic check` verification without leaking secrets).

## License

Drey is released under the [MIT License](./LICENSE.md).
