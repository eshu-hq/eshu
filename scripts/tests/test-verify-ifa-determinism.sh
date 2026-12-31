#!/usr/bin/env bash
# Static structural test for verify-ifa-determinism.sh. The matrix itself
# needs Docker + a built toolchain and takes ~30-45 minutes (three fresh
# Postgres + NornicDB stacks, sequential), so this mirror validates the
# contract that cannot silently drift: the script parses, sets strict mode,
# reuses an isolated Compose project + non-default ports distinct from every
# sibling verify-ifa-*.sh script, drives N ∈ {1, 2, 4}, tears down and
# rebuilds a FRESH stack between every cell, asserts the drive actually
# enqueued work before draining, drains via the same B-12 residual bound
# verify-ifa-replay-drive.sh proves, canonicalizes the graph at each cell,
# asserts all three digests are byte-identical, prints the full-dump diff on
# a mismatch instead of hiding it, and tears down its own stack on exit. This
# is the credential-free lane CI runs per PR; the full Docker matrix runs on
# demand/nightly, not on every PR.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/verify/ifa-determinism.sh"
lib="${repo_root}/scripts/lib/ifa/determinism-common.sh"
lifecycle_lib="${repo_root}/scripts/lib/ifa/determinism-lifecycle.sh"; code_call_lib="${repo_root}/scripts/lib/ifa/code-call-live.sh"  # packed for the 500-line cap
delta_lib="${repo_root}/scripts/lib/ifa/sql-delta-live.sh"
documentation_lib="${repo_root}/scripts/lib/ifa/documentation-live.sh"
deployable_unit_lib="${repo_root}/scripts/lib/ifa/deployable-unit-live.sh"
deployable_unit_diagnostics_lib="${repo_root}/scripts/lib/ifa/deployable-unit-live-diagnostics.sh"
deployable_unit_converge_lib="${repo_root}/scripts/lib/ifa/deployable-unit-live-converge.sh"
rationale_lib="${repo_root}/scripts/lib/ifa/rationale-live.sh"
codeowners_lib="${repo_root}/scripts/lib/ifa/codeowners-live.sh"
submodule_pin_lib="${repo_root}/scripts/lib/ifa/submodule-pin-live.sh"
inheritance_lib="${repo_root}/scripts/lib/ifa/inheritance-live.sh"
shell_exec_lib="${repo_root}/scripts/lib/ifa/shell-exec-live.sh"
symbol_runtime_lib="${repo_root}/scripts/lib/ifa/symbol-runtime-live.sh"
direct_family_lib="${repo_root}/scripts/lib/ifa/direct-family-live.sh"; direct_family_cloud_lib="${repo_root}/scripts/lib/ifa/direct-family-live-cloud-resource.sh"; direct_family_built_from_lib="${repo_root}/scripts/lib/ifa/direct-family-live-built-from.sh"; direct_family_crc_image_lib="${repo_root}/scripts/lib/ifa/direct-family-live-cloud-resource-container-image.sh"; direct_family_xplane_lib="${repo_root}/scripts/lib/ifa/direct-family-live-crossplane-satisfied-by.sh"; direct_family_derived_from_lib="${repo_root}/scripts/lib/ifa/direct-family-live-derived-from.sh"; direct_family_obscov_lib="${repo_root}/scripts/lib/ifa/direct-family-live-observability-coverage.sh"; direct_family_ciproc_lib="${repo_root}/scripts/lib/ifa/direct-family-live-code-interproc-evidence.sh"; direct_family_ctaint_lib="${repo_root}/scripts/lib/ifa/direct-family-live-code-taint-evidence.sh"; direct_family_incident_lib="${repo_root}/scripts/lib/ifa/direct-family-live-incident-routing-evidence.sh"; direct_family_pub_lib="${repo_root}/scripts/lib/ifa/direct-family-live-publishes.sh"; direct_family_rdecl_lib="${repo_root}/scripts/lib/ifa/direct-family-live-runtime-declaration.sh"; direct_family_secgroup_lib="${repo_root}/scripts/lib/ifa/direct-family-live-security-group-reachability.sh"; direct_family_s3grant_lib="${repo_root}/scripts/lib/ifa/direct-family-live-s3-external-principal-grant.sh"  # packed for the 500-line cap
vault_family_lib="${repo_root}/scripts/lib/ifa/vault-family-live.sh"
fixtures_lib="${repo_root}/scripts/lib/ifa/family-fixtures.sh"; fixtures_advisory_lib="${repo_root}/scripts/lib/ifa/family-fixtures-advisory-group.sh"  # advisory_group split (#10466)
require_helpers_lib="${repo_root}/scripts/tests/test-ifa-determinism-require-helpers.sh"
family_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-family-cases.sh"
maintenance_family_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-maintenance-family-cases.sh"; post_delta_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-post-delta-cases.sh"; direct_leaf_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-direct-leaf-cases.sh"  # packed for the 500-line cap
registry_lockstep_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh"
family_registry_pins_lib="${repo_root}/scripts/tests/test-ifa-family-registry-derived-pins-cases.sh"
teeth_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-teeth-cases.sh"; drain_dump_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-drain-dump-cases.sh"; pin_behaviour_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-pin-behaviour-cases.sh"; private_data_cases_lib="${repo_root}/scripts/tests/test-ifa-determinism-private-data-cases.sh"; private_data_pattern_lib="${repo_root}/scripts/lib/ifa/private-data-pattern.sh"; dead_command_lib="${repo_root}/scripts/lib/ifa/dead-command-line.sh"  # packed for the 500-line cap
# registry_family_lib (ifa_family_registry.sh) is used by both
# test-ifa-determinism-family-cases.sh (the shared-cell drive/assert loop's
# totality check) and test-ifa-family-registry-derived-pins-cases.sh (its own
# internal source + totality check), so it is declared once here at
# top level rather than locally in either consumer.
registry_family_lib="${repo_root}/scripts/lib/ifa/family-registry.sh"
workflow="${repo_root}/.github/workflows/ifa-proofs.yml"
registry_root="${repo_root}/specs/ci-gates.v1.yaml"
registry="$(mktemp)"
# shellcheck source=scripts/lib/common/ci-gates-resolved-fixtures.sh
. "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
ci_gates_flat_view "${registry_root}" "${registry}" "${repo_root}"
trap 'rm -f "${registry}"' EXIT
fail() { printf 'test-verify-ifa-determinism: %s\n' "$*" >&2; exit 1; }
[[ -f "${script}" ]] || fail "missing ${script}"
[[ -x "${script}" ]] || fail "verify-ifa-determinism.sh must be executable"
[[ -f "${lib}" ]] || fail "missing ${lib}"
[[ -f "${lifecycle_lib}" ]] || fail "missing ${lifecycle_lib}"
[[ -f "${delta_lib}" ]] || fail "missing ${delta_lib}"
[[ -f "${code_call_lib}" ]] || fail "missing ${code_call_lib}"
[[ -f "${documentation_lib}" ]] || fail "missing ${documentation_lib}"
[[ -f "${deployable_unit_lib}" ]] || fail "missing ${deployable_unit_lib}"
[[ -f "${deployable_unit_diagnostics_lib}" ]] || fail "missing ${deployable_unit_diagnostics_lib}"
[[ -f "${deployable_unit_converge_lib}" ]] || fail "missing ${deployable_unit_converge_lib}"
[[ -f "${rationale_lib}" ]] || fail "missing ${rationale_lib}"
[[ -f "${fixtures_lib}" ]] || fail "missing ${fixtures_lib}"; [[ -f "${require_helpers_lib}" ]] || fail "missing ${require_helpers_lib}"
[[ -f "${family_cases_lib}" ]] || fail "missing ${family_cases_lib}"
[[ -f "${maintenance_family_cases_lib}" ]] || fail "missing ${maintenance_family_cases_lib}"; [[ -f "${post_delta_cases_lib}" ]] || fail "missing ${post_delta_cases_lib}"; [[ -f "${direct_leaf_cases_lib}" ]] || fail "missing ${direct_leaf_cases_lib}"
[[ -f "${registry_lockstep_cases_lib}" ]] || fail "missing ${registry_lockstep_cases_lib}"; [[ -f "${family_registry_pins_lib}" ]] || fail "missing ${family_registry_pins_lib}"
[[ -f "${teeth_cases_lib}" ]] || fail "missing ${teeth_cases_lib}"; [[ -f "${drain_dump_cases_lib}" ]] || fail "missing ${drain_dump_cases_lib}"; [[ -f "${pin_behaviour_cases_lib}" ]] || fail "missing ${pin_behaviour_cases_lib}"; [[ -f "${private_data_cases_lib}" ]] || fail "missing ${private_data_cases_lib}"; [[ -f "${private_data_pattern_lib}" ]] || fail "missing ${private_data_pattern_lib}"; [[ -f "${dead_command_lib}" ]] || fail "missing ${dead_command_lib}"
[[ -f "${registry_family_lib}" ]] || fail "missing ${registry_family_lib}"
[[ -f "${workflow}" ]] || fail "missing ${workflow}"
[[ -f "${registry}" ]] || fail "missing ${registry}"
# Both files parse under bash -n.
bash -n "${script}" || fail "verify-ifa-determinism.sh has a syntax error"
bash -n "${lib}" || fail "ifa_determinism_common.sh has a syntax error"
bash -n "${lifecycle_lib}" || fail "ifa_determinism_lifecycle.sh has a syntax error"
bash -n "${delta_lib}" || fail "ifa_sql_delta_live.sh has a syntax error"
bash -n "${code_call_lib}" || fail "ifa_code_call_live.sh has a syntax error"
bash -n "${documentation_lib}" || fail "ifa_documentation_live.sh has a syntax error"
bash -n "${deployable_unit_lib}" || fail "ifa_deployable_unit_live.sh has a syntax error"
bash -n "${deployable_unit_diagnostics_lib}" || fail "ifa_deployable_unit_live_diagnostics.sh has a syntax error"
bash -n "${deployable_unit_converge_lib}" || fail "ifa_deployable_unit_live_converge.sh has a syntax error"
bash -n "${rationale_lib}" || fail "ifa_rationale_live.sh has a syntax error"
bash -n "${fixtures_lib}" || fail "ifa_family_fixtures.sh has a syntax error"
bash -n "${require_helpers_lib}" || fail "test-ifa-determinism-require-helpers.sh has a syntax error"
bash -n "${family_cases_lib}" || fail "test-ifa-determinism-family-cases.sh has a syntax error"
bash -n "${maintenance_family_cases_lib}" || fail "test-ifa-determinism-maintenance-family-cases.sh has a syntax error"; bash -n "${post_delta_cases_lib}" || fail "test-ifa-determinism-post-delta-cases.sh has a syntax error"; bash -n "${direct_leaf_cases_lib}" || fail "test-ifa-determinism-direct-leaf-cases.sh has a syntax error"
bash -n "${registry_lockstep_cases_lib}" || fail "test-ifa-determinism-registry-lockstep-cases.sh has a syntax error"
bash -n "${family_registry_pins_lib}" || fail "test-ifa-family-registry-derived-pins-cases.sh has a syntax error"
bash -n "${teeth_cases_lib}" || fail "test-ifa-determinism-teeth-cases.sh has a syntax error"; bash -n "${drain_dump_cases_lib}" || fail "test-ifa-determinism-drain-dump-cases.sh has a syntax error"; bash -n "${pin_behaviour_cases_lib}" || fail "test-ifa-determinism-pin-behaviour-cases.sh has a syntax error"; bash -n "${private_data_cases_lib}" || fail "test-ifa-determinism-private-data-cases.sh has a syntax error"; bash -n "${private_data_pattern_lib}" || fail "ifa_private_data_pattern.sh has a syntax error"; bash -n "${dead_command_lib}" || fail "ifa_dead_command_line.sh has a syntax error"
bash -n "${registry_family_lib}" || fail "ifa_family_registry.sh has a syntax error"
# This mirror needs the same guard as its fault-injection sibling. The fault
# side has always asserted on both itself (test-verify-ifa-fault-injection.sh
# BASH_SOURCE[0]) and the gate script under test (verify-ifa-fault-injection.sh
# ${script}); this determinism mirror asserted only on the gate script below,
# so test-verify-ifa-determinism.sh itself could drift over the cap with
# nothing to catch it -- which is exactly how it reached 508 lines before this
# split. `filecap-all` does not close the hole either -- it walks
# `git ls-files 'go/*.go'` and never sees shell.
[[ "$(wc -l <"${BASH_SOURCE[0]}" | tr -d '[:space:]')" -lt 500 ]] \
	|| fail "test-verify-ifa-determinism.sh must stay under 500 lines"
