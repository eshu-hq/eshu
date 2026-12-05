#!/usr/bin/env bash
# Run go/coreserve's DSN-gated live consumer tests on one owned PostgreSQL 18
# fixture bootstrapped by core at the go.mod-pinned parent commit, then, on
# the same fixture, core's admin mutation least-privilege proofs from this
# checkout (go/internal/core/admin/mutation, which creates, bootstraps, and
# drops its own disposable databases through the /postgres admin DSN). The
# phases run serially and the second runs only after the first passes.
# Every test in each package runs; the accounting fails closed on any skip,
# any fail, or any Test*Live without exactly one pass.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
checker="${root}/scripts/lib/coreserve_live_consumer.py"
module_dir="${root}/go/coreserve"
mutation_dir="${root}/go/internal/core/admin/mutation"
die() { printf 'coreserve-live-consumer: %s\n' "$*" >&2; exit 1; }

[[ $# -eq 1 ]] || die 'usage: run-coreserve-live-consumer.sh FIXTURE_ID'
fixture_id="$1"
[[ "${fixture_id}" =~ ^[A-Za-z0-9][A-Za-z0-9_-]{0,55}$ ]] || die 'invalid fixture ID'
for variable in $(compgen -e); do
  [[ "${variable}" != PG* ]] || die "inherited PG* environment (${variable}) is unsafe for the owned fixture tests"
done
for command in docker go python3 openssl; do
  command -v "${command}" >/dev/null 2>&1 || die "${command} is required"
done

# The image digest has one source of truth: the postgres-alpine row of
# specs/ci-images.v1.json, read through the shared CI pin helper.
pins="$(python3 -I "${root}/scripts/lib/ci_image_pins.py" "${root}/specs/ci-images.v1.json")" ||
  die 'cannot read CI image pins'
image=''
while IFS= read -r pin; do
  [[ "${pin}" != POSTGRES_IMAGE=* ]] || image="${pin#POSTGRES_IMAGE=}"
done <<<"${pins}"
[[ "${image}" =~ ^ghcr\.io/eshu-hq/ci-postgres-alpine@sha256:[0-9a-f]{64}$ ]] ||
  die "PostgreSQL image is not the digest-pinned owned mirror: ${image:-<none>}"
python3 -I "${checker}" expected "${module_dir}" >/dev/null || die 'live test inventory is invalid'
python3 -I "${checker}" expected "${mutation_dir}" admin-mutation >/dev/null ||
  die 'admin mutation live test inventory is invalid'

name="eshu-coreserve-live-consumer-${fixture_id}"
docker inspect "${name}" >/dev/null 2>&1 && die "fixture container ${name} already exists"
container_token="$(openssl rand -hex 16)" || die 'cannot generate fixture ownership token'
[[ "${container_token}" =~ ^[0-9a-f]{32}$ ]] || die 'fixture ownership token is invalid'
# TCP clients authenticate with scram (the image default once a password is
# set): TestBoundedConnectorLive proves a wrong password is refused, so the
# fixture must never use trust auth.
password="$(openssl rand -hex 16)" || die 'cannot generate fixture password'
[[ "${password}" =~ ^[0-9a-f]{32}$ ]] || die 'fixture password is invalid'
# On GitHub Actions the password is masked before anything can print it.
[[ -z "${GITHUB_ACTIONS:-}" ]] || printf '::add-mask::%s\n' "${password}"
scratch="$(mktemp -d)"
started=0
cleanup() {
  rm -rf "${scratch}"
  if [[ "${started}" -eq 1 ]] && docker inspect "${name}" >/dev/null 2>&1; then
    local owner id token container_id
    owner="$(docker inspect --format '{{index .Config.Labels "eshu.fixture"}}' "${name}" 2>/dev/null)" ||
      die "cannot inspect fixture ownership for ${name}"
    id="$(docker inspect --format '{{index .Config.Labels "eshu.fixture-id"}}' "${name}" 2>/dev/null)" ||
      die "cannot inspect fixture ID for ${name}"
    token="$(docker inspect --format '{{index .Config.Labels "eshu.fixture-token"}}' "${name}" 2>/dev/null)" ||
      die "cannot inspect fixture ownership token for ${name}"
    container_id="$(docker inspect --format '{{.Id}}' "${name}" 2>/dev/null)" ||
      die "cannot inspect fixture container ID for ${name}"
    [[ "${owner}" == coreserve-live-consumer && "${id}" == "${fixture_id}" && "${token}" == "${container_token}" ]] ||
      die "refusing to remove unowned container ${name}"
    [[ "${container_id}" =~ ^[0-9a-f]{64}$ ]] || die "invalid fixture container ID for ${name}"
    docker rm -f "${container_id}" >/dev/null || die "cannot remove ${name}"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

start_seconds="${SECONDS}"
pulled=0
for attempt in 1 2 3; do
  if docker pull "${image}" >"${scratch}/pull.log" 2>&1; then
    pulled=1
    break
  fi
  [[ "${attempt}" -eq 3 ]] || sleep "$((attempt * 5))"
done
if [[ "${pulled}" -ne 1 ]]; then
  tail -n 5 "${scratch}/pull.log" >&2
  die "cannot pull ${image} after 3 attempts"
fi

# The password reaches the container through a 0600 env file in the scratch
# dir (removed by cleanup), never as a -e argument that ps and the CI log
# would show.
env_file="${scratch}/postgres.env"
(umask 077 && printf 'POSTGRES_PASSWORD=%s\n' "${password}" >"${env_file}") ||
  die 'cannot write the fixture password env file'
chmod 600 "${env_file}" || die 'cannot restrict the fixture password env file'

# PostgreSQL 18 keeps its data under /var/lib/postgresql; a tmpfs avoids an
# anonymous volume, and the owned container is always removed.
started=1
docker run -d --name "${name}" \
  --label 'eshu.fixture=coreserve-live-consumer' \
  --label "eshu.fixture-id=${fixture_id}" \
  --label "eshu.fixture-token=${container_token}" \
  --tmpfs '/var/lib/postgresql:rw,size=1g' \
  -p '127.0.0.1::5432' \
  --env-file "${env_file}" \
  "${image}" >/dev/null || die 'cannot start owned PostgreSQL fixture'
# Probe over TCP: the image's init-time server listens on the socket only,
# so a TCP answer means the final server is up, not the init pass.
ready=0
for ((attempt = 0; attempt < 60; attempt++)); do
  if docker exec -u postgres "${name}" pg_isready -h 127.0.0.1 -U postgres -d postgres >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
[[ "${ready}" -eq 1 ]] || die 'PostgreSQL fixture did not become ready'
port_line="$(docker port "${name}" 5432/tcp)" || die 'fixture port is unavailable'
[[ "${port_line}" =~ ^127\.0\.0\.1:([1-9][0-9]{0,4})$ ]] || die 'fixture port is not loopback-only'
port="${BASH_REMATCH[1]}"
((port <= 65535)) || die 'fixture port is out of range'
version="$(docker exec -u postgres "${name}" psql -X -Atq -v ON_ERROR_STOP=1 -U postgres -d postgres -F '|' \
  -c "SELECT current_setting('server_version_num'), current_setting('server_version')")" ||
  die 'fixture version query failed'
[[ "${version}" =~ ^18[0-9]{4}\|(18\.[0-9]+)$ ]] || die "fixture is not PostgreSQL 18: ${version}"
postgres_version="${BASH_REMATCH[1]}"
docker exec -u postgres "${name}" psql -X -v ON_ERROR_STOP=1 -U postgres -d postgres \
  -c 'CREATE DATABASE eshu_coreserve_live' >/dev/null || die 'cannot create the fresh fixture database'

dsn="postgres://postgres:${password}@127.0.0.1:${port}/eshu_coreserve_live?sslmode=disable"
parent="$(cd "${module_dir}" && GOWORK=off GOFLAGS=-mod=readonly \
  go list -m -f '{{.Version}}' github.com/eshu-hq/eshu/go)" || die 'cannot resolve the pinned parent module'
[[ "${parent}" =~ ^v[0-9A-Za-z.+-]+$ ]] || die "pinned parent version is invalid: ${parent}"
if ! (cd "${module_dir}" && ESHU_POSTGRES_DSN="${dsn}" GOWORK=off GOFLAGS=-mod=readonly \
  go run ./internal/corebootstrap -disposable) >"${scratch}/bootstrap.log" 2>&1 </dev/null; then
  tail -n 30 "${scratch}/bootstrap.log" >&2
  die 'core bootstrap at the pinned parent failed'
fi
migrations="$(docker exec -u postgres "${name}" psql -X -Atq -v ON_ERROR_STOP=1 -U postgres -d eshu_coreserve_live \
  -c 'SELECT count(*) FROM eshu_schema_migrations')" || die 'cannot count eshu_schema_migrations rows'
[[ "${migrations}" =~ ^[1-9][0-9]*$ ]] || die "eshu_schema_migrations holds no rows after bootstrap: ${migrations}"

# live_phase LANE LABEL DIR DSN TIMEOUT TARGET: runs one package's go test
# -json on the fixture from DIR and accounts its events against the lane's
# expected set in the package directory DIR/TARGET; sets passed or dies.
live_phase() {
  local lane="$1" label="$2" dir="$3" phase_dsn="$4" timeout="$5" target="$6"
  local events="${scratch}/${lane}-events.jsonl" stderr="${scratch}/${lane}-stderr" test_status event_status
  if (cd "${dir}" && ESHU_POSTGRES_DSN="${phase_dsn}" ESHU_POSTGRES_DISPOSABLE=1 GOWORK=off GOFLAGS=-mod=readonly \
    go test -json -count=1 "-timeout=${timeout}" "${target}") >"${events}" 2>"${stderr}" </dev/null; then
    test_status=0
  else
    test_status=$?
  fi
  if passed="$(python3 -I "${checker}" verify-events "${events}" "${dir}/${target}" "${lane}")"; then
    event_status=0
  else
    event_status=$?
  fi
  if [[ "${test_status}" -ne 0 || "${event_status}" -ne 0 ]]; then
    sed -n '1,30p' "${stderr}" >&2
    # The failed and unfinished tests' own output, not the stream's tail: a
    # chatty passing test after the failure would push it out of any tail.
    python3 -I "${checker}" failure-output "${events}" >&2 ||
      tail -n 30 "${events}" | cut -c 1-300 >&2
    die "${label}go test exited ${test_status}; event accounting exited ${event_status}"
  fi
}

passed=''
live_phase coreserve '' "${module_dir}" "${dsn}" 4m .
printf 'coreserve-live-consumer: %s live tests passed, 0 skipped, parent=%s, migrations=%s, postgres=%s, elapsed=%ss\n' \
  "${passed}" "${parent}" "${migrations}" "${postgres_version}" "$((SECONDS - start_seconds))"

# The admin mutation proofs take the cluster's administrative DSN: the
# package refuses any other database, then creates its own template0
# database, applies this checkout's bootstrap, and force-drops it. It needs
# no runner bootstrap and leaves the coreserve database untouched.
mutation_seconds="${SECONDS}"
admin_dsn="postgres://postgres:${password}@127.0.0.1:${port}/postgres?sslmode=disable"
live_phase admin-mutation 'admin mutation: ' "${root}/go" "${admin_dsn}" 8m ./internal/core/admin/mutation/
printf 'admin-mutation-live: %s live tests passed, 0 skipped, postgres=%s, elapsed=%ss\n' \
  "${passed}" "${postgres_version}" "$((SECONDS - mutation_seconds))"
