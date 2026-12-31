#!/usr/bin/env bash
# RED/GREEN mirror for scripts/verify/live-postgres-readiness-drift.sh
# (#11816). It runs the real drift script inside a throwaway git repository
# whose generator, ledger validator and results verifier are stubs, so each
# case isolates one decision of the drift script itself. Hermetic: bash, git,
# python3 and cp only.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
drift="${repo_root}/scripts/verify/live-postgres-readiness-drift.sh"
tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

fail() { printf 'test-verify-live-postgres-readiness-drift: %s\n' "$*" >&2; exit 1; }

commit() { git -C "$1" -c user.name=t -c user.email=t@example.invalid commit -q "${@:2}"; }

# new_repo DIR builds a committed fixture whose generator output matches HEAD.
# The stub generator writes every "path=body" line of scripts/plan.txt.
new_repo() {
  local dir="$1"
  mkdir -p "${dir}/scripts/verify" "${dir}/scripts/generate" "${dir}/scripts/lib/common" "${dir}/specs/ci/live-tests.d" "${dir}/.github/workflows"
  cp "${drift}" "${dir}/scripts/verify/live-postgres-readiness-drift.sh"
  printf '%s\n' '#!/usr/bin/env python3' 'import pathlib' \
    'root = pathlib.Path(__file__).resolve().parents[2]' \
    'plan = root / "scripts" / "plan.txt"' \
    'for line in plan.read_text().splitlines():' \
    '    rel, _, body = line.partition("=")' \
    '    (root / rel).write_text(body + "\n")' \
    >"${dir}/scripts/generate/live-postgres-readiness.py"
  # shellcheck disable=SC2016 # the stub expands BASH_SOURCE when it runs.
  printf '%s\n' '#!/usr/bin/env bash' 'test ! -e "$(dirname "${BASH_SOURCE[0]}")/ledger-broken"' \
    >"${dir}/scripts/verify/live-tests-ledger.sh"
  printf '%s\n' 'import pathlib, sys' \
    'sys.exit(1 if (pathlib.Path(__file__).parent / "selection-broken").exists() else 0)' \
    >"${dir}/scripts/lib/live_postgres_readiness_results.py"
  printf '%s\n' \
    'specs/live-tests.v1.yaml=ledger' \
    'specs/ci/live-tests.d/live-tests-readiness.generated.yaml=rows' \
    'specs/ci/live-tests.d/live-tests-readiness-part1.generated.yaml=part1' \
    'scripts/lib/live_postgres_readiness_inventory_generated.py=inventory' \
    'scripts/lib/live_postgres_readiness_inventory_gen_cmd_a.py=a' \
    'scripts/lib/live_postgres_readiness_inventory_helpers.py=helpers' \
    'scripts/lib/common/live-postgres-readiness-env.sh=env' \
    '.github/workflows/postgres-and-concurrency.yml=workflow' \
    >"${dir}/scripts/plan.txt"
  python3 "${dir}/scripts/generate/live-postgres-readiness.py"
  git -C "${dir}" init -q
  git -C "${dir}" add -A
  commit "${dir}" -m fixture
}

# run_drift DIR CWD runs the fixture's drift script from CWD; output lands in
# ${tmp_root}/out.
run_drift() { (cd "$2" && bash "$1/scripts/verify/live-postgres-readiness-drift.sh") >"${tmp_root}/out" 2>&1; }

clean="${tmp_root}/clean"; new_repo "${clean}"
run_drift "${clean}" "${clean}" || fail "clean fixture must pass: $(<"${tmp_root}/out")"

tracked="${tmp_root}/tracked"; new_repo "${tracked}"
printf '%s\n' 'specs/ci/live-tests.d/live-tests-readiness.generated.yaml=changed' >>"${tracked}/scripts/plan.txt"
commit "${tracked}" -am 'stale committed output'
if run_drift "${tracked}" "${tracked}"; then fail "stale committed generated output must fail"; fi

# A generated module that was never committed: the generator recreates it, so
# only the untracked check can see it. Run from the repository root (the CI
# shape, where an unguarded glob expands before the file exists) and from
# another directory.
for cwd in root other; do
  untracked="${tmp_root}/untracked-${cwd}"; new_repo "${untracked}"
  printf '%s\n' 'scripts/lib/live_postgres_readiness_inventory_gen_cmd_b.py=b' >>"${untracked}/scripts/plan.txt"
  commit "${untracked}" -am 'module b never added'
  where="${untracked}"; [[ "${cwd}" == other ]] && where="${tmp_root}"
  if run_drift "${untracked}" "${where}"; then fail "untracked generated module must fail (cwd=${cwd})"; fi
  out="$(<"${tmp_root}/out")"
  [[ "${out}" == *live_postgres_readiness_inventory_gen_cmd_b.py* ]] \
    || fail "untracked failure must name the file (cwd=${cwd}): ${out}"
done

ledger="${tmp_root}/ledger"; new_repo "${ledger}"
: >"${ledger}/scripts/verify/ledger-broken"
if run_drift "${ledger}" "${ledger}"; then fail "a failing ledger validator must fail the drift gate"; fi

selection="${tmp_root}/selection"; new_repo "${selection}"
: >"${selection}/scripts/lib/selection-broken"
if run_drift "${selection}" "${selection}"; then fail "a failing postgres_ci selection must fail the drift gate"; fi

printf 'test-verify-live-postgres-readiness-drift: GREEN (clean passes; stale, untracked from two directories, ledger and selection RED)\n'
