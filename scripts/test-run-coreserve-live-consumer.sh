#!/usr/bin/env bash
# Hermetic, fail-closed checks for scripts/run-coreserve-live-consumer.sh.
# Fake docker, go, openssl, and sleep on PATH; no network, no container.
set -euo pipefail

# GitHub-hosted runs set GITHUB_ACTIONS, which makes the runner print its
# ::add-mask:: line. Only the case that tests masking may see it, so every
# other case runs without it and the masked case sets it explicitly.
unset GITHUB_ACTIONS

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
runner="${root}/scripts/run-coreserve-live-consumer.sh"
scratch="$(mktemp -d)"
trap 'rm -rf "${scratch}"' EXIT
mkdir -p "${scratch}/bin"

fail() { printf 'test-run-coreserve-live-consumer: %s\n' "$*" >&2; exit 1; }

[[ -f "${runner}" ]] || fail "runner is missing: ${runner}"
# The gate is only real if go-core runs the runner unconditionally: a path
# or gate-id condition would silently drop it on the PR that changes it.
action="${root}/.github/actions/ci-go-core/action.yml"
rg -q -U '    - name: [^\n]+\n      if: \$\{\{ !cancelled\(\) \}\}\n      shell: bash\n      run: bash scripts/run-coreserve-live-consumer\.sh ' "${action}" ||
  fail 'ci-go-core does not run scripts/run-coreserve-live-consumer.sh unconditionally'
# Smoke mode skips most go-core steps, but a PR that selects this gate must
# still run this hermetic test, so the mirror step is gated on the gate id.
rg -q -U "    - name: Verify coreserve live consumer runner test mirror\n      if: \\$\\{\\{ !cancelled\\(\\) && \\(inputs\\.mode != 'smoke' \\|\\| contains\\(fromJSON\\(inputs\\.gates\\), 'coreserve-live-consumer'\\)\\) \\}\\}\n" "${action}" ||
  fail 'ci-go-core does not run this hermetic test when the gate list includes coreserve-live-consumer in smoke mode'
cp "${root}/scripts/testdata/coreserve-live-consumer-fake-docker.sh" "${scratch}/bin/docker"
cp "${root}/scripts/testdata/coreserve-live-consumer-fake-go.sh" "${scratch}/bin/go"
# The first call is the container ownership token (public: it is a label on
# the argv); the second is the password, which must stay secret.
# shellcheck disable=SC2016  # the fake openssl body expands at its own run time
printf '%s\n' '#!/usr/bin/env bash' '[[ "$*" == "rand -hex 16" ]] || exit 9' \
  'if [[ -e "${FAKE_OPENSSL_STATE}" ]]; then printf "0123456789abcdef0123456789abcdef\n"; rm -f "${FAKE_OPENSSL_STATE}"' \
  'else : >"${FAKE_OPENSSL_STATE}"; printf "fedcba9876543210fedcba9876543210\n"; fi' >"${scratch}/bin/openssl"
printf '%s\n' '#!/usr/bin/env bash' 'exit 0' >"${scratch}/bin/sleep"
chmod +x "${scratch}/bin/docker" "${scratch}/bin/go" "${scratch}/bin/openssl" "${scratch}/bin/sleep"

# The expected set is derived here independently of the runner's checker:
# every `func Test...Live(` the real package declares.
live_tests="$(rg --no-filename -o -r '$1' '^func (Test\w*Live)\(' "${root}"/go/coreserve/*_test.go | sort | tr '\n' ' ')"
live_tests="${live_tests% }"
read -r -a live_names <<<"${live_tests}"
live_count="${#live_names[@]}"
[[ "${live_count}" -ge 1 ]] || fail 'go/coreserve declares no Test*Live functions'

export FAKE_CALLS="${scratch}/calls" FAKE_CONTAINER="${scratch}/container"
export FAKE_CONTAINER_TOKEN="${scratch}/container-token" FAKE_ENVFILE_INFO="${scratch}/envfile-info"
export FAKE_OPENSSL_STATE="${scratch}/openssl-state" FAKE_LIVE_TESTS="${live_tests}"
export PATH="${scratch}/bin:${PATH}"
for variable in $(compgen -e); do
  [[ "${variable}" != PG* ]] || unset "${variable}"
done

run_case() {
  : >"${FAKE_CALLS}"
  output="$(bash "${runner}" testfixture 2>&1)"
}

expect_rejected() {
  local label="$1" detail="$2"
  run_case && fail "${label} was accepted: ${output}"
  [[ "${output}" == *"${detail}"* ]] || fail "${label} did not name ${detail}: ${output}"
  [[ ! -f "${FAKE_CONTAINER}" ]] || fail "${label} left the fixture container"
  return 0
}

