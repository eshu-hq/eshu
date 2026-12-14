#!/usr/bin/env bash
# Browser-auth E2E gate (issue #4971 phase 2).
#
# Unlike scripts/run-console-live-e2e.sh (which assumes an already-running,
# operator-managed corpus stack), this gate's acceptance items only mean
# something against a stack with ZERO local identities. Reusing a long-lived
# stack would let a prior run's admin identity mask a real "dead-end login
# form" regression. So this script OWNS the docker-compose.e2e.yaml stack's
# full lifecycle: it always brings up a fresh stack and always tears it down
# (`down -v` removes the named Postgres/graph volumes too), using an isolated
# Compose project name so it never touches a developer's own manually-started
# `eshu-e2e` stack (see the SSO auth E2E stack section of the Compose guide in
# eshu-hq/eshu-deploy: docs/run-locally/docker-compose.md).
#
# Usage: scripts/run-auth-e2e.sh
#   ESHU_KEEP_COMPOSE_STACK=true   Skip the `down -v` teardown for debugging.
#
# Optional inputs the browser runner reads from the inherited environment (the
# stack itself is booted from the eshu-deploy Compose file, so these only tell
# the runner what that stack was configured with):
#   ESHU_E2E_SETUP_TOKEN=<value>   The stack's ESHU_SETUP_TOKEN. Required only
#                                  when GET /api/v0/auth/setup-state reports
#                                  claim_mode=setup_token; the runner then
#                                  claims the wizard with it instead of the
#                                  generated bootstrap credential.
#   ESHU_E2E_DECLARATIVE_FILE=<path>
#                                  The ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE
#                                  document the stack booted with (the committed
#                                  apps/console/e2e/fixtures/declarative-
#                                  providers.json shape). Set: the runner asserts
#                                  the providers were reconciled active with their
#                                  branding and mappings. Unset: it asserts the
#                                  clean local-user fallback. The loader requires
#                                  https:// endpoint URLs, and the fixture's
#                                  pc_declared_github entry only appears on
#                                  GET /api/v0/auth/providers when the stack also
#                                  sets ESHU_AUTH_GITHUB_ENABLED=true. The
#                                  committed fixture uses https://idp.example.test
#                                  to prove reconciliation, branding, and mappings
#                                  without requiring a live TLS IdP.
#   ESHU_E2E_DECLARATIVE_LIVE_OIDC=true
#                                  Opt-in live browser OIDC round trip against
#                                  the first enabled declared OIDC provider. Set
#                                  only when the stack overlay serves a live TLS
#                                  IdP reachable at the declared https:// issuer.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

# Stack builds compile Eshu source: anchor them at this checkout (dest
# compose files default the build context to their own directory).
export ESHU_REPO_ROOT="${ESHU_REPO_ROOT:-${repo_root}}"

# shellcheck source=scripts/lib/auth_e2e_cli.sh
source "$repo_root/scripts/lib/auth_e2e_cli.sh"

project="${ESHU_E2E_PROJECT_NAME:-eshu-e2e-auth}"
bind_addr="${ESHU_E2E_BIND_ADDR:-127.0.0.1}"
api_port="${ESHU_E2E_API_PORT:-28080}"
postgres_port="${ESHU_E2E_POSTGRES_PORT:-28432}"
postgres_password="${ESHU_E2E_POSTGRES_PASSWORD:-change-me}"
mock_oidc_port="${ESHU_E2E_MOCK_OIDC_PORT:-28090}"
mock_oidc_admin_port="${ESHU_E2E_MOCK_OIDC_ADMIN_PORT:-28091}"
keep_stack="${ESHU_KEEP_COMPOSE_STACK:-false}"

