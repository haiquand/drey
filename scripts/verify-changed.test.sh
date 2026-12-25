#!/usr/bin/env bash
# Self-test for scripts/verify-changed.sh domain classification (issue #226).
set -euo pipefail

SCRIPT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/verify-changed.sh"
TMPDIR_TEST="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_TEST"' EXIT

check_case() {
  local name="$1" files="$2" expect="$3"
  local f="$TMPDIR_TEST/${name}.txt"
  printf '%s\n' "$files" > "$f"
  local out
  out="$("$SCRIPT" --dry-run --files-from "$f")"
  if ! printf '%s\n' "$out" | grep -Fq "$expect"; then
    echo "verify-changed.test: FAIL [$name]: expected '$expect', got:" >&2
    printf '%s\n' "$out" >&2
    exit 1
  fi
  echo "  PASS: $name"
}

check_case "docs-only" "README.md
docs/notes.md" "plan go=0 contracts=0 web=0 smoke=0 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "go-pure-non-smoke" "internal/version/version.go" "plan go=1 contracts=0 web=0 smoke=0 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "go-core-triggers-smoke" "internal/redact/redact.go" "plan go=1 contracts=0 web=0 smoke=1 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "go-core-restic-triggers-smoke" "internal/core/restic.go" "plan go=1 contracts=0 web=0 smoke=1 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "go-api-triggers-contracts-smoke" "internal/api/api.go" "plan go=1 contracts=1 web=0 smoke=1 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "web-only" "web/src/lib/safeStorage.ts" "plan go=0 contracts=0 web=1 smoke=0 e2e=0 docker=0 docker_smoke=0 mjs=0"

check_case "web-e2e" "web/e2e/settings.e2e.ts" "plan go=0 contracts=0 web=1 smoke=0 e2e=1 docker=0 docker_smoke=0 mjs=0"

check_case "docker-only" "Dockerfile.server
docker-compose.yml" "plan go=0 contracts=0 web=0 smoke=0 e2e=0 docker=1 docker_smoke=1 mjs=0"

check_case "renovate-only" "renovate.json" "plan go=0 contracts=0 web=0 smoke=0 e2e=0 docker=1 docker_smoke=0 mjs=0"

check_case "workflow-fails-closed" ".github/workflows/ci.yml" "plan go=1 contracts=1 web=1 smoke=1 e2e=1 docker=1 docker_smoke=1 mjs=1"

check_case "mise-fails-closed" "mise.toml" "plan go=1 contracts=1 web=1 smoke=1 e2e=1 docker=1 docker_smoke=1 mjs=1"

check_case "unknown-fails-closed" "Makefile" "plan go=1 contracts=1 web=1 smoke=1 e2e=1 docker=1 docker_smoke=1 mjs=1"

# Verify verify-changed.sh runs its own self-test in dry-run plan.
f="$TMPDIR_TEST/self.txt"
printf 'scripts/verify-changed.sh\n' > "$f"
out="$("$SCRIPT" --dry-run --files-from "$f")"
printf '%s\n' "$out" | grep -Fq "./scripts/verify-changed.test.sh" || {
  echo "verify-changed.test: FAIL [self-test missing]: $out" >&2
  exit 1
}
echo "  PASS: self-test-included"

# Verify --full forces all checks even on docs-only diff.
f="$TMPDIR_TEST/full.txt"
printf 'README.md\n' > "$f"
out="$("$SCRIPT" --dry-run --full --files-from "$f")"
printf '%s\n' "$out" | grep -Fq "plan go=1 contracts=1 web=1 smoke=1 e2e=1 docker=1 docker_smoke=1 mjs=1" || {
  echo "verify-changed.test: FAIL [--full]: $out" >&2
  exit 1
}
echo "  PASS: full-override"

# Verify SKIP_BUILD=1 reuses build when both smoke and e2e run.
f="$TMPDIR_TEST/both.txt"
printf 'internal/api/api.go\nweb/e2e/settings.e2e.ts\n' > "$f"
out="$("$SCRIPT" --dry-run --files-from "$f")"
printf '%s\n' "$out" | grep -Fq "make SKIP_BUILD=1 smoke-test" || {
  echo "verify-changed.test: FAIL [skip-build smoke]: $out" >&2
  exit 1
}
printf '%s\n' "$out" | grep -Fq "make SKIP_BUILD=1 e2e-test" || {
  echo "verify-changed.test: FAIL [skip-build e2e]: $out" >&2
  exit 1
}
echo "  PASS: single-build-smoke-e2e"

echo "verify-changed.test: ALL PASS"