[[ "$(wc -l <"${script}" | tr -d '[:space:]')" -lt 500 ]] \
	|| fail "verify-ifa-determinism.sh must stay under 500 lines"
# _ifa_det_count_code_matches counts lines of ${2} where ${1} appears in the CODE
# portion -- before any `#` -- skipping lines that start with one. Mirrors the
# same-shaped helper in test-ifa-fault-injection-assertions.sh for the same
# reason: the bare `rg --fixed-strings` form was satisfied by a COMMENT quoting
# its needle. Proven on this file's own pins -- prefixing both occurrences of the
# shared_cell guard with `# DISABLED: ` left the mirror green while the drive
# loop stopped skipping non-shared_cell families. Truncating at `#` also stops
# `true  # was: X`; a `#` inside quotes can only make a pin RED, never pass.
# Whole-line form, sharing the comment and heredoc rules. `rg --line-regexp` is
# comment-immune but NOT heredoc-immune: a heredoc line equal to the needle
# satisfies it, as the behavioural probe caught.
# The null-command rule both counters use (#6194); see ifa_dead_command_line.sh.
# shellcheck source=scripts/lib/ifa/dead-command-line.sh
source "${dead_command_lib}"
_ifa_det_count_code_lines_exact() {
	local needle="$1" file="$2" n=0 line stripped heredoc=""
	while IFS= read -r line || [[ -n "${line}" ]]; do
		stripped="${line#"${line%%[![:space:]]*}"}"
		if [[ -n "${heredoc}" ]]; then
			[[ "${stripped}" == "${heredoc}" ]] && heredoc=""
			continue
		fi
		[[ "${stripped}" == "#"* ]] && continue
		ifa_is_dead_command_line "${stripped}" && continue
		if [[ "${line}" =~ \<\<-?[[:space:]]*\\?[\'\"]?([A-Za-z_][A-Za-z0-9_-]*)[\'\"]?[[:space:]]*([0-9]*[\<\>\|\;\&\)].*|[[:space:]]+#.*)?$ ]]; then
			heredoc="${BASH_REMATCH[1]}"
		fi
		[[ "${stripped}" == "${needle}" ]] && n=$((n + 1))
	done < "${file}"
	printf '%s\n' "${n}"
}
_ifa_det_count_code_matches() {
	local needle="$1" file="$2" mode="${3:-count}" n=0 line_no=0 line stripped code heredoc="" matches=""
	[[ "${mode}" == "count" || "${mode}" == "lines" ]] || return 2
	while IFS= read -r line || [[ -n "${line}" ]]; do
		line_no=$((line_no + 1))
		stripped="${line#"${line%%[![:space:]]*}"}"
		# Heredoc bodies are data, not code: a real call moved into a dead heredoc
		# was proven to satisfy every pin while never executing.
		if [[ -n "${heredoc}" ]]; then
			[[ "${stripped}" == "${heredoc}" ]] && heredoc=""
			continue
		fi
		[[ "${stripped}" == "#"* ]] && continue
		ifa_is_dead_command_line "${stripped}" && continue
		if [[ "${line}" =~ \<\<-?[[:space:]]*\\?[\'\"]?([A-Za-z_][A-Za-z0-9_-]*)[\'\"]?[[:space:]]*([0-9]*[\<\>\|\;\&\)].*|[[:space:]]+#.*)?$ ]]; then
			heredoc="${BASH_REMATCH[1]}"
		fi
		# Truncate at a `#` that STARTS A WORD (preceded by whitespace), which is
		# what shell treats as a comment. A blanket `%%#*` also cut at `${#arr[@]}`
		# and `${var#prefix}`, making any line using those unpinnable -- it silently
		# broke the floor pin added this round, which is exactly the kind of guard
		# that must stay pinnable.
		# Bash starts a comment at `#` after ANY unquoted metacharacter, not only
		# whitespace: `;` `|` `&` `(` `)` `<` `>` all do it. Cutting only at
		# whitespace-then-`#` let `:;#trap ifa_det_cleanup EXIT` read as live code,
		# which reproduced on HEAD the exact defect the previous round closed --
		# the shell checker does not flag it, `bash -n` passes, and no gate runs it
		# on these scripts, so nothing else would have caught it.
		# Code portion, with `#` a comment only outside quotes. The plain expansion
		# this replaces cut inside them, losing the live half of
		# `: "see #6194" && <call>` (see ifa_dead_command_line.sh).
		ifa_code_portion "${line}"; code="${IFA_CODE_PORTION}"
		if [[ "${code}" == *"${needle}"* ]]; then
			n=$((n + 1))
			matches+="${line_no}"$'\n'
		fi
	done < "${file}"
	if [[ "${mode}" == "lines" ]]; then
		printf '%s' "${matches}"
	else
		printf '%s\n' "${n}"
	fi
}
_ifa_det_unique_code_match_line() {
	local lines
	lines="$(_ifa_det_count_code_matches "$1" "$2" lines)" || return 1
	[[ "${lines}" =~ ^[0-9]+$ ]] || return 1
	printf '%s\n' "${lines}"
}
# require pins a needle ANYWHERE in the gate, comments included. Exactly THREE
# call sites still use it, and all three deliberately bind FRAMING that exists
# only as prose: the contention ledger-regression rationale, the combined
# baseline drive inventory, and the optional contention drive inventory. Do NOT
# route those through require_code -- a prose pin demanding the text be code can
# never pass.
#
# Everything else binds code and uses require_code. An earlier version of this
# comment claimed only one pin bound framing; a review counted 66 of 69 call
# sites still binding code through this weaker form, and proved one live:
# commenting out `trap ifa_det_cleanup EXIT` left `require "exit trap"`
# satisfied. The split was established empirically -- every call site was moved
# to require_code and only the three that genuinely could not pass were moved
# back.
require() {
	local label="$1" needle="$2"
	rg --fixed-strings --quiet -- "${needle}" "${script}" || fail "missing ${label}: ${needle}"
}
# require_code pins a needle that must be LIVE CODE, not prose about code. Use it
# for anything asserting the gate DOES something; use require above only for
# framing. Proven necessary: prefixing both occurrences of the shared_cell guard
# with `# DISABLED: ` left this mirror green while the drive loop stopped
# skipping non-shared_cell families.
require_code() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${script}")" -ge 1 ]] \
		|| fail "missing ${label}, or it survives only inside a comment: ${needle}"
}
# require_fixture asserts a needle that lives in the shared family-fixtures lib
# the gate sources, not in the gate script: the committed cassette and
# expected-set paths plus their fail-fast existence guards. Kept separate from
# require() so moving anything ELSE out of the gate script still fails.
# require_line pins a WHOLE line, so a needle that also appears inside a comment
# cannot satisfy it. Strict mode needs this: the gate script names
# `set -euo pipefail` in its bash>=4.4 header comment as well as running it, so
# the fixed-strings form still passed with the real line deleted.
require_line() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_lines_exact "${needle}" "${script}")" -ge 1 ]] \
		|| fail "missing ${label}, or it survives only inside a comment or heredoc: ${needle}"
}
require_fixture() {  # fixtures span ifa_family_fixtures.sh + its advisory_group sibling (#10466)
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${fixtures_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${fixtures_advisory_lib}")" -ge 1 ]] || fail "missing ${label} (fixtures lib): ${needle}, or it survives only inside a comment"
}
# Per-family require_*_lib() helpers (require_lib, require_lifecycle_lib,
# require_delta_lib, require_code_call_lib, require_documentation_lib,
# require_deployable_unit_lib, require_rationale_lib, require_codeowners_lib,
# require_submodule_pin_lib) live in a sourced module so this structural
# verifier stays below 500 lines (mirroring the fault-injection sibling's
# per-mechanism case-module split). They call _ifa_det_count_code_matches
# above and the *_lib path variables declared at the top of this file.
# shellcheck source=scripts/tests/test-ifa-determinism-require-helpers.sh
source "${require_helpers_lib}"
require_inheritance_lib() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${inheritance_lib}")" -ge 1 ]] \
		|| fail "missing ${label} (inheritance lib): ${needle}, or it survives only inside a comment"
}

