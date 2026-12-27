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
  sed -n 's/^[[:space:]]*restic[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$MISE_FILE" | head -n 1 | tr -d '\r'
}

read_dockerfile_restic_version() {
  local file="$1"
  sed -n 's/^[[:space:]]*FROM[[:space:]]\{1,\}restic\/restic:\([^@[:space:]]*\).*/\1/p' "$file" | head -n 1 | tr -d '\r'
}

for f in "$MISE_FILE" "$SERVER_DOCKERFILE" "$AGENT_DOCKERFILE"; do
  [ -f "$f" ] || fail "missing file: $f"
done

mise_restic="$(read_mise_version)"
srv_restic="$(read_dockerfile_restic_version "$SERVER_DOCKERFILE")"
agt_restic="$(read_dockerfile_restic_version "$AGENT_DOCKERFILE")"

[ -n "$mise_restic" ] || fail "could not parse restic from $MISE_FILE"
[ -n "$srv_restic" ] || fail "could not parse RESTIC_VERSION from $SERVER_DOCKERFILE"
[ -n "$agt_restic" ] || fail "could not parse RESTIC_VERSION from $AGENT_DOCKERFILE"

status=0
assert_eq() {
  local label="$1" got="$2" want="$3"
  if [ "$got" != "$want" ]; then
    echo "check-version-sync: FAIL: $label mismatch (got '$got', want '$want')" >&2
    status=1
  fi
}

assert_eq "Dockerfile.server RESTIC_VERSION vs mise.toml" "$srv_restic" "$mise_restic"
assert_eq "Dockerfile.agent RESTIC_VERSION vs mise.toml" "$agt_restic" "$mise_restic"

if [ "$status" -ne 0 ]; then
  echo "check-version-sync: update versions together (and Dockerfile image digests)." >&2
  exit 1
fi

echo "check-version-sync: OK (restic=$mise_restic)"
