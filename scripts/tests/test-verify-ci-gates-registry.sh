#!/usr/bin/env bash
# Static structural test for the CI gate registry (#4213): the verify script,
# the registry YAML, and the committed specs/ci-gates.v1.yaml. Fast,
# credential-free, Docker-free, network-free.
#
# This test runs:
#   1. Structural checks on the verify script itself.
#   2. Existence and syntax checks on the registry YAML.
#   3. The real validate command against the committed registry, so every gate
#      entry's script and workflow references are proven live.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/verify/ci-gates-registry.sh"
registry="${repo_root}/specs/ci-gates.v1.yaml"
static_contract_workflow="${repo_root}/.github/workflows/static-contract-gates.yml"
build_test_workflow="${repo_root}/.github/workflows/test.yml"
e2e_workflow="${repo_root}/.github/workflows/e2e-tests.yml"
e2e_inventory="${repo_root}/specs/ci/pr-workflows.d/e2e-tests.yml"
registry_workflow="${repo_root}/.github/workflows/contracts.yml"
# Existing row-shape assertions consume a validated, temporary flat view.
registry_root="${registry}"
static_contract_workflow_root="${static_contract_workflow}"
resolved_dir="$(mktemp -d)"
trap 'rm -rf "${resolved_dir}"' EXIT
# shellcheck source=scripts/lib/common/ci-gates-resolved-fixtures.sh
. "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
ci_gates_flat_view "${registry_root}" "${resolved_dir}/ci-gates.v1.yaml" "${repo_root}"
ci_gates_static_workflow_view "${static_contract_workflow_root}" "${resolved_dir}/static-contract-gates.yml" "${repo_root}"
registry="${resolved_dir}/ci-gates.v1.yaml"
static_contract_workflow="${resolved_dir}/static-contract-gates.yml"

fail() {
	printf 'test-verify-ci-gates-registry: %s\n' "$*" >&2
	exit 1
}

require() {
	# Matches the needle only as LIVE CODE: a commented-out occurrence does not
	# count. Without this, commenting out a pinned workflow step leaves the pin
	# green while the step stops running -- proven twice on this branch, once
	# for the ifa contract-layer append_gate and once for docsclienvrefs.
	local label="$1" needle="$2" file="$3" line stripped
	while IFS= read -r line || [[ -n "${line}" ]]; do
		stripped="${line#"${line%%[![:space:]]*}"}"
		[[ "${stripped}" == "#"* ]] && continue
		[[ "${line}" == *"${needle}"* ]] && return 0
	done < "${file}"
	fail "missing ${label} (${needle}) in ${file} as live code (a commented-out occurrence does not count)"
}

[[ "$(wc -l <"${BASH_SOURCE[0]}" | tr -d '[:space:]')" -lt 500 ]] ||
	fail "test-verify-ci-gates-registry.sh must stay under 500 lines"

# ── 1. Verify script structural checks ─────────────────────────────────────

[[ -f "${script}" ]] || fail "missing ${script}"
[[ -x "${script}" ]] || fail "verify-ci-gates-registry.sh must be executable"
bash -n "${script}" || fail "verify-ci-gates-registry.sh has a syntax error"

require "strict mode"    "set -euo pipefail"          "${script}"
require "validate call"  "go run ./internal/devcmd/ci-gates validate" "${script}"
require "registry arg"   "--registry"                  "${script}"
require "repo-root arg"  "--repo-root"                 "${script}"
require "drift flag"     "--drift"                     "${script}"

# ── 2. Registry YAML structural checks ─────────────────────────────────────

[[ -f "${registry}" ]] || fail "missing ${registry}"
require "schema version"    "version: v1"     "${registry}"
require "gates section"     "gates:"          "${registry}"
require "id field present"  "  - id:"         "${registry}"
require "triggers present"  "    triggers:"   "${registry}"
require "ci_only_reason"    "ci_only_reason:" "${registry}"

# The local runner executes test_command, while the registry validator only
# proves its scripts exist. Keep the CI mirror explicit so the cache-isolation
# regression runs in both local promotion and the workflow that claims it.
[[ -f "${registry_workflow}" ]] || fail "missing ${registry_workflow}"
require "pre-pr cache-isolation CI mirror" \
	"scripts/tests/test-pre-pr-whole-module-gates.sh" \
	"${registry_workflow}"