export FAKE_GO_MODE=pass
run_case || fail "all-pass stream rejected: ${output}"
want="coreserve-live-consumer: ${live_count}/${live_count} live tests passed, 0 skipped, parent=v0.0.0-20990101000000-000000000000, migrations=42, postgres=18.7"
[[ "${output}" == *"${want}"* ]] || fail "summary absent or wrong: ${output}"
[[ ! -f "${FAKE_CONTAINER}" ]] || fail 'success left the fixture container'
rg -q '^rm -f 0{64}$' "${FAKE_CALLS}" || fail 'success did not remove the owned container ID'
rg -q '^pull ghcr\.io/eshu-hq/ci-postgres-alpine@sha256:[0-9a-f]{64}$' "${FAKE_CALLS}" ||
  fail 'runner did not pull the digest-pinned ledger image'
rg -q -- '-p 127\.0\.0\.1::5432' "${FAKE_CALLS}" || fail 'runner did not publish an ephemeral loopback port'
rg -q -- '--tmpfs /var/lib/postgresql' "${FAKE_CALLS}" || fail 'runner did not keep data on tmpfs'
# The fixture password must stay off every command line (ps, docker inspect
# of the launching process) and out of the runner's output; it reaches the
# container only through a 0600 env file in the removed scratch dir.
password='0123456789abcdef0123456789abcdef'
[[ "${output}" != *"${password}"* ]] || fail 'runner output carries the fixture password'
rg -q -F "${password}" "${FAKE_CALLS}" && fail 'fake docker/go argv log carries the fixture password'
rg -q -- '-e POSTGRES_PASSWORD' "${FAKE_CALLS}" && fail 'runner passes POSTGRES_PASSWORD on the docker command line'
rg -q -- '--env-file ' "${FAKE_CALLS}" || fail 'runner did not pass the password through --env-file'
[[ "$(<"${FAKE_ENVFILE_INFO}")" == "mode=600 content=POSTGRES_PASSWORD=${password}" ]] ||
  fail "env file mode or content wrong: $(<"${FAKE_ENVFILE_INFO}")"
env_path="$(rg -o -- '--env-file \S+' "${FAKE_CALLS}" | head -n 1)"
[[ ! -e "${env_path#--env-file }" ]] || fail 'password env file outlived the runner'
rm -f "${FAKE_ENVFILE_INFO}"
# On GitHub Actions the password is masked in logs before first use.
: >"${FAKE_CALLS}"
masked="$(GITHUB_ACTIONS=true bash "${runner}" testfixture 2>&1)" || fail "runner failed under GITHUB_ACTIONS: ${masked}"
[[ "${masked%%$'\n'*}" == "::add-mask::${password}" ]] ||
  fail "first output line is not the password mask: ${masked%%$'\n'*}"
[[ "$(printf '%s\n' "${masked}" | rg -c -F "${password}")" -eq 1 ]] ||
  fail 'password appears in output beyond the single add-mask line'
rg -q -F "${password}" "${FAKE_CALLS}" && fail 'argv log carries the password under GITHUB_ACTIONS'
rm -f "${FAKE_ENVFILE_INFO}"
rg -q 'POSTGRES_HOST_AUTH_METHOD' "${FAKE_CALLS}" && fail 'runner weakened fixture auth; the bounded connector test needs password auth'
rg -q '^go run \./internal/corebootstrap -disposable$' "${FAKE_CALLS}" || fail 'runner did not bootstrap'
bootstrap_line="$(rg -n '^go run ' "${FAKE_CALLS}" | cut -d: -f1)"
test_line="$(rg -n '^go test ' "${FAKE_CALLS}" | cut -d: -f1)"
[[ "${bootstrap_line}" -lt "${test_line}" ]] || fail 'go test ran before the bootstrap'

export FAKE_GO_MODE=skip
expect_rejected 'skipped live test' "${live_names[0]}"
export FAKE_GO_MODE=skip_subtest
expect_rejected 'skipped subtest' "${live_names[0]}/child"
export FAKE_GO_MODE=skip_other
expect_rejected 'skipped non-live test' 'TestHermeticNeighbour'
export FAKE_GO_MODE=omit
expect_rejected 'omitted live test' "${live_names[0]}"
export FAKE_GO_MODE=duplicate
expect_rejected 'duplicated live pass' "${live_names[0]}"
export FAKE_GO_MODE=fail
expect_rejected 'failing live test' "${live_names[0]}"
export FAKE_GO_MODE=no_package
expect_rejected 'missing package pass' 'package terminals'
export FAKE_GO_MODE=build_fail
expect_rejected 'build failure with no test events' 'package terminals'
export FAKE_GO_MODE=malformed
expect_rejected 'malformed event line' 'events invalid at line 2'
export FAKE_GO_MODE=bootstrap_fail
expect_rejected 'bootstrap failure' 'bootstrap'
rg -q '^go test ' "${FAKE_CALLS}" && fail 'go test ran after a failed bootstrap'
export FAKE_GO_MODE=pass

