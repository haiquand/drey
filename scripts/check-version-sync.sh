#!/usr/bin/env bash
# Verifies that pinned external tool versions stay aligned across mise.toml,
# Dockerfile.server, Dockerfile.agent.
set -euo pipefail

MISE_FILE="${MISE_FILE:-mise.toml}"
SERVER_DOCKERFILE="${SERVER_DOCKERFILE:-Dockerfile.server}"
AGENT_DOCKERFILE="${AGENT_DOCKERFILE:-Dockerfile.agent}"

fail() {
  echo "check-version-sync: FAIL: $*" >&2
  exit 1
}

read_mise_version() {
  local tool="$1"
  sed -n "s/^[[:space:]]*${tool}[[:space:]]*=[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$MISE_FILE" | head -n 1 | tr -d '\r'
}

read_dockerfile_from_version() {
  local file="$1" image="$2"
  sed -n "s/^[[:space:]]*FROM[[:space:]]\{1,\}\(--platform=[^[:space:]]*[[:space:]]\{1,\}\)\{0,1\}${image}:\([^@[:space:]-]*\).*/\2/p" "$file" | head -n 1 | tr -d '\r'
}

read_dockerfile_pnpm_version() {
  local file="$1"
  sed -n 's/.*npm install --global pnpm@\([^[:space:]]*\).*/\1/p' "$file" | head -n 1 | tr -d '\r'
}

for f in "$MISE_FILE" "$SERVER_DOCKERFILE" "$AGENT_DOCKERFILE"; do
  [ -f "$f" ] || fail "missing file: $f"
done

declare -A MISE_VERSIONS=()
summary=()
for tool in go node pnpm restic; do
  ver="$(read_mise_version "$tool")"
  [ -n "$ver" ] || fail "could not parse ${tool} from ${MISE_FILE}"
  MISE_VERSIONS["$tool"]="$ver"
  summary+=("${tool}=${ver}")
done

CHECK=(
  "go|${SERVER_DOCKERFILE}|read_dockerfile_from_version|golang"
  "go|${AGENT_DOCKERFILE}|read_dockerfile_from_version|golang"
  "node|${SERVER_DOCKERFILE}|read_dockerfile_from_version|node"
  "pnpm|${SERVER_DOCKERFILE}|read_dockerfile_pnpm_version"
  "restic|${SERVER_DOCKERFILE}|read_dockerfile_from_version|restic\/restic"
  "restic|${AGENT_DOCKERFILE}|read_dockerfile_from_version|restic\/restic"
)

status=0
for spec in "${CHECK[@]}"; do
  IFS='|' read -r tool file fn arg <<< "$spec"
  declare -F "$fn" >/dev/null || fail "unknown extractor: ${fn}"

  want="${MISE_VERSIONS[$tool]}"
  got="$("$fn" "$file" ${arg:+"$arg"})"

  if [ -z "$got" ]; then
    echo "check-version-sync: FAIL: could not parse ${tool} from ${file}" >&2
    status=1
  elif [ "$got" != "$want" ]; then
    echo "check-version-sync: FAIL: ${file} (${tool}) mismatch (got '${got}', want '${want}' from ${MISE_FILE})" >&2
    status=1
  fi
done

if [ "$status" -ne 0 ]; then
  echo "check-version-sync: update versions together across ${MISE_FILE} and Dockerfiles." >&2
  exit 1
fi

echo "check-version-sync: OK (${summary[*]})"
