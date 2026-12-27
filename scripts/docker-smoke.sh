#!/usr/bin/env bash
# Black-box Docker smoke test for drey-server and drey-agent images.
#
# Builds both images for the local architecture (override with PLATFORM), reports
# image sizes (warning if drey-server exceeds SERVER_SIZE_LIMIT_MIB, default
# 140 MiB; measured 133.5 MiB after switching to official getsops/sops/v3 SDK), starts a real server container
# with an isolated data volume and random published port, verifies HEALTHCHECK,
# pinned restic version, and absence of sops/age/age-keygen/git, runs an offline
# in-container HTTPS + PAT GitOps sync smoke test against SOPS+age encrypted
# YAML (including wrong-key sanitized failure), then checks the minimal agent
# image. All containers, volumes and temporary files are cleaned up.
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
need go
need git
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
SERVER_SIZE_LIMIT_MIB="${SERVER_SIZE_LIMIT_MIB:-140}"
AGENT_SIZE_SOFT_LIMIT_MIB="${AGENT_SIZE_SOFT_LIMIT_MIB:-80}"

read_dockerfile_restic_version() {
  local file="$1"
  sed -n 's/^[[:space:]]*FROM[[:space:]]\{1,\}restic\/restic:\([^@[:space:]]*\).*/\1/p' "$file" | head -n 1 | tr -d '\r'
}

RESTIC_VERSION="$(read_dockerfile_restic_version Dockerfile.server)"
AGENT_RESTIC_VERSION="$(read_dockerfile_restic_version Dockerfile.agent)"

[ -n "$RESTIC_VERSION" ] || fail "could not read RESTIC_VERSION from Dockerfile.server"
[ -n "$AGENT_RESTIC_VERSION" ] || fail "could not read RESTIC_VERSION from Dockerfile.agent"
[ "$RESTIC_VERSION" = "$AGENT_RESTIC_VERSION" ] || \
  fail "restic version mismatch: Dockerfile.server=$RESTIC_VERSION Dockerfile.agent=$AGENT_RESTIC_VERSION"

suffix="$$"
auto_server_container="drey-smoke-autogen-${suffix}"
auto_data_volume="drey-smoke-autogen-data-${suffix}"
server_container="drey-smoke-server-${suffix}"
data_volume="drey-smoke-data-${suffix}"
tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/drey-docker-smoke.XXXXXX")"
dockersmoke_bin="${tmp_dir}/dockersmoke"
auto_secrets_active=0
smoke_started=0

cleanup() {
  status=$?
  if [ "$status" -ne 0 ] && docker container inspect "$auto_server_container" >/dev/null 2>&1; then
    if [ "$auto_secrets_active" -eq 0 ]; then
      echo "=== drey-server auto-gen container logs (failure diagnostics) ===" >&2
      docker logs "$auto_server_container" >&2 || true
    else
      auto_diag="$(docker inspect -f 'status={{.State.Status}} exit_code={{.State.ExitCode}} health={{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$auto_server_container" 2>/dev/null || echo 'inspect-unavailable')"
      echo "docker-smoke: skipping auto-gen container log dump after secret/credential phase (${auto_diag}) to avoid echoing potential secret leaks" >&2
    fi
  fi
  if [ "$status" -ne 0 ] && docker container inspect "$server_container" >/dev/null 2>&1; then
    if [ "$smoke_started" -eq 0 ]; then
      echo "=== drey-server container logs (failure diagnostics) ===" >&2
      docker logs "$server_container" >&2 || true
    else
      echo "docker-smoke: skipping container log dump for post-bundle failure to avoid echoing potential secret leaks" >&2
    fi
  fi
  docker rm -f "$auto_server_container" "$server_container" >/dev/null 2>&1 || true
  docker volume rm "$auto_data_volume" "$data_volume" >/dev/null 2>&1 || true
  rm -rf "$tmp_dir"
  exit "$status"
}
trap cleanup EXIT