require "generated CI-gates doc CI mirror" \
	"scripts/tests/test-generate-ci-gates-doc.sh" \
	"${registry_workflow}"
require "cigates Go test CI mirror" \
	"go test ./internal/cigates" \
	"${registry_workflow}"

# A registry gate's own test inputs must select that gate. Otherwise changing a
# regression test can silently skip the check that is supposed to execute it.
ci_gate_registry="$(
	sed -n '/^  - id: ci-gate-registry$/,/^  - id:/p' "${registry}"
)"
ci_gate_registry_test_command="$(
	printf '%s\n' "${ci_gate_registry}" |
		sed -n 's/^[[:space:]]*test_command: "\(.*\)"$/\1/p'
)"
[[ -n "${ci_gate_registry_test_command}" ]] ||
	fail "ci-gate-registry has no local test_command"
while IFS= read -r registry_test_input; do
	selection="$(
		printf '%s\n' "${registry_test_input}" |
			(cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates select \
				--registry "${registry}" --tier pre-pr --paths-from - --explain)
	)"
	printf '%s\n' "${selection}" |
		rg '^SELECTED[[:space:]]+ci-gate-registry[[:space:]]' >/dev/null ||
		fail "ci-gate-registry test input does not select its gate (${registry_test_input})"
done < <(
	printf '%s\n' "${ci_gate_registry_test_command}" |
		rg --only-matching 'scripts/[[:alnum:]_./-]+\.sh' |
		sort -u
)

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-path-assertions.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-path-assertions.sh"
# shellcheck source=scripts/tests/test-verify-ci-gates-registry-parser-relationship-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-parser-relationship-cases.sh"
check_parser_relationship_trigger_parity
# shellcheck source=scripts/tests/test-verify-ci-gates-registry-kit-pin-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-kit-pin-cases.sh"
check_kit_pin_installer_selects_kit_gates

# A change to the live backend-conformance driver must schedule the E2E
# workflow that executes it and select the same registered CI-heavy gate.
[[ -f "${e2e_workflow}" ]] || fail "missing ${e2e_workflow}"
[[ -f "${e2e_inventory}" ]] || fail "missing ${e2e_inventory}"
require "e2e PR inventory identity" "- file: e2e-tests.yml" "${e2e_inventory}"
require "trusted e2e caller" "uses: ./.github/workflows/e2e-tests.yml" "${build_test_workflow}"
e2e_pull_request_paths="$(sed -n '/^  paths:/,/^  jobs:/p' "${e2e_inventory}")"
e2e_gate="$(
	sed -n '/^  - id: e2e-tests$/,/^  - id:/p' "${registry}"
)"
backend_conformance_script='scripts/verify/backend-conformance-live.sh'
require_inventory_path_line "${e2e_pull_request_paths}" "${backend_conformance_script}" \
	"e2e-tests pull_request paths omit the live backend-conformance driver"
mutated_e2e_paths="$(printf '%s\n' "${e2e_pull_request_paths}" | rg --invert-match --fixed-strings -- "  - ${backend_conformance_script}")"
if (require_inventory_path_line "${mutated_e2e_paths}" "${backend_conformance_script}" "seeded missing E2E path" >/dev/null 2>&1); then
	fail "e2e inventory path assertion accepted a planted missing driver"
fi
require_path_line "${e2e_gate}" "${backend_conformance_script}" \
	"e2e-tests registry triggers omit the live backend-conformance driver"