require_shell_exec_lib() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${shell_exec_lib}")" -ge 1 ]] \
		|| fail "missing ${label} (shell-exec lib): ${needle}, or it survives only inside a comment"
}

# The DIRECT families span four lib files since the slice C/D splits, so one
# helper covers all four. Their needles still name each family's own domain,
# so a shared file cannot let one family's coverage stand in for the other's.
require_direct_family_lib() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${direct_family_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_cloud_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_built_from_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_crc_image_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_xplane_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_derived_from_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_ciproc_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_ctaint_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_obscov_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_incident_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_pub_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_rdecl_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_secgroup_lib}")" -ge 1 || "$(_ifa_det_count_code_matches "${needle}" "${direct_family_s3grant_lib}")" -ge 1 ]] \
		|| fail "missing ${label} (direct-family lib): ${needle}, or it survives only inside a comment"
}

# Strict mode and self-cleanup.
require_line "strict mode" "set -euo pipefail"
require_code "exit trap" "trap ifa_det_cleanup EXIT"
# The bash>=4.4 precondition guard MUST stay: under bash 3.2 a nounset abort is
# masked by the exit trap above as a false PASS. Pin the exact check so a
# refactor cannot silently drop it.
require_code "bash>=4.4 guard (masking-safe)" "requires bash >= 4.4"
require_code "sources shared lib" "scripts/lib/ifa/determinism-common.sh"
require_code "sources lifecycle lib" "scripts/lib/ifa/determinism-lifecycle.sh"
require_code "sources SQL delta-live lib" "scripts/lib/ifa/sql-delta-live.sh"
require_code "sources code-call live lib" "scripts/lib/ifa/code-call-live.sh"
require_code "sources documentation live lib" "scripts/lib/ifa/documentation-live.sh"
require_code "sources deployable-unit live lib" "scripts/lib/ifa/deployable-unit-live.sh"
require_code "sources deployable-unit diagnostics lib" "scripts/lib/ifa/deployable-unit-live-diagnostics.sh"
require_code "sources deployable-unit converge lib" "scripts/lib/ifa/deployable-unit-live-converge.sh"
require_code "sources rationale live lib" "scripts/lib/ifa/rationale-live.sh"
require_code "sources inheritance live lib" "scripts/lib/ifa/inheritance-live.sh"
require_code "sources shell-exec live lib" "scripts/lib/ifa/shell-exec-live.sh"
require_code "sources symbol-runtime live lib" "scripts/lib/ifa/symbol-runtime-live.sh"
# Background pids must be recorded in the PARENT shell (printf -v in the lib),
# or the cleanup trap reaps nothing on a failure path and leaks host processes.
require_lib "parent-shell pid capture" "printf -v"
# Failure must surface the host-binary logs before the work dir is removed.
require_lifecycle_lib "failure log dump" "host binary logs (failure)"
require_code "--no-compose flag" "--no-compose"
require_code "--keep flag" "--keep"