# Generate an ephemeral encryption key file so no secret appears in argv or logs.
mkdir -p "$tmp_dir"
(
  umask 077
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32 > "$tmp_dir/encryption_key"
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n' > "$tmp_dir/encryption_key"
  fi
  printf '\n' >> "$tmp_dir/encryption_key"
  chmod 600 "$tmp_dir/encryption_key"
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
echo "==> Image sizes: ${SERVER_IMAGE}=${server_size} (soft limit <= ${SERVER_SIZE_LIMIT_MIB} MiB), ${AGENT_IMAGE}=${agent_size} (soft limit <= ${AGENT_SIZE_SOFT_LIMIT_MIB} MiB)"
warn_if_oversized "$SERVER_IMAGE" "$server_size_bytes" "$SERVER_SIZE_LIMIT_MIB"
warn_if_oversized "$AGENT_IMAGE" "$agent_size_bytes" "$AGENT_SIZE_SOFT_LIMIT_MIB"

assert_image_env "$SERVER_IMAGE" "DREY_LISTEN_ADDR=:8000"
assert_image_env "$SERVER_IMAGE" "DREY_DATA_DIR=/data"
assert_image_env "$SERVER_IMAGE" "DREY_LOG_LEVEL=info"
assert_image_env "$AGENT_IMAGE" "DREY_LOG_LEVEL=info"

echo "==> Verifying invalid DREY_ENCRYPTION_KEY placeholder is rejected"
if bad_key_out="$(docker run --rm --platform "$PLATFORM" -e DREY_ENCRYPTION_KEY=CHANGE_ME "$SERVER_IMAGE" 2>&1)"; then
  fail "server accepted invalid DREY_ENCRYPTION_KEY placeholder CHANGE_ME"
fi
printf '%s\n' "$bad_key_out" | grep -Fq "DREY_ENCRYPTION_KEY" || \
  fail "unexpected error for invalid DREY_ENCRYPTION_KEY placeholder: $bad_key_out"
printf '%s\n' "$bad_key_out" | grep -Fq "invalid" || \
  fail "unexpected error for invalid DREY_ENCRYPTION_KEY placeholder: $bad_key_out"
if printf '%s\n' "$bad_key_out" | grep -Fq "CHANGE_ME"; then
  fail "error output echoed raw placeholder value CHANGE_ME"
fi

echo "==> Verifying zero-ENV fresh start auto-generates /data/encryption.key (0600) and reuses it on restart"
docker volume create "$auto_data_volume" >/dev/null
docker run -d \
  --name "$auto_server_container" \
  --platform "$PLATFORM" \
  -p 127.0.0.1::8000 \
  -v "${auto_data_volume}:/data" \
  -e DREY_LISTEN_ADDR=:8000 \
  -e DREY_DATA_DIR=/data \
  -e DREY_LOG_LEVEL=info \
  -e DREY_LOG_FORMAT=text \
  "$SERVER_IMAGE" >/dev/null

auto_published="$(docker port "$auto_server_container" 8000/tcp | head -n 1 || true)"
[ -n "$auto_published" ] || fail "auto-gen server container did not publish port 8000"

auto_ready=0
deadline=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
  if docker exec "$auto_server_container" drey-server healthcheck >/dev/null 2>&1; then
    auto_ready=1
    break
  fi
  if [ "$(docker inspect -f '{{.State.Running}}' "$auto_server_container")" != "true" ]; then
    fail "auto-gen server container exited before becoming healthy"
  fi
  sleep 1
done
[ "$auto_ready" -eq 1 ] || fail "auto-gen server did not answer /healthz within 90s"

key_perm="$(docker exec "$auto_server_container" stat -c '%a' /data/encryption.key)"
[ "$key_perm" = "600" ] || fail "/data/encryption.key mode = '${key_perm}', want 600"
key_bytes="$(docker exec "$auto_server_container" wc -c /data/encryption.key | awk '{print $1}')"
[ "$key_bytes" = "65" ] || fail "/data/encryption.key size = '${key_bytes}', want 65 (64 hex + newline)"
docker exec "$auto_server_container" sh -c 'tr -d "\n" < /data/encryption.key | grep -Eq "^[0-9a-f]{64}$"' || \
  fail "/data/encryption.key is not 64 lowercase hex characters"
key_sha_before="$(docker exec "$auto_server_container" sha256sum /data/encryption.key | awk '{print $1}')"
auto_key_val="$(docker exec "$auto_server_container" cat /data/encryption.key | tr -d '\r\n')"
[ "${#auto_key_val}" -eq 64 ] || fail "failed to read 64-hex key for log leak check"

auto_logs_1="$(docker logs "$auto_server_container" 2>&1)"
printf '%s\n' "$auto_logs_1" | grep -Fq "key_source=auto_generated" || \
  fail "first-start logs missing key_source=auto_generated"
fp_before="$(printf '%s\n' "$auto_logs_1" | sed -n 's/.*key_fingerprint=\([0-9a-f]\{1,\}\).*/\1/p' | head -n 1)"
[ -n "$fp_before" ] || fail "first-start logs missing key_fingerprint"

# From this point onward the container holds the auto-generated key and
# ephemeral test credentials, so failure cleanup suppresses raw log dumps.
auto_secrets_active=1

# Verify out-of-the-box HTTP reachability (/api/v1/state), /api/v1/auth/setup,
# and a sealed repository password round-trip across container restart.
if ! command -v curl >/dev/null 2>&1; then
  fail "missing required command: curl"
fi
state_code="$(curl -sS -o /dev/null -w '%{http_code}' "http://${auto_published}/api/v1/state")"
[ "$state_code" = "200" ] || fail "GET /api/v1/state on fresh auto-gen server returned HTTP ${state_code}, want 200"

auto_cookies="${tmp_dir}/auto.cookies"
auto_setup_json="${tmp_dir}/auto-setup.json"
auto_repo_json="${tmp_dir}/auto-repo.json"
(
  umask 077
  if command -v openssl >/dev/null 2>&1; then
    auto_owner_pw="$(openssl rand -hex 16)"
    auto_repo_pw="$(openssl rand -hex 16)"
  else
    auto_owner_pw="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
    auto_repo_pw="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  fi
  printf '{"username":"smoke-owner","password":"%s"}\n' "$auto_owner_pw" > "$auto_setup_json"
  printf '{"name":"smoke-autogen-repo","type":"local","location":"/data/restic-repos/autogen-check","origin":"init","password":"%s"}\n' "$auto_repo_pw" > "$auto_repo_json"
  printf '%s' "$auto_owner_pw" > "${tmp_dir}/auto-owner-pw"
  printf '%s' "$auto_repo_pw" > "${tmp_dir}/auto-repo-pw"
)
auto_owner_pw="$(cat "${tmp_dir}/auto-owner-pw")"
auto_repo_pw="$(cat "${tmp_dir}/auto-repo-pw")"

setup_code="$(curl -sS -c "$auto_cookies" -H 'Content-Type: application/json' \
  --data-binary "@${auto_setup_json}" -o "${tmp_dir}/auto-setup-resp.json" -w '%{http_code}' \
  "http://${auto_published}/api/v1/auth/setup")"
[ "$setup_code" = "200" ] || fail "POST /api/v1/auth/setup on auto-gen server returned HTTP ${setup_code}, want 200"

create_repo_code="$(curl -sS -b "$auto_cookies" -H 'Content-Type: application/json' \
  --data-binary "@${auto_repo_json}" -o "${tmp_dir}/auto-repo-resp.json" -w '%{http_code}' \
  "http://${auto_published}/api/v1/repos")"
[ "$create_repo_code" = "201" ] || fail "POST /api/v1/repos on auto-gen server returned HTTP ${create_repo_code}, want 201"
if grep -Fq -- "$auto_repo_pw" "${tmp_dir}/auto-repo-resp.json"; then
  fail "POST /api/v1/repos response leaked repository password"
fi
auto_repo_id="$(sed -n 's/.*"id":"\([^"]*\)".*/\1/p' "${tmp_dir}/auto-repo-resp.json" | head -n 1)"
[ -n "$auto_repo_id" ] || fail "could not parse auto-gen repository id"

check_before_code="$(curl -sS -b "$auto_cookies" -H 'Content-Type: application/json' \
  -d '{"subset":"10%"}' -o "${tmp_dir}/auto-check-1.json" -w '%{http_code}' \
  "http://${auto_published}/api/v1/repos/${auto_repo_id}/check")"
[ "$check_before_code" = "200" ] || fail "pre-restart repo check returned HTTP ${check_before_code}, want 200"
grep -Fq '"status":"completed"' "${tmp_dir}/auto-check-1.json" || \
  fail "pre-restart repo check did not complete"
if grep -Fq -- "$auto_repo_pw" "${tmp_dir}/auto-check-1.json"; then
  fail "pre-restart repo check leaked repository password"
fi

# Restart same container and verify exact key reuse + sealed secret decryption.
restart_since="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
docker restart "$auto_server_container" >/dev/null
auto_ready=0
deadline=$(( $(date +%s) + 90 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
  if docker exec "$auto_server_container" drey-server healthcheck >/dev/null 2>&1; then
    auto_ready=1
    break
  fi
  sleep 1
done
[ "$auto_ready" -eq 1 ] || fail "auto-gen server did not recover after restart within 90s"

auto_published_after="$(docker port "$auto_server_container" 8000/tcp | head -n 1 || true)"
[ -n "$auto_published_after" ] || fail "auto-gen server container did not publish port 8000 after restart"

key_sha_after="$(docker exec "$auto_server_container" sha256sum /data/encryption.key | awk '{print $1}')"
[ "$key_sha_before" = "$key_sha_after" ] || fail "/data/encryption.key changed across restart"
auto_logs_2="$(docker logs --since "$restart_since" "$auto_server_container" 2>&1)"
printf '%s\n' "$auto_logs_2" | grep -Fq "key_source=data_dir_file" || \
  fail "restart logs missing key_source=data_dir_file"
fp_after="$(printf '%s\n' "$auto_logs_2" | sed -n 's/.*key_fingerprint=\([0-9a-f]\{1,\}\).*/\1/p' | head -n 1)"
[ "$fp_before" = "$fp_after" ] || fail "key_fingerprint changed across restart (${fp_before} != ${fp_after})"

check_after_code="$(curl -sS -b "$auto_cookies" -H 'Content-Type: application/json' \
  -d '{"subset":"10%"}' -o "${tmp_dir}/auto-check-2.json" -w '%{http_code}' \
  "http://${auto_published_after}/api/v1/repos/${auto_repo_id}/check")"
[ "$check_after_code" = "200" ] || fail "post-restart repo check returned HTTP ${check_after_code}, want 200"
grep -Fq '"status":"completed"' "${tmp_dir}/auto-check-2.json" || \
  fail "post-restart repo check did not complete"
if grep -Fq -- "$auto_repo_pw" "${tmp_dir}/auto-check-2.json"; then
  fail "post-restart repo check leaked repository password"
fi

# Capture full lifetime logs after all HTTP steps (setup, repo creation,
# pre-restart check, restart, post-restart check) and assert zero leakage.
auto_logs_final="$(docker logs "$auto_server_container" 2>&1)"
if printf '%s\n' "$auto_logs_final" | grep -Fq -- "$auto_key_val"; then
  fail "auto-gen container logs leaked plaintext encryption key"
fi
if printf '%s\n' "$auto_logs_final" | grep -Fq -- "$auto_repo_pw"; then
  fail "auto-gen container logs leaked repository password"
fi
if printf '%s\n' "$auto_logs_final" | grep -Fq -- "$auto_owner_pw"; then
  fail "auto-gen container logs leaked owner password"
fi
unset auto_key_val auto_owner_pw auto_repo_pw auto_logs_1 auto_logs_2 auto_logs_final
rm -f "${tmp_dir}/auto-owner-pw" "${tmp_dir}/auto-repo-pw" "${tmp_dir}/auto-setup.json" "${tmp_dir}/auto-repo.json" "${tmp_dir}/auto.cookies"
echo "  auto-gen OK: mode=600, bytes=65, key_source=auto_generated -> data_dir_file, fingerprint=${fp_before} (stable), setup+sealed_roundtrip=ok, log_leak_check=ok"
docker rm -f "$auto_server_container" >/dev/null 2>&1 || true
docker volume rm "$auto_data_volume" >/dev/null 2>&1 || true

echo "==> Building dockersmoke helper and generating ephemeral CA"
go build -o "$dockersmoke_bin" ./test/dockersmoke
"$dockersmoke_bin" -init-ca "${tmp_dir}/ca"

docker volume create "$data_volume" >/dev/null
docker run -d \
  --name "$server_container" \
  --platform "$PLATFORM" \
  --add-host host.docker.internal:host-gateway \
  -p 127.0.0.1::8000 \
  -v "${data_volume}:/data" \
  -v "${tmp_dir}/encryption_key:/run/secrets/drey_encryption_key:ro" \
  -v "${tmp_dir}/ca/ca.crt:/etc/ssl/certs/drey-smoke-ca.crt:ro" \
  -e SSL_CERT_FILE=/etc/ssl/certs/drey-smoke-ca.crt \
  -e DREY_LISTEN_ADDR=:8000 \
  -e DREY_DATA_DIR=/data \
  -e DREY_LOG_LEVEL=info \
  -e TZ=Asia/Shanghai \
  -e DREY_ENCRYPTION_KEY_FILE=/run/secrets/drey_encryption_key \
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

echo "==> Verifying drey-server runtime tools (positive + negative assertions)"
server_version_out="$(docker exec "$server_container" drey-server --version)"
[ "$server_version_out" = "drey-server ${VERSION}" ] || \
  fail "drey-server --version = '${server_version_out}', want 'drey-server ${VERSION}'"
restic_out="$(docker exec "$server_container" restic version)"
printf '%s\n' "$restic_out" | grep -Fq "restic ${RESTIC_VERSION}" || \
  fail "restic version mismatch: want ${RESTIC_VERSION}, got: $restic_out"
docker exec "$server_container" sh -c \
  'for bin in sops age age-keygen git; do
     if command -v "$bin" >/dev/null 2>&1; then
       echo "unexpected binary in server image: $bin" >&2
       exit 1
     fi
   done' || fail "server image contains forbidden tools (sops/age/age-keygen/git)"
printf '  %s\n' "$server_version_out" "$restic_out"
echo "  negative check OK: sops, age, age-keygen, git absent"

echo "==> Running in-container HTTPS + PAT encrypted SOPS+age bundle smoke"
smoke_started=1
"$dockersmoke_bin" -run \
  -base-url "http://${published}" \
  -container "$server_container" \
  -ca-dir "${tmp_dir}/ca" \
  -testdata "test/smoke/testdata"

echo "==> Verifying drey-agent image (positive + negative assertions)"
agent_version_out="$(docker run --rm --platform "$PLATFORM" "$AGENT_IMAGE" --version)"
[ "$agent_version_out" = "drey-agent ${VERSION}" ] || \
  fail "drey-agent --version = '${agent_version_out}', want 'drey-agent ${VERSION}'"
agent_restic_out="$(docker run --rm --platform "$PLATFORM" --entrypoint restic "$AGENT_IMAGE" version)"
printf '%s\n' "$agent_restic_out" | grep -Fq "restic ${RESTIC_VERSION}" || \
  fail "agent restic version mismatch: want ${RESTIC_VERSION}, got: $agent_restic_out"
docker run --rm --platform "$PLATFORM" --entrypoint sh "$AGENT_IMAGE" -c \
  'for bin in git sops age age-keygen; do
     if command -v "$bin" >/dev/null 2>&1; then
       echo "unexpected binary in agent image: $bin" >&2
       exit 1
     fi
   done' || fail "agent image contains forbidden tools (git/sops/age/age-keygen)"
printf '  %s\n' "$agent_version_out" "$agent_restic_out"
echo "  negative check OK: git, sops, age, age-keygen absent"

echo "docker-smoke: PASS (platform=${PLATFORM}, server=${server_size}, server_soft_limit=${SERVER_SIZE_LIMIT_MIB} MiB, agent=${agent_size}, build=${server_build_s}s+${agent_build_s}s, restic=${RESTIC_VERSION}, autogen=ok, restart=ok)"
