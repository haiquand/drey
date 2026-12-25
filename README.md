# Drey

Drey is a self-hosted control plane for **Homelab and multi-machine [restic](https://restic.net/) backup and GitOps orchestration**. It gives you a single Web UI and API to manage restic repositories, backup sources, schedules, retention, jobs, and remote backup agents, while keeping repository credentials encrypted at rest and declarative configuration reproducible from Git.

## Architecture

- **`drey-server` (`cmd/server`)**: Central control plane with the embedded Web UI, authenticated API, GitOps Sync (including SOPS + age decryption), DAG job orchestration, scheduling, Agent WebSocket hub, notifications/hooks, and an append-only restic REST backend mounted at `/rest/` and `/rest/{repo}/...`.
- **`drey-agent` (`cmd/agent`)**: Lightweight daemon for remote machines. It connects outbound to `drey-server` over WebSocket, receives backup dispatches, and runs local `restic` with run-scoped access to granted repositories.
- **`cmd/desktop`**: Wails v3 + SvelteKit desktop shell kept in the repository for local/desktop development; the `v0.1.0` self-hosted deployment target is the headless `drey-server` + `drey-agent` pair.

## Quick Start with Docker Compose

The repository ships an out-of-the-box [`docker-compose.yml`](./docker-compose.yml) for `ghcr.io/haiquand/drey-server:latest`.

1. Generate the required 32-byte master key and export it (or put it in a local `.env` file next to `docker-compose.yml`; never commit it):

   ```sh
   export DREY_MASTER_KEY="$(openssl rand -hex 32)"
   ```

   You may also set an optional first-run bootstrap gate (minimum 16 characters):

   ```sh
   export DREY_SETUP_TOKEN="$(openssl rand -hex 24)"
   ```

2. Start the server:

   ```sh
   docker compose up -d
   ```

   The server listens on port `8000` and persists its SQLite database (`/data/data/drey.db`), managed local restic repositories (`/data/restic-repos`), and GitOps working tree state (`/data/gitops`) in the `drey-data` volume mounted at `/data`. The restic cache remains inside the container filesystem (`/root/.cache/restic`) and is not part of the volume.

3. Open `http://<host>:8000`.

   - On first boot Drey redirects to `/setup`. Create the single owner account; if `DREY_SETUP_TOKEN` is set, enter the same token in the setup form.
   - After setup, sign in at `/login`. The setup endpoint is permanently closed once the owner exists.

4. Upgrades and operations:

   ```sh
   docker compose pull
   docker compose up -d
   docker compose logs -f server
   ```

   The server image includes its own `HEALTHCHECK` using `drey-server healthcheck`, and prints its build version via `drey-server --version` (without requiring `DREY_MASTER_KEY` or other config). Neither image installs the `curl` or `wget` packages (`curl` is installed temporarily during the build and removed with `apk del`); `alpine:3.21` ships BusyBox, whose built-in `wget` applet may still appear in `PATH`, but `HEALTHCHECK` does not depend on `curl` or `wget`. At build time, `restic`, `sops`, and `age` (binary only, without `age-keygen`) are pinned to explicit versions and verified by SHA-256; `git` is installed from Alpine `apk` repositories without a pinned version.

## Configuration Reference

### `drey-server` environment variables

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `DREY_MASTER_KEY` | — (required unless `DREY_MASTER_KEY_FILE` is set) | 32-byte master key used for AES-256-GCM sealing of repository passwords, tokens, and other secrets. Accepts 64 hex characters, a base64 encoding of 32 bytes, or 32 raw bytes. Generate with `openssl rand -hex 32`. Mutually exclusive with `DREY_MASTER_KEY_FILE`. The compose placeholder `CHANGE_ME` is intentionally invalid. |
| `DREY_MASTER_KEY_FILE` | — | Path to a file containing the master key material (for example a Docker/Kubernetes secret or systemd `LoadCredential` mount). Mutually exclusive with `DREY_MASTER_KEY`. |
| `DREY_LISTEN_ADDR` | `:8000` | HTTP listen address. Precedence: `--listen` > `DREY_LISTEN_ADDR` > legacy `DREY_LISTEN` > `:8000`. |
| `DREY_DATA_DIR` | `/var/lib/drey` | Root directory for Drey-owned state (`data/drey.db`, `restic-repos/`, `gitops/`). The server image sets `/data`. |
| `DREY_DB_PATH` | `<DREY_DATA_DIR>/data/drey.db` | Optional explicit SQLite database path. |
| `DREY_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. In `debug`, external `restic`/`git`/`sops` executions log sanitized `exec.start`/`exec.done` metadata. |
| `TZ` | Host/container local timezone | Default timezone for schedules and UI display. The image ships `tzdata`; the compose example sets `Asia/Shanghai`. |
| `DREY_SETUP_TOKEN` | empty (disabled) | Optional first-run setup gate. Must be at least 16 characters. While the owner does not exist, non-public API routes require this token; the value is never logged. |
| `DREY_MAX_CONCURRENT_BACKUPS` | UI setting, default `4` | Optional integer `1`–`16`. When set, it overrides and locks the System → Max concurrent backups setting. |
| `DREY_BROWSE_ROOTS` | `/` | Comma-separated (or platform-list separated) absolute paths that `GET /api/v1/fs/tree` and the source directory picker may browse. Restrict this in production. |
| `DREY_PUBLIC_URL` | empty | Optional `http://` or `https://` base URL advertised to remote Agents for built-in REST repositories and webhook URLs. |
| `DREY_TRUSTED_PROXIES` | loopback only | Comma-separated IPs/CIDRs allowed to assert `X-Forwarded-Proto` (for Secure cookies behind a reverse proxy). |
| `DREY_HOOK_ALLOWED_HOSTS` | `external` | Hook egress policy: `external` blocks private/loopback/link-local targets; `loopback` additionally permits loopback targets. Metadata/link-local addresses are always blocked. |
| `DREY_GITOPS_ALLOW_LOCAL_REPOS` | disabled | Set to exactly `true` to allow local filesystem/`file://` GitOps repository URLs. Keep disabled in production. |
| `DREY_ALLOW_INIT_NONEMPTY_DIR` | `false` | When `true`, declarative restic initialization in a non-empty directory is allowed only after exact repository-name confirmation. |
| `DREY_RESTIC_PATH` | `restic` | Path or name of the `restic` executable on the server host. |
| `SOPS_AGE_KEY_FILE` | empty | Path to an age private key file for GitOps SOPS decryption. |
| `SOPS_AGE_KEY` | empty | Inline age private key for GitOps SOPS decryption (alternative to `SOPS_AGE_KEY_FILE`). When neither is set, the age key can be stored encrypted via Settings → Credentials. |

`drey-server` also accepts CLI flags (`--listen`, `--data-dir`, `--db`, `--restic`, `--public-url`, `--allow-init-nonempty-dir`, `--log-level`, `--version`) and offline subcommands (`fmt`, `lint`, `healthcheck`).

### `drey-agent` environment variables

| Variable | Default | Purpose |
| :--- | :--- | :--- |
| `DREY_SERVER_URL` | — (required) | Site root URL of `drey-server`, e.g. `https://drey.example.com`. Scheme must be `http`, `https`, `ws`, or `wss`; do not embed credentials or append `/api/v1/agents/ws` (the agent derives the endpoint). |
| `DREY_AGENT_TOKEN` | — (one token source required) | Agent bearer token (`drey_ag_...`) created in the Drey UI. Mutually exclusive with `DREY_AGENT_TOKEN_FILE` (and with `--token-file`). |
| `DREY_AGENT_TOKEN_FILE` | — (one token source required) | Path to a file containing the agent token. Use a read-only `0600` file/secret mount; the agent warns when permissions are too permissive. Mutually exclusive with `DREY_AGENT_TOKEN`. |
| `DREY_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. |
| `RESTIC_BIN` | `restic` | Path to the local `restic` executable (or pass `--restic-bin`). |
| `TZ` | Host/container local timezone | Timezone for local log timestamps and restic behavior; the agent image ships `tzdata`. |

`drey-agent` also accepts CLI flags: `--server`, `--token`, `--token-file`, `--restic-bin`, `--log-level`, `--insecure-skip-verify` (opt-in for `wss://` only), and `--version`.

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

## Security and Trust Boundaries

- **Authentication**: Single-owner authentication with an HttpOnly `SameSite=Lax` `drey_session` cookie. Mutating cookie-authenticated `/api/v1` requests are protected by Go's `CrossOriginProtection`. Cookie-only admin routes (password change and personal API token CRUD) reject Bearer session tokens and `drey_pat_` personal access tokens with `403`. Personal access tokens are stored hashed and are shown in plaintext once at creation.
- **Append-only REST Server**: The restic REST backend mounted by `drey-server` is append-only. Repository tokens (`drey_rp_`) and remote Agent repository grants are always `append_only`; Agents can create snapshots but cannot delete or prune repository data through the REST backend. Run-scoped ephemeral `drey_ep_` credentials are short-lived and revoked immediately when the Agent disconnects, interrupting in-flight work.
- **Sealed credentials at rest**: Repository passwords, Agent tokens, webhook secrets, Git provider secrets, and optional stored SOPS keys are sealed with **AES-256-GCM** under the master key from `DREY_MASTER_KEY`/`DREY_MASTER_KEY_FILE`. Plaintext secrets are never written to logs or persisted in the clear. One-time secrets (such as Agent tokens, webhook secrets, and personal access tokens) are returned in plaintext only at creation or rotation and are never returned again; all later API views expose only masked or fingerprint metadata. Repository passwords, Git provider secrets, and stored SOPS keys are never returned at all. Only a short master-key fingerprint is logged at startup.
- **SOPS in-memory decryption**: GitOps bundles using SOPS are decrypted with the age key from `SOPS_AGE_KEY_FILE` / `SOPS_AGE_KEY` or the sealed key stored under Settings → Credentials. Decrypted documents are processed in memory for validation/planning and are not written back to the Git workspace or returned unmasked; secrets are redacted in plans, YAML previews, logs, and audit records.
- **Sanitized DEBUG logs**: `DREY_LOG_LEVEL=debug` (`DREY_LOG_LEVEL: debug` in compose) emits external command traces with executable, sanitized arguments, working directory, duration, and exit code. It never prints environment variable values (`RESTIC_PASSWORD`, `RESTIC_REST_PASSWORD`, `SOPS_AGE_KEY`, `DREY_AGENT_TOKEN`, `DREY_MASTER_KEY`, `drey_pat_`, `drey_ag_`, `drey_ep_`, Git PATs), and credential-bearing URLs are redacted.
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
make docker-smoke     # Build both Docker images and run real container tool/health checks
```

`make smoke-test` and `make e2e-test` build the web assets and server binary first, launch ephemeral servers with temporary data directories and random loopback ports, and use throw-away test credentials only. `make docker-smoke` verifies the pinned `restic`/`git`/`sops`/`age` versions in the server image, the agent image's minimal tool set, and the built-in `drey-server healthcheck` subcommand.

## License

Drey is released under the [MIT License](./LICENSE.md).