# Isolation: a Compose project name and non-default ports distinct from every
# sibling verify-ifa-*.sh script and verify-golden-corpus-gate.sh's own
# defaults, so a run of this script cannot collide with any of them.
require_code "isolated compose project default" 'DETERMINISM_COMPOSE_PROJECT:=eshu-ifa-determinism-$$'
# Bind the BRING-UP line, not the bare -p flag: the teardown two hundred lines
# below carries the same flag, so the old needle stayed satisfied with the whole
# `up -d` deleted and the gate never starting its stack at all (#6161).
require_code "compose -p flag on up" 'bash scripts/ci/compose.sh -p "${DETERMINISM_COMPOSE_PROJECT}" -f "${compose_file}" -- up -d "${IFA_GRAPH_SERVICE}" postgres'
for reserved in \
	'ESHU_POSTGRES_PORT:=15432' 'NEO4J_BOLT_PORT:=7687' 'NEO4J_HTTP_PORT:=7474' \
	'ESHU_POSTGRES_PORT:=15532' 'NEO4J_BOLT_PORT:=7788' 'NEO4J_HTTP_PORT:=7575' \
	'ESHU_POSTGRES_PORT:=15635' 'NEO4J_BOLT_PORT:=7792' 'NEO4J_HTTP_PORT:=7679'; do
	if rg --fixed-strings --quiet -- "${reserved}" "${script}"; then
		fail "must not reuse a sibling verify-ifa-*.sh / verify-golden-corpus-gate.sh default port: ${reserved}"
	fi
