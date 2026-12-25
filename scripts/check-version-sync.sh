#!/usr/bin/env bash
# Verifies that pinned external tool versions stay aligned across mise.toml,
# Dockerfile.server, Dockerfile.agent and .github/workflows/ci.yml (issue #226).
set -euo pipefail

MISE_FILE="${MISE_FILE:-mise.toml}"
SERVER_DOCKERFILE="${SERVER_DOCKERFILE:-Dockerfile.server}"
AGENT_DOCKERFILE="${AGENT_DOCKERFILE:-Dockerfile.agent}"
CI_WORKFLOW="${CI_WORKFLOW:-.github/workflows/ci.yml}"

fail() {
  echo "check-version-sync: FAIL: $*" >&2
  exit 1
}

read_mise_version() {
  sed -n 's/^[[:space:]]*restic[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$MISE_FILE" | head -n 1 | tr -d '\r'
}

read_dockerfile_arg() {
  local file="$1" name="$2"
  sed -n "s/^[[:space:]]*ARG[[:space:]]\{1,\}${name}=\([^[:space:]]*\).*/\1/p" "$file" | head -n 1 | tr -d '\r'
}

read_ci_env() {
  local name="$1"
  sed -n "s/^[[:space:]]*${name}:[[:space:]]*['\"]\?\([^'\"[:space:]]*\)['\"]\?.*/\1/p" "$CI_WORKFLOW" | head -n 1 | tr -d '\r'
}

for f in "$MISE_FILE" "$SERVER_DOCKERFILE" "$AGENT_DOCKERFILE" "$CI_WORKFLOW"; do
  [ -f "$f" ] || fail "missing file: $f"
done

mise_restic="$(read_mise_version)"
srv_restic="$(read_dockerfile_arg "$SERVER_DOCKERFILE" RESTIC_VERSION)"
srv_sops="$(read_dockerfile_arg "$SERVER_DOCKERFILE" SOPS_VERSION)"
srv_age="$(read_dockerfile_arg "$SERVER_DOCKERFILE" AGE_VERSION)"
agt_restic="$(read_dockerfile_arg "$AGENT_DOCKERFILE" RESTIC_VERSION)"
ci_restic="$(read_ci_env RESTIC_VERSION)"
ci_sops="$(read_ci_env SOPS_VERSION)"
ci_age="$(read_ci_env AGE_VERSION)"

[ -n "$mise_restic" ] || fail "could not parse restic from $MISE_FILE"
[ -n "$srv_restic" ] || fail "could not parse RESTIC_VERSION from $SERVER_DOCKERFILE"
[ -n "$srv_sops" ] || fail "could not parse SOPS_VERSION from $SERVER_DOCKERFILE"
[ -n "$srv_age" ] || fail "could not parse AGE_VERSION from $SERVER_DOCKERFILE"
[ -n "$agt_restic" ] || fail "could not parse RESTIC_VERSION from $AGENT_DOCKERFILE"
[ -n "$ci_restic" ] || fail "could not parse RESTIC_VERSION from $CI_WORKFLOW"
[ -n "$ci_sops" ] || fail "could not parse SOPS_VERSION from $CI_WORKFLOW"
[ -n "$ci_age" ] || fail "could not parse AGE_VERSION from $CI_WORKFLOW"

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
assert_eq "ci.yml RESTIC_VERSION vs mise.toml" "$ci_restic" "$mise_restic"
assert_eq "ci.yml SOPS_VERSION vs Dockerfile.server" "$ci_sops" "$srv_sops"
assert_eq "ci.yml AGE_VERSION vs Dockerfile.server" "$ci_age" "$srv_age"

if [ "$status" -ne 0 ]; then
  echo "check-version-sync: update versions together (and Dockerfile SHA-256 pins)." >&2
  exit 1
fi

echo "check-version-sync: OK (restic=$mise_restic, sops=$srv_sops, age=$srv_age)"