export FAKE_DOCKER_MIGRATIONS=0
expect_rejected 'empty migration ledger' 'eshu_schema_migrations'
unset FAKE_DOCKER_MIGRATIONS

export FAKE_DOCKER_VERSION='170006|17.6'
expect_rejected 'PostgreSQL 17 fixture' 'not PostgreSQL 18'
unset FAKE_DOCKER_VERSION

export FAKE_DOCKER_PULL_MODE=fail
expect_rejected 'failed image pull' 'cannot pull'
pulls="$(rg -c '^pull ' "${FAKE_CALLS}")"
[[ "${pulls}" -eq 3 ]] || fail "image pull attempted ${pulls} times; want 3"
rg -q '^run ' "${FAKE_CALLS}" && fail 'runner started a container after the pull failed'
unset FAKE_DOCKER_PULL_MODE

: >"${FAKE_CALLS}"
output="$(PGHOST=elsewhere bash "${runner}" testfixture 2>&1)" && fail 'inherited PG* environment was accepted'
[[ "${output}" == *'inherited PG* environment'* ]] || fail "PG* refusal not named: ${output}"
[[ ! -s "${FAKE_CALLS}" ]] || fail 'runner called docker or go before refusing PG* environment'

export FAKE_DOCKER_OWNER=other
run_case && fail 'changed container owner was accepted at cleanup'
[[ "${output}" == *'refusing to remove unowned container'* ]] || fail "ownership guard not named: ${output}"
[[ -f "${FAKE_CONTAINER}" ]] || fail 'unowned container was removed'
rg -q '^rm ' "${FAKE_CALLS}" && fail 'runner issued docker rm for an unowned container'
rm -f "${FAKE_CONTAINER}" "${FAKE_CONTAINER_TOKEN}"
unset FAKE_DOCKER_OWNER

: >"${FAKE_CONTAINER}"
run_case && fail 'preexisting container was accepted'
[[ -f "${FAKE_CONTAINER}" ]] || fail 'preexisting container was removed'
[[ "${output}" == *'already exists'* ]] || fail "preexisting container rejection not named: ${output}"
rm -f "${FAKE_CONTAINER}"

run_case_usage="$(bash "${runner}" 2>&1)" && fail 'missing fixture ID was accepted'
[[ "${run_case_usage}" == *'usage:'* ]] || fail "usage error not named: ${run_case_usage}"

# The runner only runs the top-level package (`go test .`), so a Live test
# in a subpackage would never execute: the inventory must fail closed on it
# instead of counting or ignoring it.
checker="${root}/scripts/lib/coreserve_live_consumer.py"
tree="${scratch}/tree"
mkdir -p "${tree}/sub/deeper"
printf '%s\n' 'package coreserve' 'func TestTopLive(t *testing.T) {}' >"${tree}/top_test.go"
printf '%s\n' 'package sub' 'func TestHelperPlain(t *testing.T) {}' >"${tree}/sub/ok_test.go"
inventory="$(python3 -I "${checker}" expected "${tree}" 2>&1)" ||
  fail "subpackage without a Live test was rejected: ${inventory}"
[[ "${inventory}" == TestTopLive ]] || fail "top-level inventory wrong: ${inventory}"
printf '%s\n' 'package deeper' 'func TestNestedLive(t *testing.T) {}' >"${tree}/sub/deeper/live_test.go"
inventory="$(python3 -I "${checker}" expected "${tree}" 2>&1)" &&
  fail "Live test in a subpackage was accepted: ${inventory}"
[[ "${inventory}" == *'TestNestedLive'* && "${inventory}" == *'sub/deeper/live_test.go'* ]] ||
  fail "subpackage Live refusal did not name the test and file: ${inventory}"
printf '%s\n' '{"Action":"pass","Package":"github.com/eshu-hq/eshu/go/coreserve"}' >"${scratch}/tree-events.jsonl"
inventory="$(python3 -I "${checker}" verify-events "${scratch}/tree-events.jsonl" "${tree}" 2>&1)" &&
  fail "verify-events accepted a Live test in a subpackage: ${inventory}"
[[ "${inventory}" == *'TestNestedLive'* ]] || fail "verify-events refusal did not name the test: ${inventory}"

printf 'test-run-coreserve-live-consumer: PASS (%s live tests in the expected set)\n' "${live_count}"
