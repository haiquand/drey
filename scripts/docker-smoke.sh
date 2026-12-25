#!/usr/bin/env bash
# Black-box Docker smoke test for drey-server and drey-agent images.
#
# Builds both images for the local architecture (override with PLATFORM), starts
# a real server container with an isolated data volume and random published
# port, verifies the image HEALTHCHECK and pinned tools, then checks the minimal
# agent image. All containers, volumes and temporary files are cleaned up.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

fail() {
  echo "docker-smoke: FAIL: $*" >&2
  exit 1
}

need() {
  command -v "$1" >/dev/null 2>&1 || fail "missing required command: $1"
}

need docker
need sed
need awk
need grep

host_arch="$(uname -m)"
case "$host_arch" in
  x86_64|amd64) default_arch="amd64" ;;
  aarch64|arm64) default_arch="arm64" ;;
  *) fail "unsupported host architecture '$host_arch'; set PLATFORM=linux/amd64 or linux/arm64" ;;
esac
PLATFORM="${PLATFORM:-linux/${default_arch}}"

case "$PLATFORM" in
  linux/amd64|linux/arm64) ;;
  *) fail "PLATFORM must be linux/amd64 or linux/arm64 (got '$PLATFORM')" ;;
esac

VERSION="${VERSION:-0.0.0-smoke}"
COMMIT="${COMMIT:-$(git rev-parse --short HEAD 2>/dev/null || echo smoke)}"
SERVER_IMAGE="${SERVER_IMAGE:-drey-server:smoke}"
AGENT_IMAGE="${AGENT_IMAGE:-drey-agent:smoke}"

read_dockerfile_arg() {
  local file="$1" name="$2"
  sed -n "s/^[[:space:]]*ARG[[:space:]]\{1,\}${name}=//p" "$file" | head -n 1 | tr -d '\r'
}

RESTIC_VERSION="$(read_dockerfile_arg Dockerfile.server RESTIC_VERSION)"
SOPS_VERSION="$(read_dockerfile_arg Dockerfile.server SOPS_VERSION)"
AGE_VERSION="$(read_dockerfile_arg Dockerfile.server AGE_VERSION)"
AGENT_RESTIC_VERSION="$(read_dockerfile_arg Dockerfile.agent RESTIC_VERSION)"

[ -n "$RESTIC_VERSION" ] || fail "could not read RESTIC_VERSION from Dockerfile.server"
[ -n "$SOPS_VERSION" ] || fail "could not read SOPS_VERSION from Dockerfile.server"
[ -n "$AGE_VERSION" ] || fail "could not read AGE_VERSION from Dockerfile.server"
[ -n "$AGENT_RESTIC_VERSION" ] || fail "could not read RESTIC_VERSION from Dockerfile.agent"
[ "$RESTIC_VERSION" = "$AGENT_RESTIC_VERSION" ] || \
  fail "restic version mismatch: Dockerfile.server=$RESTIC_VERSION Dockerfile.agent=$AGENT_RESTIC_VERSION"

suffix="$$"
server_container="drey-smoke-server-${suffix}"
data_volume="drey-smoke-data-${suffix}"
tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/drey-docker-smoke.XXXXXX")"

cleanup() {
  status=$?
  if [ "$status" -ne 0 ] && docker container inspect "$server_container" >/dev/null 2>&1; then
    echo "=== drey-server container logs (failure diagnostics) ===" >&2
    docker logs "$server_container" >&2 || true
  fi
  docker rm -f "$server_container" >/dev/null 2>&1 || true
  docker volume rm "$data_volume" >/dev/null 2>&1 || true
  rm -rf "$tmp_dir"
  exit "$status"
}
trap cleanup EXIT

# Generate an ephemeral master key file so no secret appears in argv or logs.
mkdir -p "$tmp_dir"
(
  umask 077
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32 > "$tmp_dir/master_key"
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$tmp_dir/master_key"
  fi
  printf '\n' >> "$tmp_dir/master_key"
  chmod 600 "$tmp_dir/master_key"
)

image_size_bytes() {
  docker image inspect --format '{{.Size}}' "$1"
}

