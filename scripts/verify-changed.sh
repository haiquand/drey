#!/usr/bin/env bash
# Domain-aware verification runner (issue #226).
# Inspects changed files relative to --base (default: origin/dev if present,
# else HEAD~1) and executes only the relevant checks so workers/reviewers avoid
# redundant full-suite runs on docs-only, web-only, or Docker-only changes.
# Unknown or root build files fail closed to full verification.
set -euo pipefail

BASE_REF=""
FULL=0
DRY_RUN=0
FILES_FROM=""

usage() {
  cat <<'EOF'
Usage: verify-changed.sh [--base <ref>] [--full] [--dry-run] [--files-from <path>]

Options:
  --base <ref>         Git ref to diff against (default: origin/dev, fallback HEAD~1)
  --full               Force full verification (all domains incl. smoke and e2e)
  --dry-run            Print planned checks without executing them
  --files-from <path>  Read changed paths (one per line) from file instead of git diff
  -h, --help           Show this help message
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --base) BASE_REF="${2:-}"; shift 2 ;;
    --full) FULL=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --files-from) FILES_FROM="${2:-}"; shift 2 ;;
    *) echo "verify-changed: unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

classify_files() {
  local need_go=0 need_contracts=0 need_web=0 need_smoke=0 need_e2e=0 need_docker=0 need_docker_smoke=0 need_mjs=0 need_full=0
  local count=0
  local f

  while IFS= read -r f; do
    # Strip trailing CR and leading/trailing spaces
    f="${f%$'\r'}"
    [ -z "$f" ] && continue
    count=$((count + 1))

    case "$f" in
      *.md|docs/*|LICENSE|LICENSE.*|.gitignore|.github/ISSUE_TEMPLATE/*|.github/pull_request_template.md)
        # Documentation / repo metadata only
        ;;
      go.mod|go.sum|cmd/*|internal/*)
        need_go=1
        case "$f" in
          internal/api/*|internal/store/*)
            need_contracts=1
            ;;
        esac
        case "$f" in
          cmd/server/*|cmd/agent/*|internal/restserver/*|internal/agenthub/*|internal/api/*|internal/store/*|internal/core/*|internal/gitops/*|internal/scheduler/*|internal/hooks/*|internal/redact/*)
            need_smoke=1
            ;;
        esac
        ;;
      test/smoke/*)
        need_smoke=1
        need_go=1
        ;;
      test/dockersmoke/*)
        need_go=1
        need_docker=1
        need_docker_smoke=1
        ;;
      web/e2e/*|web/playwright.config.ts)
        need_web=1
        need_e2e=1
        ;;
      web/src/lib/api/*)
        need_web=1
        need_contracts=1
        ;;
      web/*)
        need_web=1
        ;;
      Dockerfile.server|Dockerfile.agent|docker-compose.yml|.dockerignore|scripts/docker-smoke.sh)
        need_docker=1
        need_docker_smoke=1
        ;;
      renovate.json|scripts/check-version-sync.sh)
        need_docker=1
        ;;
      scripts/report-slow-tests.mjs|scripts/report-slow-tests.test.mjs)
        need_mjs=1
        ;;
      scripts/verify-changed.sh|scripts/verify-changed.test.sh)
        need_mjs=1
        ;;
      .github/workflows/*|mise.toml|Makefile|*)
        # Fail closed on CI workflows, toolchain pins, Makefile, or unrecognized root paths.
        need_full=1
        ;;
    esac
  done

  if [ "$FULL" -eq 1 ] || [ "$need_full" -eq 1 ]; then
    need_go=1
    need_contracts=1
    need_web=1
    need_smoke=1
    need_e2e=1
    need_docker=1
    need_docker_smoke=1
    need_mjs=1
  fi

  printf 'COUNT=%d\n' "$count"
  printf 'NEED_GO=%d\n' "$need_go"
  printf 'NEED_CONTRACTS=%d\n' "$need_contracts"
  printf 'NEED_WEB=%d\n' "$need_web"
  printf 'NEED_SMOKE=%d\n' "$need_smoke"
  printf 'NEED_E2E=%d\n' "$need_e2e"
  printf 'NEED_DOCKER=%d\n' "$need_docker"
  printf 'NEED_DOCKER_SMOKE=%d\n' "$need_docker_smoke"
  printf 'NEED_MJS=%d\n' "$need_mjs"
  printf 'NEED_FULL=%d\n' "$need_full"
}

run_cmd() {
  echo "==> $*"
  if [ "$DRY_RUN" -eq 0 ]; then
    "$@"
  fi
}

CHANGED_TMP="$(mktemp)"
trap 'rm -f "$CHANGED_TMP"' EXIT

if [ -n "$FILES_FROM" ]; then
  [ -f "$FILES_FROM" ] || { echo "verify-changed: file not found: $FILES_FROM" >&2; exit 2; }
  cat "$FILES_FROM" > "$CHANGED_TMP"
else
  if [ -z "$BASE_REF" ]; then
    if git rev-parse --verify --quiet origin/dev >/dev/null 2>&1; then
      BASE_REF="origin/dev"
    elif git rev-parse --verify --quiet HEAD~1 >/dev/null 2>&1; then
      BASE_REF="HEAD~1"
    else
      BASE_REF=""
    fi
  fi
  if [ -n "$BASE_REF" ]; then
    {
      git diff --name-only "${BASE_REF}...HEAD"
      git diff --name-only
      git diff --cached --name-only
      git ls-files --others --exclude-standard
    } | sort -u > "$CHANGED_TMP"
  else
    git ls-files > "$CHANGED_TMP"
  fi
fi

eval "$(classify_files < "$CHANGED_TMP")"

echo "verify-changed: base=${BASE_REF:-<files-from>} files=$COUNT full=$FULL fallback_full=$NEED_FULL"
echo "verify-changed: plan go=$NEED_GO contracts=$NEED_CONTRACTS web=$NEED_WEB smoke=$NEED_SMOKE e2e=$NEED_E2E docker=$NEED_DOCKER docker_smoke=$NEED_DOCKER_SMOKE mjs=$NEED_MJS"

if [ "$COUNT" -eq 0 ] && [ "$FULL" -eq 0 ]; then
  echo "verify-changed: no changed files; nothing to run."
  exit 0
fi

if [ "$NEED_GO" -eq 0 ] && [ "$NEED_CONTRACTS" -eq 0 ] && [ "$NEED_WEB" -eq 0 ] && \
   [ "$NEED_SMOKE" -eq 0 ] && [ "$NEED_E2E" -eq 0 ] && [ "$NEED_DOCKER" -eq 0 ] && \
   [ "$NEED_DOCKER_SMOKE" -eq 0 ] && [ "$NEED_MJS" -eq 0 ]; then
  echo "verify-changed: docs/metadata-only change; skipping Go/Web/Smoke/E2E/Docker checks."
  exit 0
fi

if [ "$NEED_DOCKER" -eq 1 ]; then
  run_cmd ./scripts/check-version-sync.sh
  if [ "$DRY_RUN" -eq 1 ]; then
    echo "==> bash -n scripts/docker-smoke.sh && python3 -m json.tool renovate.json && yaml_check && docker compose config"
  else
    bash -n scripts/docker-smoke.sh
    python3 -m json.tool renovate.json >/dev/null
    if python3 -c "import yaml" >/dev/null 2>&1; then
      python3 -c "import yaml; [yaml.safe_load(open(f)) for f in ['.github/workflows/ci.yml', '.github/workflows/release.yml']]"
    fi
    if command -v docker >/dev/null 2>&1; then
      DREY_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
        docker compose config >/dev/null
    fi
  fi
fi

if [ "$NEED_MJS" -eq 1 ]; then
  run_cmd mise exec -- node --test scripts/report-slow-tests.test.mjs
  run_cmd bash -n scripts/verify-changed.sh
  run_cmd ./scripts/verify-changed.test.sh
fi

if [ "$NEED_GO" -eq 1 ]; then
  run_cmd env CGO_ENABLED=1 go test -race -timeout 15m ./...
  run_cmd make check-arch
fi

if [ "$NEED_CONTRACTS" -eq 1 ]; then
  run_cmd make check-contracts
fi

if [ "$NEED_WEB" -eq 1 ]; then
  run_cmd mise exec -- pnpm --dir web test
  run_cmd mise exec -- pnpm --dir web check
  run_cmd mise exec -- pnpm --dir web build
fi

# Build once when either smoke or e2e needs compiled binaries/assets.
if [ "$NEED_SMOKE" -eq 1 ] || [ "$NEED_E2E" -eq 1 ]; then
  if [ "$NEED_WEB" -eq 0 ]; then
    run_cmd make web-build
  fi
  run_cmd make build-server
  if [ "$NEED_SMOKE" -eq 1 ]; then
    run_cmd make build-agent
  fi
  if [ "$NEED_GO" -eq 1 ]; then
    run_cmd make build-desktop
  fi
  if [ "$NEED_SMOKE" -eq 1 ]; then
    run_cmd make SKIP_BUILD=1 smoke-test
  fi
  if [ "$NEED_E2E" -eq 1 ]; then
    run_cmd make SKIP_BUILD=1 e2e-test
  fi
elif [ "$NEED_GO" -eq 1 ]; then
  run_cmd make build-server build-agent build-desktop
fi

if [ "$NEED_DOCKER_SMOKE" -eq 1 ]; then
  run_cmd make docker-smoke
fi

echo "verify-changed: PASS"