done
# The port overrides MUST be exported, not just set: docker-compose.yaml's
# "ports" mapping interpolates them from the environment `docker compose`
# inherits, not from this script's own shell variables.
require_code "exported Postgres port override" 'export ESHU_POSTGRES_PORT='
require_code "exported Neo4j bolt port override" 'export NEO4J_BOLT_PORT='
require_code "exported Neo4j http port override" 'export NEO4J_HTTP_PORT='

# The determinism matrix itself: N in {1, 2, 4}, driven through the same
# cassette every sibling Ifá P3 script uses.
require_code "worker-count matrix N in {1,2,4}" "worker_counts=(1 2 4)"
require_code "demo-org cassette" "testdata/cassettes/gcpcloud/supply-chain-demo.json"
# Bind the DEMO-ORG drive specifically. The synth-multiscope and contention
# drives use the same verb, so the shared needle stayed green with the primary
# cassette drive -- the one the whole matrix rests on -- replaced by `true`.
# Each sibling drive is anchored by its own distinctive -projects/-seed args.
require_code "drive verb invocation" '"${bin_dir}/eshu-ifa" drive -cassette "${cassette}" -workers "${n}"'
require_code "ifa binary build" "ifa_det_build_bin \"\${bin_dir}\" ifa"
require_code "projector drain" 'eshu-ingester" --role=project'
require_code "reducer drain" "eshu-reducer"
require_code "gate binary" "eshu-golden-corpus-gate"
require_code "drains phase" "-phase=drains"
require_code "snapshot contract" "testdata/golden/e2e-20repo-snapshot.json"

