#!/usr/bin/env bash
# generate-ci-gates-doc.sh - regenerate docs/internal/gates/registry.md from
# specs/ci-gates.v1.yaml, the single source of truth for Eshu's CI gate
# registry. To change a gate's documented shape, edit the registry (or, for
# parsing and rendering, scripts/lib/common/ci-gates-doc-parse.awk), re-run this
# script, and commit the regenerated output. The test mirror
# scripts/tests/test-generate-ci-gates-doc.sh asserts the committed file is
# byte-identical to a fresh run (idempotency/drift) and carries the expected
# headline gates and row count.
#
# Parsing AND per-row rendering both happen in
# scripts/lib/common/ci-gates-doc-parse.awk (a real state machine over the
# registry's three record shapes — full gate, CI-only gate, and alias entry)
# rather than in this shell script. That is deliberate, not just a style
# choice: an earlier draft parsed in awk and rendered each row in a bash
# `while read` loop, and hit a real bash 3.2.57 defect (the system bash this
# repo's scripts must run under) where `read` silently mis-splits fields on
# any delimiter that is not one of its three built-in IFS-whitespace
# characters. Keeping every row's data inside awk's own variables from parse
# to print avoids that entire class of bug. Every body this script itself
# emits is built with printf, never a heredoc, so it cannot hit the bash
# >=5.1 heredoc-pipe deadlock (#5019/#5074) either.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
registry="${ESHU_CI_GATES_DOC_REGISTRY_PATH:-${repo_root}/specs/ci-gates.v1.yaml}"
lib_dir="${repo_root}/scripts/lib"
output_path="${ESHU_CI_GATES_DOC_OUTPUT_PATH:-${repo_root}/docs/internal/gates/registry.md}"
# shellcheck source=scripts/lib/common/ci-gates-resolved-fixtures.sh
source "${lib_dir}/common/ci-gates-resolved-fixtures.sh"

[[ -f "${registry}" ]] || {
	printf 'generate-ci-gates-doc: registry not found: %s\n' "${registry}" >&2
	exit 1
}

flat_registry="$(mktemp)"
trap 'rm -f "${flat_registry}"' EXIT
ci_gates_flat_view "${registry}" "${flat_registry}" "${repo_root}" || exit 1
gate_count="$(awk '/^gates:/{inside=1;next} inside && /^  - id: /{n++} inside && /^[^ #]/{exit} END{print n+0}' "${flat_registry}")"

{
	printf '# CI Gates Reference\n\n'
	printf '<!-- Generated from specs/ci-gates.v1.yaml. Do not edit by hand; regenerate with `bash scripts/generate/ci-gates-doc.sh`. -->\n\n'
	printf 'This reference is generated from the CI gate registry, the single source\n'
	printf 'of truth mapping a changed path to the local and CI checks it requires. See\n'
	printf '[Local Testing](../../public/reference/local-testing.md) for the full verification map (maintainers\n'
	printf 'can also consult `docs/internal/testing/run-the-proof-suite.md` for how\n'
	printf '`make pre-pr` and `make prove` select from this table).\n\n'
	printf 'Local execution runs the primary command first, then a distinct self-test\n'
	printf 'when one is registered; byte-identical pairs run once. A row with no primary\n'
	printf 'local command is CI-only (it needs a credential, a service container, or\n'
	printf 'hosted infrastructure a laptop does not have); a row marked as an alias\n'
	printf 'shares its check with the gate its reason names, under a different git hook\n'
	printf 'stage.\n\n'
	printf 'Blocking is an enforcement contract, not descriptive metadata. The branch\n'
	printf 'ruleset requires the `go-core-complete` and `go-race-complete` umbrellas\n'
	printf 'plus the external `reviewd` status on the pull request head (the\n'
	printf '`required-gates-complete` fan-in publisher was removed, so there is no\n'
	printf 'aggregate rollup to wait on).\n'
	printf 'A check that never produced a verdict fails closed too, but is reported as\n'
	printf '`error` rather than as a gate failure: a cancelled check, a stale one, one\n'
	printf 'GitHub marked skipped because the run that owned it was cancelled, and one\n'
	printf 'missing because that run was cancelled before the job was created. A\n'
	printf 'gate skipped for its own reasons is still a gate failure.\n'
	printf 'Advisory rows remain visible but do not block merge.\n\n'

	# The by-layer index comes from internal/cigates, where the layer
	# questions are defined (#7337), so the generator never copies them.
	# Rewrite the relative link for docs/internal/gates/ without editing
	# go/tools/internal/cigates/layer_index.go.
	(cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates layers --registry "${registry}") \
		| sed 's|(../concepts/ifa-conformance-platform\.md)|(../../public/concepts/ifa-conformance-platform.md)|g'
	printf '\n## All gates\n\n'
	printf '| Gate id | Name | Category | Tier | Blocking | Local execution | CI workflow / job | Triggers |\n'
	printf '| --- | --- | --- | --- | --- | --- | --- | --- |\n'

	awk -f "${lib_dir}/common/ci-gates-doc-parse.awk" "${flat_registry}"
} >"${output_path}"

printf 'generate-ci-gates-doc: wrote %s (%s gates)\n' "${output_path}" "${gate_count}"
