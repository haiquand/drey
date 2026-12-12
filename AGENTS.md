# AGENTS.md

Project-wide hard rules for AI coding agents working on **Drey**.

## Architecture Boundaries

1. **Three independent entrypoints**: `cmd/server`, `cmd/agent`, and `cmd/desktop` must remain strictly separated.
2. **REST backend isolation**: `internal/restserver` must **never** be imported by `cmd/desktop` or `cmd/agent`. Run `make check-arch` to verify.
3. **Pure core**: `internal/core` must not import HTTP routers, WebSocket transport, or desktop shell packages.

## Security & Reliability Rules

1. **No shell interpolation**: All `restic` and `sops` invocations must use `exec.CommandContext(ctx, bin, args...)` with explicit argument slices. Never pass user input through `sh -c`.
2. **No plaintext secrets**: Repository passwords, Agent tokens, webhook secrets, and SOPS-decrypted values must never be logged, written to disk in plaintext, or returned to the frontend (mask as `***` or fingerprint only).
3. **`managedBy` protection**: GitOps sync must never implicitly delete resources where `managedBy` is `ui` or belongs to a different sync source.
4. **Restic exit code `3`**: Exit code `3` ("some source files could not be read") must be handled explicitly and must not be treated as a total backup failure.

## Required Verification Before Completing a Task

- Go changes: `go test -race ./...` and `make check-arch`
- Entrypoint builds: `make build-server build-agent build-desktop`
- Frontend changes (`web/`): `mise exec -- pnpm --dir web check` and `mise exec -- pnpm --dir web build`
- Never relax, skip, or delete tests to make checks pass.