# Synth-multiscope cassette (issue #4396 slice 6b): generated ONCE before the
# cell loop via `ifa synth-cassette`, then driven into every cell via a
# SECOND `ifa drive` call alongside the unmodified demo-org cassette — this is
# what makes -workers N non-inert (a single-scope cassette gives the driver
# exactly one work unit for any N).
# EXACTLY TWO: the synth-multiscope cassette and the #5007 contention cassette
# are generated by identical invocation lines, so a -ge 1 pin stayed green with
# one of the two never built.
require_code_count "synth-cassette verb invocation, multiscope and contention" '"${bin_dir}/eshu-ifa" synth-cassette' 2
require_code "synth-cassette seed flag" "-seed \"\${SYNTH_MULTISCOPE_SEED}\""
require_code "synth-cassette projects flag" "-projects \"\${SYNTH_MULTISCOPE_PROJECTS}\""
require_code "synth-cassette resources flag" "-resources \"\${SYNTH_MULTISCOPE_RESOURCES}\""
require_code "synth-cassette generated before the cell loop" "synth_cassette=\"\${work_dir}/synth-multiscope.json\""
require_code "second drive invocation into the same cell" 'eshu-ifa" drive -cassette "${synth_cassette}" -workers "${n}"'
require_code "combined-graph digest framing" "demo-org + synth-multiscope + SQL family + code-call family"

# Per-family static structural cases (SQL relationship, code_calls,
# deployable_unit_edges, rationale_edges, documentation_edges) live in a
# sourced case module so this structural verifier stays below 500 lines
# (mirroring the fault-injection sibling's per-family case-module split).
# The maintenance-backed families (repo_dependency, workload_dependency) were
# split OUT of that module into their own sibling once it crossed the cap.
# Sourced before family cases: run_ifa_determinism_family_cases invokes both the maintenance and direct-leaf cases from inside its own body.
# shellcheck source=scripts/tests/test-ifa-determinism-maintenance-family-cases.sh
source "${maintenance_family_cases_lib}"
# shellcheck source=scripts/tests/test-ifa-determinism-post-delta-cases.sh
source "${post_delta_cases_lib}"
# shellcheck source=scripts/tests/test-ifa-determinism-direct-leaf-cases.sh
source "${direct_leaf_cases_lib}"
# shellcheck source=scripts/tests/test-ifa-determinism-family-cases.sh
source "${family_cases_lib}"
run_ifa_determinism_family_cases