# Unregistered-trigger false-green class (#5538/#5546, #5814): five gates
# depend on a scripts/lib helper their own triggers omit, so a change touching
# only that helper selected NO gate and CI became first discovery.
# Membership assertions only, never an exact
# SELECTED count: heredoc-budget's "scripts/**/*.sh" trigger legitimately also
# matches every one of these paths, and other gates may come to match later.
# The list is fed by heredoc (not a pipe) so `fail` exits this script rather
# than a subshell; it is kept well under the 512-byte heredoc budget.
#
# "Depends on" deliberately covers more than `source`: a gate that parses a
# helper file as data (not only via `source`) depends on its content just like
# a sourced library, so a missing trigger false-greens the same way.
# The fourth field is the trigger STRING doing the selecting, not always the
# helper's own path: #6200 globbed the scripts/lib/ Ifá surface, and a row that
# could only name a literal would have pinned one filename in the registry to
# keep this test green -- the per-file list this guard retires, inside the
# guard. Both halves bite: the trigger must be declared verbatim in the gate
# block, and the helper path must select that gate through it alone.
while IFS='|' read -r sourced_gate sourced_lib sourced_tier sourced_trigger; do
	[[ -n "${sourced_gate}" ]] || continue
	[[ -n "${sourced_trigger}" ]] || sourced_trigger="${sourced_lib}"
	sourced_gate_block="$(
		sed -n "/^  - id: ${sourced_gate}\$/,/^  - id: /p" "${registry}"
	)"
	require_path_line "${sourced_gate_block}" "${sourced_trigger}" \
		"${sourced_gate} registry triggers omit the trigger covering a scripts/lib helper it uses"
	sourced_selection="$(
		printf '%s\n' "${sourced_lib}" |
			(cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates select \
				--registry "${registry}" --tier "${sourced_tier}" --paths-from - --explain)
	)"
	printf '%s\n' "${sourced_selection}" |
		rg "^SELECTED[[:space:]]+${sourced_gate}[[:space:]]" >/dev/null ||
		fail "${sourced_lib} did not select ${sourced_gate}"
	printf '%s\n' "${sourced_selection}" |
		rg --fixed-strings -- "matched trigger \"${sourced_trigger}\" on path \"${sourced_lib}\"" >/dev/null ||
		fail "${sourced_gate} selected for the wrong reason (${sourced_lib} via ${sourced_trigger})"
done <<'SOURCED_LIB_GATES'
ifa-determinism|scripts/lib/ifa/sql-delta-live.sh|pre-pr|scripts/lib/ifa/*-live*.sh
ifa-fault-injection|scripts/lib/ifa/determinism-common.sh|pre-pr|
docs-build-changed|scripts/tests/test-verify-docs-build-changed-fake-uv.sh|pre-push|
ci-gate-registry|scripts/tests/test-verify-ci-gates-registry-telemetry-cases.sh|pre-pr
SOURCED_LIB_GATES

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-telemetry-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-telemetry-cases.sh"
check_telemetry_coverage_trigger_parity

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-performance-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-performance-cases.sh"
check_performance_evidence_trigger_parity

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-docs-cli-env-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-docs-cli-env-cases.sh"
check_docs_cli_env_refs_trigger_parity

# Every gate must declare a tier. Spot-check the enumerated tiers.
require "pre-commit tier"  "tier: pre-commit" "${registry}"
require "pre-push tier"    "tier: pre-push"   "${registry}"
require "pre-pr tier"      "tier: pre-pr"     "${registry}"
require "ci-heavy tier"    "tier: ci-heavy"   "${registry}"

# #4220 drift surfaces: hook mappings + the two reconciliation allowlists.
require "hook_id mapping"     "hook_id:"            "${registry}"
require "hygiene_hooks list"  "hygiene_hooks:"      "${registry}"
require "non_gate_workflows"  "non_gate_workflows:" "${registry}"

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-workflow-shape-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-workflow-shape-cases.sh"
check_ci_gate_workflow_shapes

# shellcheck source=scripts/tests/test-verify-ci-gates-registry-generator-cases.sh
. "${repo_root}/scripts/tests/test-verify-ci-gates-registry-generator-cases.sh"
check_ci_gate_generator_input_coverage_capability_surface

# ── 3. Live validate + drift — proves every script + workflow ref exists AND
#       that .pre-commit-config.yaml / .github/workflows stay in lockstep ─────

printf 'test-verify-ci-gates-registry: running live validate --drift on committed registry...\n'
(cd "${repo_root}/go/tools" && go run ./internal/devcmd/ci-gates validate \
	--registry "${registry}" \
	--repo-root "${repo_root}" \
	--drift) || fail "live validate --drift failed — see errors above"

printf 'PASS: ci-gates registry static contract + drift\n'
