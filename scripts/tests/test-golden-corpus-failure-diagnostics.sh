#!/usr/bin/env bash
# Focused contract test for scripts/lib/golden-corpus-failure-diagnostics.sh
# verifying that retired differential capture staging is no longer performed
# even when a stale ESHU_DIFFERENTIAL_CAPTURE_DIR environment variable is set.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
helper="${repo_root}/scripts/lib/golden-corpus-failure-diagnostics.sh"
fixture="$(mktemp -d -t failure-diag-retired-capture.XXXXXX)"
trap 'rm -rf "${fixture}"' EXIT

fail() { printf 'test-golden-corpus-failure-diagnostics: %s\n' "$*" >&2; exit 1; }

# shellcheck source=scripts/lib/golden-corpus-failure-diagnostics.sh
. "${helper}"

mkdir -p "${fixture}/work/logs" "${fixture}/stale-capture" "${fixture}/tmp"
printf '{"snapshot":"repository-runtime"}\n' >"${fixture}/work/logs/e2e-20repo-repository-runtime-snapshot.json"
printf '{"stale":"should-not-stage"}\n' >"${fixture}/stale-capture/recording.jsonl"

export RUNNER_TEMP="${fixture}/tmp"
export GATE_COMPOSE_PROJECT="diag-retired-capture"
export ESHU_DIFFERENTIAL_CAPTURE_DIR="${fixture}/stale-capture"
work_dir="${fixture}/work"
log_dir="${fixture}/work/logs"

stage_failure_diagnostics >"${fixture}/stage.out" 2>"${fixture}/stage.err" ||
	fail "stage_failure_diagnostics must succeed without capture staging"

dest="${RUNNER_TEMP}/golden-corpus-failure/diag-retired-capture"
test ! -e "${dest}/capture" ||
	fail "retired capture directory must not be created under ${dest}"
if jq -e 'has("capture_files")' "${dest}/manifest.json" >/dev/null; then
	fail "manifest.json must not emit retired capture_files key"
fi

echo 'PASS: failure diagnostics ignores retired differential capture inputs'
