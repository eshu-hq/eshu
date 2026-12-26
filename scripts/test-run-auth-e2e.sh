#!/usr/bin/env bash
# Companion contract test for scripts/run-auth-e2e.sh (#12779).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
target="$repo_root/scripts/run-auth-e2e.sh"
runner="$repo_root/apps/console/e2e/runAuthE2E.ts"

bash -n "$target"

# Required checkout guard must fail closed when ESHU_DEPLOY_CHECKOUT is unset.
# Stub docker/node/go on PATH so this contract test stays hermetic in minimal
# CI containers (e.g., ghcr.io/eshu-hq/ci-tools) that do not ship Docker or Node.
fake_bin="$(mktemp -d)"
trap 'rm -rf "$fake_bin"' EXIT
for tool in docker node go; do
  printf '#!/usr/bin/env bash\nexit 0\n' >"$fake_bin/$tool"
  chmod +x "$fake_bin/$tool"
done

if out="$(env -u ESHU_DEPLOY_CHECKOUT PATH="$fake_bin:$PATH" bash "$target" 2>&1)"; then
  echo "FAIL: run-auth-e2e.sh succeeded without ESHU_DEPLOY_CHECKOUT" >&2
  exit 1
fi
if ! printf '%s\n' "$out" | grep -q 'ESHU_DEPLOY_CHECKOUT'; then
  echo "FAIL: missing ESHU_DEPLOY_CHECKOUT error did not name ESHU_DEPLOY_CHECKOUT: $out" >&2
  exit 1
fi

# Every optional inherited harness input documented in run-auth-e2e.sh must be
# read by apps/console/e2e/runAuthE2E.ts (and vice versa).
for var in ESHU_E2E_SETUP_TOKEN ESHU_E2E_DECLARATIVE_FILE ESHU_E2E_DECLARATIVE_LIVE_OIDC; do
  if ! grep -q "$var" "$target"; then
    echo "FAIL: $target does not document $var" >&2
    exit 1
  fi
  if ! grep -q "$var" "$runner"; then
    echo "FAIL: $runner does not read $var" >&2
    exit 1
  fi
done

echo "PASS: run-auth-e2e.sh contract checks passed"
