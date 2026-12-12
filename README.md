# Drey

A cross-platform, GitOps-native [restic](https://restic.net/) backup management platform.

## Architecture

- **`cmd/server`**: Central control plane with Web UI, GitOps Sync (including SOPS + age decryption), DAG procedure orchestration, scheduling, Agent WebSocket hub, and a restic REST backend.
- **`cmd/agent`**: Lightweight daemon running on remote machines, connecting to the server over WebSocket to execute local restic backups.
- **`cmd/desktop`**: Local desktop GUI (Wails v3 + SvelteKit SPA) for managing restic backups on the current machine.

## Development

Prerequisites managed via [mise](https://mise.jdx.dev/):

```sh
mise install
pnpm --dir web install
```

Common commands:

```sh
make test          # Run Go unit tests with race detector
make build-all     # Build server, agent, and desktop binaries
make check-arch    # Verify entrypoint package isolation
make web-check     # Run svelte-check and TypeScript checks
make web-build     # Build static SPA into internal/assets/dist
```