# CI-gate registry/workflow lockstep cases (the real ci-gates registry
# matcher, not a text grep) live in a sourced case module so this structural
# verifier stays below 500 lines (mirroring the fault-injection sibling's
# per-mechanism case-module split).
# shellcheck source=scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh
source "${registry_lockstep_cases_lib}"
run_ifa_determinism_registry_lockstep_cases

# Family-registry derived-pins cases (#6147 PR-0): independent, hand-derived
# blocker_kind/wait_stage/wait_key pins for every family scripts/lib/ifa/family-registry.sh
# declares, proven against the reducer handler source rather than copied back
# out of the registry -- so a wrong registry declaration is actually caught,
# not vacuously restated. Lives in its own module (owned separately from this
# split) so its expected-value derivation stays independent of whoever writes
# the registry; wired here the same way as the two case modules above.
# registry_family_lib is a top-level path variable (declared above, shared
# with test-ifa-determinism-family-cases.sh's own registry totality check);
# this module still validates it itself before sourcing it (see
# run_ifa_family_registry_pins_cases's own ${registry_family_lib} guard
# below) rather than trusting the caller silently.
# shellcheck source=scripts/tests/test-ifa-family-registry-derived-pins-cases.sh
source "${family_registry_pins_lib}"
run_ifa_family_registry_pins_cases

# Fixture-wiring cases: for every family the registry enumerates, its
# CASSETTE_VAR/EXPECTED_VAR pointer must actually resolve -- not just be
# declared -- to a non-empty, on-disk fixture in ifa_family_fixtures.sh.
# Catches a family whose registry row and fault cells reference a
# CASSETTE_VAR/EXPECTED_VAR that fixtures_lib never assigns, which both live
# gates would otherwise discover only at runtime, under set -euo pipefail,
# as a fatal "unbound variable" (#6002). Same module as the pins cases above.
run_ifa_family_registry_fixture_wiring_cases

# #5007 contention cassette (opt-in --contention): the overlapping-identity
# fixture whose K scopes share one CloudResource uid set, so the cross-scope
# writers contend and the owner ledger must keep the digest identical across
# N=1/2/4. Generated via `ifa synth-cassette -overlap -divergent` and driven as
# an optional seventh drive, behind --contention so it cannot alter the default matrix.
require_code "--contention flag" "--contention"
require_code "contention overlap generation" '-overlap -divergent'
require_code "contention seed flag" "-seed \"\${SYNTH_CONTENTION_SEED}\""
require_code "contention projects flag" "-projects \"\${SYNTH_CONTENTION_PROJECTS}\""
require_code "contention cassette generated once" 'contention_cassette="${work_dir}/contention.json"'
require_code "optional seventh drive of the contention cassette" 'eshu-ifa" drive -cassette "${contention_cassette}" -workers "${n}"'
require "contention ledger-regression framing" "graph-level contention"
contention_contract="$(rg -U --pcre2 --only-matching '(?ms)^# #5007 contention cassette.*?^require "contention ledger-regression framing"[^\n]*$' "${BASH_SOURCE[0]}")"
if [[ "${contention_contract}" == *"THIRD drive"* \
	|| "${contention_contract}" == *"third drive"* ]]; then
	fail "contention contract still describes the pre-family third-drive position"
fi

# Populated-then-drained guard per cell: a 0/0 reading before anything was
# ever enqueued would pass on a vacuous drain.
require_code "drive-populated guard" "vacuous drain proof"
require "combined baseline drive inventory" "After the six baseline drives"
require "optional contention drive inventory" "the optional seventh contention drive"
if rg --fixed-strings --quiet -- "Fourth drive" "${script}" \
	|| rg --fixed-strings --quiet -- "Prove both drives" "${script}"; then
	fail "determinism verifier still describes the pre-family drive count"
fi
require_code "fact_work_items populated check" "SELECT count(*) FROM fact_work_items;"

# Fresh-DB-per-cell: every cell must tear its OWN stack down before the next
# cell starts, not only once at the very end — this is what makes each N a
# genuinely independent, fresh-database run rather than an incremental replay
# onto the previous cell's data.
require_code "per-cell fresh-stack teardown" "fresh stack for the next cell"
require_code "per-cell down -v inside the loop" 'bash scripts/ci/compose.sh -p "${DETERMINISM_COMPOSE_PROJECT}" -f "${compose_file}" -- down -v'

