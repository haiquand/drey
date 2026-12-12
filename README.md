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

### C toolchain (`gcc`) is required for `-race` tests

The Go race detector requires cgo and therefore a C compiler. `make test`
explicitly sets `CGO_ENABLED=1`, so `CGO_ENABLED=0 make test` still runs the
race-enabled suite.

When cgo is explicitly disabled, the race-enabled Go command reports:

```text
-race requires cgo; enable cgo by setting CGO_ENABLED=1
```

When cgo is enabled but no C compiler is installed, the build reports:

```text
cgo: C compiler "gcc" not found
```

Install `gcc` with your platform toolchain manager before running the test
suite, then verify:

```sh
gcc --version        # must succeed
CGO_ENABLED=1 go test -race ./...
```

CI sets `CGO_ENABLED=1` explicitly and asserts `gcc --version` before running
the tests. Do not work around a missing compiler by disabling `-race`.

Common commands:

```sh
make test          # Run Go unit tests with race detector (needs gcc/cgo)
make build-all     # Build server, agent, and desktop binaries
make check-arch    # Verify entrypoint isolation and internal/core purity
                   # across GOOS/GOARCH matrix + test files
make web-check     # Run svelte-check and TypeScript checks
make web-build     # Build static SPA into internal/assets/dist
```

### Architecture guards

`make check-arch` fails if `cmd/desktop` or `cmd/agent` transitively depend on
`internal/restserver` on any target `GOOS`/`GOARCH` (`linux`, `windows`,
`darwin`; `amd64`, `arm64`, including `_test.go` imports and build-tagged
files), or if `internal/core` (including all subpackages and test files)
imports an HTTP router, a WebSocket package, or a desktop/Wails shell package.