export ESHU_E2E_PROJECT_NAME="$project"
export ESHU_E2E_BIND_ADDR="$bind_addr"
export ESHU_E2E_API_PORT="$api_port"
export ESHU_E2E_POSTGRES_PORT="$postgres_port"
export ESHU_E2E_POSTGRES_PASSWORD="$postgres_password"
export ESHU_E2E_MOCK_OIDC_PORT="$mock_oidc_port"
export ESHU_E2E_MOCK_OIDC_ADMIN_PORT="$mock_oidc_admin_port"
# The stack's graph is Neo4j: docker-compose.e2e.yaml's neo4j service pulls
# the digest-pinned neo4j:2026-community image docker-compose.neo4j.yml names,
# and `up --build` rebuilds only the Eshu images.

for tool in docker node go; do
  command -v "$tool" >/dev/null 2>&1 || {
    echo "run-auth-e2e: missing required tool: $tool" >&2
    exit 1
  }
done

# The e2e stack moved to eshu-deploy under #8871: the Compose file comes
# from the ESHU_DEPLOY_CHECKOUT checkout (CI pins the extraction commit).
: "${ESHU_DEPLOY_CHECKOUT:?ESHU_DEPLOY_CHECKOUT must point at an eshu-hq/eshu-deploy checkout; the gate workflow checks it out at the pinned extraction commit}"
compose_args=(-p "$project" -f "${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.e2e.yaml")
# shellcheck source=scripts/lib/ci-image-compose.sh
source "$repo_root/scripts/lib/ci-image-compose.sh"
eshu_ci_compose_prepare "$repo_root" "${compose_args[@]}"

teardown() {
  local exit_code=$?
  trap - EXIT

  if ! auth_e2e_cli_cleanup; then
    echo "run-auth-e2e: temporary CLI cleanup failed" >&2
    exit_code=1
  fi
  if [[ "$keep_stack" == "true" ]]; then
    echo "run-auth-e2e: ESHU_KEEP_COMPOSE_STACK=true — leaving stack up: docker compose -p $project -f ${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.e2e.yaml down -v"
    exit "$exit_code"
  fi
  echo "run-auth-e2e: tearing down project $project"
  if ! bash "${repo_root}/scripts/ci/compose.sh" "${compose_args[@]}" -- down -v --remove-orphans >/dev/null 2>&1; then
    echo "run-auth-e2e: Compose teardown failed for project $project" >&2
    exit_code=1
  fi
  eshu_ci_compose_cleanup
  exit "$exit_code"
}
trap teardown EXIT

echo "run-auth-e2e: typechecking the gate"
npx tsc -p apps/console/e2e/tsconfig.json

echo "run-auth-e2e: building the exact-source eshu CLI"
auth_e2e_cli_build "$repo_root"

echo "run-auth-e2e: bringing up a FRESH stack (project $project) — zero identities required for the acceptance items"
bash "${repo_root}/scripts/ci/compose.sh" "${compose_args[@]}" -- up -d --build --wait

api_base="http://${bind_addr}:${api_port}"
echo "run-auth-e2e: probing readiness at $api_base"
for endpoint in /healthz /readyz; do
  code="$(curl -sS -m 5 -o /dev/null -w '%{http_code}' "${api_base}${endpoint}" || true)"
  if [[ "$code" != "200" ]]; then
    echo "run-auth-e2e: ${api_base}${endpoint} returned ${code}; stack not ready" >&2
    exit 1
  fi
done

echo "run-auth-e2e: running the browser gate"
ESHU_E2E_API_BASE="$api_base" \
  ESHU_E2E_POSTGRES_HOST="$bind_addr" \
  ESHU_E2E_POSTGRES_PORT="$postgres_port" \
  ESHU_E2E_POSTGRES_PASSWORD="$postgres_password" \
  ESHU_E2E_MOCK_OIDC_PORT="$mock_oidc_port" \
  ESHU_E2E_MOCK_OIDC_ADMIN_PORT="$mock_oidc_admin_port" \
  ESHU_E2E_ESHU_BINARY="$AUTH_E2E_CLI_BIN" \
  node scripts/console-auth-e2e-runtime.mjs
