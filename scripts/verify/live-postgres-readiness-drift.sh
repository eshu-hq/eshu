#!/usr/bin/env bash
# Drift gate for the derived live-postgres-readiness registration (#7859
# P1): regenerate every surface from the test-file enrollment markers and
# fail on any difference, tracked or untracked; then run the ledger and
# suite verifiers. A seeded unregistered test fails the ledger validator
# as unclassified, an orphan row fails it as a missing file, and stale
# generated output fails the diff. Hermetic: bash, python3, and git only —
# no Go toolchain, Postgres, NornicDB, Docker, or network.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

# set -f keeps the globs below literal pathspecs for git; expanded by the
# shell they would miss a generated file that does not exist yet (#11816).
set -f
GENERATED=(
  specs/live-tests.v1.yaml
  specs/ci/live-tests.d/live-tests-readiness.generated.yaml
  specs/ci/live-tests.d/live-tests-readiness-part*.generated.yaml
  scripts/lib/live_postgres_readiness_inventory_generated.py
  scripts/lib/live_postgres_readiness_inventory_gen_*.py
  scripts/lib/live_postgres_readiness_inventory_helpers.py
  scripts/lib/common/live-postgres-readiness-env.sh
  .github/workflows/postgres-and-concurrency.yml
)
set +f

python3 "${repo_root}/scripts/generate/live-postgres-readiness.py"
# Tracked drift first: regenerating must leave the tree byte-identical.
git -C "${repo_root}" diff --exit-code -- "${GENERATED[@]}"
# Untracked drift second: a new package's generated module is a new file,
# which the diff above cannot see. A plain inverted pipeline is exempt from
# errexit, so capture the status and fail explicitly (#11816).
untracked="$(git -C "${repo_root}" status --porcelain -- "${GENERATED[@]}")"
if [[ -n "${untracked}" ]]; then
  printf 'verify-live-postgres-readiness-drift: generated output is untracked or modified:\n%s\n' "${untracked}" >&2
  exit 1
fi
bash "${repo_root}/scripts/verify/live-tests-ledger.sh"
python3 "${repo_root}/scripts/lib/live_postgres_readiness_results.py" \
  verify-ledger "${repo_root}/specs/live-tests.v1.yaml" "${repo_root}"