# Graph-truth capture and the digest-equality assertion.
require_code "graph-dump full-bytes capture" "graph-dump -out"
# Two occurrences, and this stays -ge 1 deliberately: the second is the `|| die`
# message beside the call. Seeded both -- mangling the real call reds on the
# separate exactly-one-executable-anchor guard, mangling the message does not
# and should not (#6161 audit).
require_code "graph-dump digest capture" "graph-dump -digest"
require_code "digest storage per N" "digests[\${n}]="
require_code "digest mismatch detection" "MISMATCH:"
require_code "full-bytes diff on divergence" "diff -u"
require_code "failure-artifact framing" "failure artifact"
# Pinned to the DIE plus the divergence-specific text, not the bare phrase.
# "graph-determinism matrix FAILED" alone matches three places -- a comment,
# the --teeth branch, and the real assertion -- so any two of them satisfied
# it and downgrading the real `die` to `log`, message unchanged, kept the
# mirror green. That is precisely the "do NOT normalize this away" drift the
# asserted line itself warns against.
require_code "hard failure on divergence" '|| die "graph-determinism matrix FAILED: digests diverged across worker counts'
require_code "no-normalize-away directive" "do NOT lower N, retry, or otherwise normalize this away"

# Per-cell wall time is reported.
require_code "per-cell wall time capture" "cell_end - cell_start"
# Two identical printf lines in the two summary blocks. Left as -ge 1 on
# purpose: this is reporting, not proof, so losing one costs a line of output
# and nothing else (#6161 audit).
require_code "wall time in PASS reporting" "wall=%ss"

# The drain must be polled by the gate binary, not slept.
if rg --quiet --pcre2 'sleep\s+\$\{?GATE_DRAIN' "${script}"; then
	fail "drain must be polled by the gate, not slept"
fi

# --teeth (#4396 slice 6): the acceptance clause's negative-path proof that
# the matrix catches a deliberately non-idempotent write, built behind a Go
# build tag so it never ships in a normal/CI/production binary. Lives in its
# own sourced case module (mirroring the family/registry/pins splits above) to
# keep this structural verifier under the repository's 500-line cap.
# shellcheck source=scripts/tests/test-ifa-determinism-teeth-cases.sh
source "${teeth_cases_lib}"; source "${drain_dump_cases_lib}"
run_ifa_determinism_teeth_cases; run_ifa_determinism_drain_dump_cases  # #11228 drain-failure dump

# No private data: hostnames, IPs, cloud account IDs, keys, internal paths.
# The scan derives its own file list, so it lives in a sourced case module for
# the same reason the teeth and pin-behaviour checks do -- this mirror sits
# against the 500-line cap and a scan plus its floor is one coherent unit.
# Sourced HERE, not at the top, because the *_lib derivation inside it reads
# `compgen -v`: it must see every case module's variables already bound.
# shellcheck source=scripts/lib/ifa/private-data-pattern.sh
source "${private_data_pattern_lib}"
# shellcheck source=scripts/tests/test-ifa-determinism-private-data-cases.sh
source "${private_data_cases_lib}"
run_ifa_determinism_private_data_cases "${BASH_SOURCE[0]}"
# Pin this gate's OWN call site, the same way the pin-behaviour call below is
# pinned: deleting the two lines above would otherwise take the whole
# private-data scan with it and leave this mirror green. EXACTLY THREE (the
# call, this needle, and the name in the message) because an in-file pin is
# always satisfied by its own line.
[[ "$(_ifa_det_count_code_matches 'run_ifa_determinism_private_data_cases' "${BASH_SOURCE[0]}")" -eq 3 ]] \
	|| fail "this mirror no longer calls run_ifa_determinism_private_data_cases (expected the call, this pin, and the name in this message) -- nothing would scan it for private data"

# shellcheck source=scripts/tests/test-ifa-determinism-pin-behaviour-cases.sh
source "${pin_behaviour_cases_lib}"
run_ifa_determinism_pin_behaviour_cases
# Pin this gate's OWN call site: deleting the three lines above would otherwise
# remove the whole behavioural pin check with this mirror still green, and the
# sourced->triggered drift check cannot see a module that stops being sourced.
# EXACTLY THREE (call, this needle, the name in the message below) because an
# in-file pin is always satisfied by its own line.
[[ "$(_ifa_det_count_code_matches 'run_ifa_determinism_pin_behaviour_cases' "${BASH_SOURCE[0]}")" -eq 3 ]] \
	|| fail "this mirror no longer calls run_ifa_determinism_pin_behaviour_cases (expected the call, this pin, and the name in this message) -- nothing would check that its pin helpers bind code"

bash "${repo_root}/scripts/tests/test-ifa-live-gate-determinism-only-cases.sh"
printf 'test-verify-ifa-determinism: pass\n'