format_mib() {
  awk -v b="$1" 'BEGIN { printf "%.1f MiB", b / 1048576 }'
}

warn_if_oversized() {
  local name="$1" bytes="$2" limit_mib="$3"
  local limit_bytes=$(( limit_mib * 1048576 ))
  if [ "$bytes" -gt "$limit_bytes" ]; then
    local actual
    actual="$(format_mib "$bytes")"
    if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
      echo "::warning::${name} image size ${actual} exceeds soft threshold ${limit_mib} MiB"
    else
      echo "docker-smoke: WARNING: ${name} image size ${actual} exceeds soft threshold ${limit_mib} MiB" >&2
    fi
  fi
}

assert_image_env() {
  local image="$1" expected="$2" envs
  envs="$(docker image inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$image")"
  printf '%s\n' "$envs" | grep -qx -- "$expected" || fail "$image missing ENV $expected"
}

echo "==> Building ${SERVER_IMAGE} for ${PLATFORM} (version ${VERSION}, commit ${COMMIT})"
t0="$(date +%s)"
docker buildx build --load --platform "$PLATFORM" \
  --build-arg "VERSION=${VERSION}" \
  --build-arg "COMMIT=${COMMIT}" \
  -f Dockerfile.server \
  -t "$SERVER_IMAGE" .
server_build_s=$(( $(date +%s) - t0 ))

echo "==> Building ${AGENT_IMAGE} for ${PLATFORM}"
t0="$(date +%s)"
docker buildx build --load --platform "$PLATFORM" \
  --build-arg "VERSION=${VERSION}" \
  --build-arg "COMMIT=${COMMIT}" \
  -f Dockerfile.agent \
  -t "$AGENT_IMAGE" .
agent_build_s=$(( $(date +%s) - t0 ))

server_size_bytes="$(image_size_bytes "$SERVER_IMAGE")"
agent_size_bytes="$(image_size_bytes "$AGENT_IMAGE")"
server_size="$(format_mib "$server_size_bytes")"
agent_size="$(format_mib "$agent_size_bytes")"
echo "==> Image sizes: ${SERVER_IMAGE}=${server_size}, ${AGENT_IMAGE}=${agent_size}"
warn_if_oversized "$SERVER_IMAGE" "$server_size_bytes" 220
warn_if_oversized "$AGENT_IMAGE" "$agent_size_bytes" 80

assert_image_env "$SERVER_IMAGE" "DREY_LISTEN_ADDR=:8000"
assert_image_env "$SERVER_IMAGE" "DREY_DATA_DIR=/data"
assert_image_env "$SERVER_IMAGE" "DREY_LOG_LEVEL=info"
assert_image_env "$AGENT_IMAGE" "DREY_LOG_LEVEL=info"

echo "==> Verifying invalid DREY_MASTER_KEY placeholder is rejected"
if bad_key_out="$(docker run --rm --platform "$PLATFORM" -e DREY_MASTER_KEY=CHANGE_ME "$SERVER_IMAGE" 2>&1)"; then
  fail "server accepted invalid DREY_MASTER_KEY placeholder CHANGE_ME"
fi
printf '%s\n' "$bad_key_out" | grep -Fq "invalid master key" || \
  fail "unexpected error for invalid DREY_MASTER_KEY placeholder: $bad_key_out"

docker volume create "$data_volume" >/dev/null
docker run -d \
  --name "$server_container" \
  --platform "$PLATFORM" \
  -p 127.0.0.1::8000 \
  -v "${data_volume}:/data" \
  -v "${tmp_dir}/master_key:/run/secrets/drey_master_key:ro" \
  -e DREY_LISTEN_ADDR=:8000 \
  -e DREY_DATA_DIR=/data \
  -e DREY_LOG_LEVEL=info \
  -e TZ=Asia/Shanghai \
  -e DREY_MASTER_KEY_FILE=/run/secrets/drey_master_key \
  "$SERVER_IMAGE" >/dev/null

published="$(docker port "$server_container" 8000/tcp | head -n 1 || true)"
[ -n "$published" ] || fail "server container did not publish port 8000"
echo "==> drey-server published at ${published}"

echo "==> Waiting for drey-server healthcheck ..."
ready=0
deadline=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
  if docker exec "$server_container" drey-server healthcheck >/dev/null 2>&1; then
    ready=1
    break
  fi
  if [ "$(docker inspect -f '{{.State.Running}}' "$server_container")" != "true" ]; then
    docker logs "$server_container" >&2 || true
    fail "server container exited before becoming healthy"
  fi
  sleep 1
done
[ "$ready" -eq 1 ] || fail "server did not answer /healthz within 90s"
docker exec "$server_container" drey-server healthcheck

health_status=""
deadline=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
  health_status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$server_container")"
  case "$health_status" in
    healthy) break ;;
    unhealthy)
      docker logs "$server_container" >&2 || true
      fail "server container healthcheck reported unhealthy"
      ;;
  esac
  sleep 2
done
[ "$health_status" = "healthy" ] || fail "container healthcheck did not become healthy (last status: ${health_status:-none})"
echo "==> Container HEALTHCHECK status: healthy"

echo "==> Verifying drey-server runtime tools"
server_version_out="$(docker exec "$server_container" drey-server --version)"
[ "$server_version_out" = "drey-server ${VERSION}" ] || \
  fail "drey-server --version = '${server_version_out}', want 'drey-server ${VERSION}'"
restic_out="$(docker exec "$server_container" restic version)"
sops_out="$(docker exec "$server_container" sops --version 2>/dev/null)"
age_out="$(docker exec "$server_container" age --version)"
git_out="$(docker exec "$server_container" git --version)"
docker exec "$server_container" sh -c \
  'if command -v age-keygen >/dev/null 2>&1; then
     echo "unexpected binary in server image: age-keygen" >&2
     exit 1
   fi' || fail "server image unexpectedly contains age-keygen"

printf '%s\n' "$restic_out" | grep -Fq "restic ${RESTIC_VERSION}" || \
  fail "restic version mismatch: want ${RESTIC_VERSION}, got: $restic_out"
printf '%s\n' "$sops_out" | grep -Fq "${SOPS_VERSION}" || \
  fail "sops version mismatch: want ${SOPS_VERSION}, got: $sops_out"
printf '%s\n' "$age_out" | grep -Fq "${AGE_VERSION}" || \
  fail "age version mismatch: want ${AGE_VERSION}, got: $age_out"
case "$git_out" in
  "git version "*) ;;
  *) fail "git is not runnable: $git_out" ;;
esac
printf '  %s\n' "$server_version_out" "$restic_out" "$sops_out" "$age_out" "$git_out"

echo "==> Verifying drey-agent image"
agent_version_out="$(docker run --rm --platform "$PLATFORM" "$AGENT_IMAGE" --version)"
[ "$agent_version_out" = "drey-agent ${VERSION}" ] || \
  fail "drey-agent --version = '${agent_version_out}', want 'drey-agent ${VERSION}'"
agent_restic_out="$(docker run --rm --platform "$PLATFORM" --entrypoint restic "$AGENT_IMAGE" version)"
printf '%s\n' "$agent_restic_out" | grep -Fq "restic ${RESTIC_VERSION}" || \
  fail "agent restic version mismatch: want ${RESTIC_VERSION}, got: $agent_restic_out"
docker run --rm --platform "$PLATFORM" --entrypoint sh "$AGENT_IMAGE" -c \
  'for bin in git sops age; do
     if command -v "$bin" >/dev/null 2>&1; then
       echo "unexpected binary in agent image: $bin" >&2
       exit 1
     fi
   done' || fail "agent image contains forbidden tools (git/sops/age)"
printf '  %s\n' "$agent_version_out" "$agent_restic_out"

echo "docker-smoke: PASS (platform=${PLATFORM}, server=${server_size}, agent=${agent_size}, build=${server_build_s}s+${agent_build_s}s, restic=${RESTIC_VERSION}, sops=${SOPS_VERSION}, age=${AGE_VERSION})"
