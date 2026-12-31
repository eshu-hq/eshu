#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154
# fail(), fixtures_lib, script, repo_root, and _ifa_det_unique_code_match_line
# are all defined by scripts/tests/test-verify-ifa-determinism.sh (or its earlier
# sourced modules) before this file is sourced; shellcheck cannot see that
# from this file alone.
# Maintenance-backed family static structural cases for
# scripts/tests/test-verify-ifa-determinism.sh, split out of
# scripts/tests/test-ifa-determinism-family-cases.sh to keep that file below
# the repository's 500-line cap (mirroring the fault-injection sibling's own
# mechanism split, e.g. test-ifa-fault-injection-shard-cases.sh's extraction
# of test-ifa-fault-injection-deployable-unit-ordering-cases.sh). Covers the
# repo_dependency (#5999) standalone cell and the workload_dependency (#6003)
# matrix cell -- both maintenance-backed families whose live proof needs a
# bootstrap-index maintenance pass, unlike the plain reducer families in the
# parent module. run_ifa_determinism_maintenance_family_cases is called
# from inside run_ifa_determinism_family_cases's body, in the same position
# this code used to occupy inline, so the repo_dependency/workload_dependency
# narrative still reads in family-lifecycle order relative to
# deployable_unit_edges immediately before it and rationale_edges immediately
# after.
run_ifa_determinism_maintenance_family_cases() {
# repo_dependency is a maintenance-backed standalone proof. It must carry the
# committed seven-edge oracle, rather than being folded into the N matrix.
require_fixture "repo-dependency cassette path" "testdata/cassettes/repodependency/ifa-repo-dependency-family.json"
require_fixture "repo-dependency expected-edge set path" "go/tools/internal/ifa/testdata/repodependency/ifa-repo-dependency-family-expected-edges.json"
require_fixture "repo-dependency cassette existence guard" "repo-dependency cassette not found"
require_fixture "repo-dependency expected-edge set existence guard" "repo-dependency expected-edge set not found"
# Bind and validate the live variables, not only their source text. A
# wrong-but-existing sibling fixture is just as unsafe as a missing path: both
# make the static mirror certify a different artifact than the live cell reads.
# shellcheck source=scripts/lib/ifa_family_fixtures.sh
source "${fixtures_lib}"
repo_dependency_expected_cassette_path="${repo_root}/testdata/cassettes/repodependency/ifa-repo-dependency-family.json"
repo_dependency_expected_edges_path="${repo_root}/go/tools/internal/ifa/testdata/repodependency/ifa-repo-dependency-family-expected-edges.json"
[[ "${repo_dependency_cassette}" == "${repo_dependency_expected_cassette_path}" && -f "${repo_dependency_cassette}" ]] \
	|| fail "repo_dependency cassette binding is not the committed family cassette: ${repo_dependency_cassette}"
[[ "${repo_dependency_expected_edges}" == "${repo_dependency_expected_edges_path}" && -f "${repo_dependency_expected_edges}" ]] \
	|| fail "repo_dependency expected-edge binding is not the committed seven-edge oracle: ${repo_dependency_expected_edges}"
repo_dependency_live_lib="${repo_root}/scripts/lib/ifa_repo_dependency_live.sh"
[[ -f "${repo_dependency_live_lib}" ]] || fail "missing repo_dependency live helper"
for repo_needle in 'ifa_repo_dependency_live_run_standalone_cell()' 'ifa_repo_dependency_live_drive' \
	'ifa_repo_dependency_live_drain pre' 'ifa_repo_dependency_live_assert_gated' \
	'materialize-platform-prerequisite' 'ifa_repo_dependency_live_run_maintenance_pass primary' \
	'ifa_repo_dependency_live_drain post' 'ifa_repo_dependency_live_assert_readiness_state' \
	'-domain repo_dependency -expected "${expected_edges}"'; do
	rg --fixed-strings --quiet -- "${repo_needle}" "${repo_dependency_live_lib}" \
		|| fail "repo_dependency live helper missing ${repo_needle}"
done
repo_standalone_function="$(rg -U --pcre2 --only-matching -- \
	'(?ms)^ifa_repo_dependency_live_run_standalone_cell\(\) \{.*?^\}' \
	"${repo_dependency_live_lib}")"
[[ -n "${repo_standalone_function}" ]] \
	|| fail "repo_dependency standalone function could not be isolated for ordering checks"
[[ "${repo_standalone_function}" != *"postgres_dsn"* ]] \
	|| fail "repo_dependency standalone helper carries an unused postgres_dsn parameter"
repo_drive_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_drive' | cut -d: -f1)"
repo_pre_drain_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_drain pre' | cut -d: -f1)"
repo_gated_log_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- '"reducer-repo-dependency-pre" 1' | cut -d: -f1)"
repo_zero_edge_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_assert_gated' | cut -d: -f1)"
repo_prerequisite_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_materialize_platform_prerequisite' | cut -d: -f1)"
repo_maintenance_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_run_maintenance_pass primary' | cut -d: -f1)"
repo_post_drain_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_drain post' | cut -d: -f1)"
repo_open_log_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- '"reducer-repo-dependency-post" 0' | cut -d: -f1)"
repo_exact_assert_line="$(printf '%s\n' "${repo_standalone_function}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_assert "${bin_dir}" "${expected_edges}"' | cut -d: -f1)"
repo_order_lines="${repo_drive_line} ${repo_pre_drain_line} ${repo_gated_log_line} ${repo_zero_edge_line} ${repo_prerequisite_line} ${repo_maintenance_line} ${repo_post_drain_line} ${repo_open_log_line} ${repo_exact_assert_line}"
[[ "${repo_order_lines}" =~ ^[0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+$ \
	&& "${repo_drive_line}" -lt "${repo_pre_drain_line}" \
	&& "${repo_pre_drain_line}" -lt "${repo_gated_log_line}" \
	&& "${repo_gated_log_line}" -lt "${repo_zero_edge_line}" \
	&& "${repo_zero_edge_line}" -lt "${repo_prerequisite_line}" \
	&& "${repo_prerequisite_line}" -lt "${repo_maintenance_line}" \
	&& "${repo_maintenance_line}" -lt "${repo_post_drain_line}" \
	&& "${repo_post_drain_line}" -lt "${repo_open_log_line}" \
	&& "${repo_open_log_line}" -lt "${repo_exact_assert_line}" ]] \
	|| fail "repo_dependency standalone lifecycle must stay drive -> pre-drain -> gated log/zero-edge proof -> Platform prerequisite -> maintenance -> post-drain -> open log -> exact assertion; got lines ${repo_order_lines}"
# The standalone cell must run strictly AFTER the N-loop (the "done" closing
# it) and BEFORE the digest comparison -- it must never land inside the loop,
# which would fold its bootstrap-index maintenance pass into every N cell's
# digest terminal for a reason unrelated to what that loop tests. The N-loop's
# own "done" is the first bare `done` line AFTER the loop's `for n in
# "${worker_counts[@]}"; do` header (the script also has bare `done` lines
# closing the argument-parsing and --contention/--teeth loops).
n_loop_for_line="$(rg -n --fixed-strings -- 'for n in "${worker_counts[@]}"; do' "${script}" | head -1 | cut -d: -f1 || true)"
n_loop_done_line="$(awk -v start="${n_loop_for_line:-0}" 'NR > start && $0 == "done" { print NR; exit }' "${script}")"
standalone_cell_line="$(rg -n --fixed-strings -- '"${bin_dir}" "${deployable_unit_cassette}" "${deployable_unit_expected_edges}"' "${script}" | cut -d: -f1 || true)"
repo_standalone_line="$(rg -n --fixed-strings -- '"${bin_dir}" "${repo_dependency_cassette}" "${repo_dependency_expected_edges}"' "${script}" | cut -d: -f1 || true)"
compare_digests_line="$(rg -n --fixed-strings -- 'log "compare digests across N=${worker_counts[*]}"' "${script}" | cut -d: -f1 || true)"
[[ "${n_loop_done_line}" =~ ^[0-9]+$ && "${standalone_cell_line}" =~ ^[0-9]+$ && "${compare_digests_line}" =~ ^[0-9]+$ \
	&& "${n_loop_done_line}" -lt "${standalone_cell_line}" && "${standalone_cell_line}" -lt "${compare_digests_line}" ]] \
	|| fail "the deployable_unit_edges standalone cell must run after the N-loop closes and before the digest comparison"
[[ "${repo_standalone_line}" =~ ^[0-9]+$ && "${standalone_cell_line}" -lt "${repo_standalone_line}" && "${repo_standalone_line}" -lt "${compare_digests_line}" ]] \
	|| fail "repo_dependency standalone cell must run after deployable_unit and before digest comparison"

# workload_dependency is maintenance-backed, but unlike repo_dependency it is
# part of the worker-count matrix. Every fresh N stack must drive it with that
# cell's worker count and exact-assert its automatic replay before graph-dump,
# so the workload-owned edges participate in the compared canonical digest.
require_fixture "workload-dependency cassette path" "testdata/cassettes/workloaddependency/ifa-workload-dependency-family.json"
require_fixture "workload-dependency expected-edge set path" "go/tools/internal/ifa/testdata/workloaddependency/ifa-workload-dependency-family-expected-edges.json"
require_fixture "workload-dependency repo-prerequisite expected-edge set path" "go/tools/internal/ifa/testdata/workloaddependency/ifa-workload-dependency-family-repo-prerequisite-expected-edges.json"
require_fixture "workload-dependency cassette existence guard" "workload-dependency cassette not found"
require_fixture "workload-dependency expected-edge existence guard" "workload-dependency expected-edge set not found"
require_fixture "workload-dependency repo-prerequisite existence guard" "workload-dependency repo-prerequisite expected-edge set not found"
workload_dependency_live_lib="${repo_root}/scripts/lib/ifa_workload_dependency_live.sh"
[[ -f "${workload_dependency_live_lib}" ]] || fail "missing workload_dependency live helper"
for workload_needle in 'ifa_workload_dependency_live_run_matrix_cell()' \
	'eshu-ifa" drive -cassette "${cassette}" -workers "${workers}"' \
	'ifa_workload_dependency_live_drain pre' 'ifa_repo_dependency_live_run_maintenance_pass workload-dependency' \
	'ifa_workload_dependency_live_drain repo' 'ifa_workload_dependency_live_assert_repo_prerequisite' \
	'ifa_workload_dependency_live_assert_owned_absent' '-domain workload_dependency -expected "${expected_edges}"'; do
	rg --fixed-strings --quiet -- "${workload_needle}" "${workload_dependency_live_lib}" \
		|| fail "workload_dependency live helper missing ${workload_needle}"
done
workload_matrix_body="$(awk '/^ifa_workload_dependency_live_run_matrix_cell\(\)/,/^}/' "${workload_dependency_live_lib}")"
if printf '%s\n' "${workload_matrix_body}" | rg --quiet --fixed-strings -- 'ifa_workload_dependency_live_reopen_materialization'; then
	fail "workload_dependency matrix cell must rely on automatic replay, not manual reopen"
fi
workload_absent_line="$(printf '%s\n' "${workload_matrix_body}" | rg -n --fixed-strings -- 'ifa_workload_dependency_live_assert_owned_absent "${bin_dir}" pre-maintenance' | cut -d: -f1 || true)"
workload_maintenance_line="$(printf '%s\n' "${workload_matrix_body}" | rg -n --fixed-strings -- 'ifa_repo_dependency_live_run_maintenance_pass workload-dependency' | cut -d: -f1 || true)"
workload_repo_drain_line="$(printf '%s\n' "${workload_matrix_body}" | rg -n --fixed-strings -- 'ifa_workload_dependency_live_drain repo' | cut -d: -f1 || true)"
workload_repo_assert_line="$(printf '%s\n' "${workload_matrix_body}" | rg -n --fixed-strings -- 'ifa_workload_dependency_live_assert_repo_prerequisite' | cut -d: -f1 || true)"
workload_exact_assert_line="$(printf '%s\n' "${workload_matrix_body}" | rg -n --fixed-strings -- 'ifa_workload_dependency_live_assert "${bin_dir}" "${expected_edges}"' | cut -d: -f1 || true)"
workload_order_lines="${workload_absent_line} ${workload_maintenance_line} ${workload_repo_drain_line} ${workload_repo_assert_line} ${workload_exact_assert_line}"
[[ "${workload_order_lines}" =~ ^[0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+$ \
	&& "${workload_absent_line}" -lt "${workload_maintenance_line}" \
	&& "${workload_maintenance_line}" -lt "${workload_repo_drain_line}" \
	&& "${workload_repo_drain_line}" -lt "${workload_repo_assert_line}" \
	&& "${workload_repo_assert_line}" -lt "${workload_exact_assert_line}" ]] \
	|| fail "workload_dependency matrix lifecycle must stay absent -> maintenance -> repo drain -> repo exact assertion -> automatic workload exact assertion; got lines ${workload_order_lines}"
workload_matrix_line="$(_ifa_det_unique_code_match_line 'ifa_workload_dependency_live_run_matrix_cell' "${script}")" \
	|| fail "workload_dependency matrix call must have exactly one executable anchor"
workload_digest_assert_line="$(_ifa_det_unique_code_match_line 'ifa_workload_dependency_live_assert "${bin_dir}" "${workload_dependency_expected_edges}"' "${script}")" \
	|| fail "workload_dependency final assertion must have exactly one executable anchor"
graph_dump_line="$(_ifa_det_unique_code_match_line 'graph-dump -out "${work_dir}/graph-n${n}.dump"' "${script}")" \
	|| fail "canonical graph dump must have exactly one executable anchor"
digest_assignment_line="$(_ifa_det_unique_code_match_line 'digest_n="$("${bin_dir}/eshu-ifa" graph-dump -digest' "${script}")" \
	|| fail "compared digest assignment must have exactly one executable anchor"
workload_matrix_call="$(awk -v start="${workload_matrix_line}" 'NR >= start {print} /workload_dependency: N=.*matrix cell failed/{exit}' "${script}")"
workload_anchor_probe_dir="$(mktemp -d -t ifa-det-workload-anchor.XXXXXX)"
printf '# __ifa_workload_anchor__\n: <<\x27IFAEOF\x27\n__ifa_workload_anchor__\nIFAEOF\n' >"${workload_anchor_probe_dir}/decoys.sh"
printf '# __ifa_workload_anchor__\n: <<\x27IFAEOF\x27\n__ifa_workload_anchor__\nIFAEOF\n__ifa_workload_anchor__\n' >"${workload_anchor_probe_dir}/live.sh"
printf '__ifa_workload_anchor__\n__ifa_workload_anchor__\n' >"${workload_anchor_probe_dir}/duplicate.sh"
! _ifa_det_unique_code_match_line '__ifa_workload_anchor__' "${workload_anchor_probe_dir}/decoys.sh" >/dev/null \
	|| fail "comment/heredoc-only workload ordering anchors must not count"
[[ "$(_ifa_det_unique_code_match_line '__ifa_workload_anchor__' "${workload_anchor_probe_dir}/live.sh")" == "5" ]] \
	|| fail "workload ordering anchor extractor did not return the sole executable line"
! _ifa_det_unique_code_match_line '__ifa_workload_anchor__' "${workload_anchor_probe_dir}/duplicate.sh" >/dev/null \
	|| fail "duplicate executable workload ordering anchors must fail closed"
rm -rf "${workload_anchor_probe_dir}"
workload_layout_is_digest_bound() {
	local loop_start="$1" matrix_line="$2" assert_line="$3" dump_line="$4" loop_done="$5" digest_line="$6"
	[[ "${matrix_line}" =~ ^[0-9]+$ && "${assert_line}" =~ ^[0-9]+$ && "${dump_line}" =~ ^[0-9]+$ && "${digest_line}" =~ ^[0-9]+$ \
		&& "${loop_start}" -lt "${matrix_line}" && "${matrix_line}" -lt "${assert_line}" \
		&& "${assert_line}" -lt "${dump_line}" && "${dump_line}" -lt "${digest_line}" \
		&& "${digest_line}" -lt "${loop_done}" ]]
}
workload_call_uses_current_workers() {
	printf '%s\n' "$1" | rg --quiet --fixed-strings -- '"${n}"'
}
workload_layout_is_digest_bound "${n_loop_for_line}" "${workload_matrix_line}" "${workload_digest_assert_line}" "${graph_dump_line}" "${n_loop_done_line}" "${digest_assignment_line}" \
	|| fail "workload_dependency matrix cell must run inside every N loop before canonical graph output"
workload_call_uses_current_workers "${workload_matrix_call}" \
	|| fail "workload_dependency matrix cell must receive the current worker count"
! workload_layout_is_digest_bound "${n_loop_for_line}" "$((n_loop_done_line + 1))" "${workload_digest_assert_line}" "${graph_dump_line}" "${n_loop_done_line}" "${digest_assignment_line}" \
	|| fail "post-loop workload placement mutation escaped the digest-bound guard"
! workload_layout_is_digest_bound "${n_loop_for_line}" "${workload_matrix_line}" "${workload_digest_assert_line}" "$((workload_digest_assert_line - 1))" "${n_loop_done_line}" "${digest_assignment_line}" \
	|| fail "pre-workload graph-dump mutation escaped the digest-bound guard"
! workload_layout_is_digest_bound "${n_loop_for_line}" "${workload_matrix_line}" "${workload_digest_assert_line}" "${graph_dump_line}" "${n_loop_done_line}" "$((workload_digest_assert_line - 1))" \
	|| fail "early compared-digest mutation escaped the digest-bound guard"
mutated_workload_call="${workload_matrix_call//'"${n}"'/'"1"'}"
! workload_call_uses_current_workers "${mutated_workload_call}" \
	|| fail "fixed-worker workload call mutation escaped the current-worker guard"

# advisory_group (#10466) is winners-fed: the cassette admits a
# committed impact pass's output facts, so each N cell must drain (repo
# nodes land, zero edges), run the production winners rebuild and
# enqueuer, drain again, and only then exact-assert. The absent check
# before the enqueue is the non-vacuity half: without it an enqueue
# that never fired would still compare equal digests of an empty
# family in every cell.
require_fixture "advisory-group cassette path" "testdata/cassettes/advisorygroup/ifa-advisory-group-family.json"
require_fixture "advisory-group expected-edge set path" "go/tools/internal/ifa/testdata/advisorygroup/ifa-advisory-group-family-expected-edges.json"
require_fixture "advisory-group cassette existence guard" "advisory-group cassette not found"
require_fixture "advisory-group expected-edge existence guard" "advisory-group expected-edge set not found"
advisory_group_live_lib="${repo_root}/scripts/lib/ifa_advisory_group_live.sh"
[[ -f "${advisory_group_live_lib}" ]] || fail "missing advisory_group live helper"
for advisory_needle in 'ifa_advisory_group_live_run_matrix_cell()' \
	'eshu-ifa" drive -cassette "${drive_cassette}" -workers "${workers}"' \
	'ifa_advisory_group_live_drain pre' 'ifa_advisory_group_live_assert_absent' \
	'eshu-ifa" enqueue-advisory-groups' 'ifa_advisory_group_live_drain post' \
	'ifa_advisory_group_live_assert_node_union' '-domain advisory_group -expected "${expected_edges}"'; do
	rg --fixed-strings --quiet -- "${advisory_needle}" "${advisory_group_live_lib}" \
		|| fail "advisory_group live helper missing ${advisory_needle}"
done
advisory_matrix_body="$(awk '/^ifa_advisory_group_live_run_matrix_cell\(\)/,/^}/' "${advisory_group_live_lib}")"
advisory_pre_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_drain pre' | cut -d: -f1 || true)"
advisory_absent_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_assert_absent "${bin_dir}" pre-enqueue' | cut -d: -f1 || true)"
advisory_enqueue_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_enqueue "${bin_dir}" "${cassette}"' | cut -d: -f1 || true)"
advisory_post_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_drain post' | cut -d: -f1 || true)"
advisory_assert_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_assert "${bin_dir}" "${expected_edges}"' | cut -d: -f1 || true)"
advisory_union_line="$(printf '%s\n' "${advisory_matrix_body}" | rg -n --fixed-strings -- 'ifa_advisory_group_live_assert_node_union "${bin_dir}" post-enqueue' | cut -d: -f1 || true)"
advisory_order_lines="${advisory_pre_line} ${advisory_absent_line} ${advisory_enqueue_line} ${advisory_post_line} ${advisory_assert_line} ${advisory_union_line}"
[[ "${advisory_order_lines}" =~ ^[0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+\ [0-9]+$ \
	&& "${advisory_pre_line}" -lt "${advisory_absent_line}" \
	&& "${advisory_absent_line}" -lt "${advisory_enqueue_line}" \
	&& "${advisory_enqueue_line}" -lt "${advisory_post_line}" \
	&& "${advisory_post_line}" -lt "${advisory_assert_line}" \
	&& "${advisory_assert_line}" -lt "${advisory_union_line}" ]] \
	|| fail "advisory_group matrix lifecycle must stay pre drain -> absent -> enqueue -> post drain -> exact assertion -> node union; got lines ${advisory_order_lines}"
advisory_matrix_line="$(_ifa_det_unique_code_match_line 'ifa_advisory_group_live_run_matrix_cell' "${script}")" \
	|| fail "advisory_group matrix call must have exactly one executable anchor"
[[ "${advisory_matrix_line}" =~ ^[0-9]+$ && "${n_loop_for_line}" -lt "${advisory_matrix_line}" && "${advisory_matrix_line}" -lt "${graph_dump_line}" ]] \
	|| fail "advisory_group matrix cell must run inside every N loop before canonical graph output"
advisory_matrix_call="$(awk -v start="${advisory_matrix_line}" 'NR >= start {print} /advisory_group: N=.*matrix cell failed/{exit}' "${script}")"
printf '%s\n' "${advisory_matrix_call}" | rg --quiet --fixed-strings -- '"${n}"' \
	|| fail "advisory_group matrix cell must receive the current worker count"

# Stage 2B (#11942): all three maintenance-backed determinism drains must isolate
# pre-maintenance drains with ifa_det_start_pre_maintenance_reducer and keep
# post-maintenance drains (post/repo) on ifa_det_start_bg.
_ifa_det_drain_splits_pre_and_post() {
	local drain_body="$1" reducer_prefix="$2"
	local if_pre_line pre_reducer_line else_line post_reducer_line fi_line
	if_pre_line="$(printf '%s\n' "${drain_body}" | rg -n --fixed-strings -- 'if [[ "${label}" == "pre" ]]; then' | head -1 | cut -d: -f1 || true)"
	pre_reducer_line="$(printf '%s\n' "${drain_body}" | rg -n --fixed-strings -- "ifa_det_start_pre_maintenance_reducer \"\${log_dir}\" \"${reducer_prefix}-\${label}\"" | head -1 | cut -d: -f1 || true)"
	else_line="$(printf '%s\n' "${drain_body}" | rg -n -- '^[[:space:]]*else$' | head -1 | cut -d: -f1 || true)"
	post_reducer_line="$(printf '%s\n' "${drain_body}" | rg -n --fixed-strings -- "ifa_det_start_bg \"\${log_dir}\" \"${reducer_prefix}-\${label}\"" | head -1 | cut -d: -f1 || true)"
	fi_line="$(printf '%s\n' "${drain_body}" | awk -v start="${else_line:-0}" 'NR > start && /^[[:space:]]*fi$/ { print NR; exit }')"
	[[ "${if_pre_line}" =~ ^[0-9]+$ && "${pre_reducer_line}" =~ ^[0-9]+$ \
		&& "${else_line}" =~ ^[0-9]+$ && "${post_reducer_line}" =~ ^[0-9]+$ && "${fi_line}" =~ ^[0-9]+$ \
		&& "${if_pre_line}" -lt "${pre_reducer_line}" \
		&& "${pre_reducer_line}" -lt "${else_line}" \
		&& "${else_line}" -lt "${post_reducer_line}" \
		&& "${post_reducer_line}" -lt "${fi_line}" ]]
}

for drain_spec in \
	"${deployable_unit_converge_lib}|ifa_deployable_unit_live_drain|reducer-deployable-unit" \
	"${repo_dependency_live_lib}|ifa_repo_dependency_live_drain|reducer-repo-dependency" \
	"${workload_dependency_live_lib}|ifa_workload_dependency_live_drain|reducer-workload-dependency"; do
	IFS='|' read -r drain_lib_path drain_fn_name drain_reducer_prefix <<<"${drain_spec}"
	drain_fn_body="$(rg -U --pcre2 --only-matching -- "(?ms)^${drain_fn_name}\\(\\) \\{.*?^\\}" "${drain_lib_path}")"
	[[ -n "${drain_fn_body}" ]] \
		|| fail "could not isolate ${drain_fn_name} in ${drain_lib_path}"
	_ifa_det_drain_splits_pre_and_post "${drain_fn_body}" "${drain_reducer_prefix}" \
		|| fail "${drain_fn_name} in ${drain_lib_path} must start ${drain_reducer_prefix}-\${label} via ifa_det_start_pre_maintenance_reducer on label=pre and ifa_det_start_bg on post-maintenance drains"
	mutated_drain_body="${drain_fn_body/ifa_det_start_pre_maintenance_reducer/ifa_det_start_bg}"
	! _ifa_det_drain_splits_pre_and_post "${mutated_drain_body}" "${drain_reducer_prefix}" \
		|| fail "${drain_fn_name} pre-maintenance drain guard accepted a mutation back to plain ifa_det_start_bg"
done

# Behavioral proof for ifa_det_start_pre_maintenance_reducer and all three
# maintenance-backed drain wrappers: pre drains force the three Stage 2B auto
# maintenance toggles false even when the parent env sets them true, while
# post/repo drains leave parent env untouched. Every assertion carries an
# explicit `|| return 1` / `|| exit 1` because Bash disables `set -e` inside a
# subshell guarded by `|| fail`.
(
	# shellcheck source=scripts/lib/ifa_determinism_common.sh
	source "${lib}" || exit 1
	# shellcheck source=scripts/lib/ifa_deployable_unit_live_converge.sh
	source "${deployable_unit_converge_lib}" || exit 1
	# shellcheck source=scripts/lib/ifa_repo_dependency_live.sh
	source "${repo_dependency_live_lib}" || exit 1
	# shellcheck source=scripts/lib/ifa_workload_dependency_live.sh
	source "${workload_dependency_live_lib}" || exit 1

	probe_dir="$(mktemp -d -t ifa-det-pre-maint-probe.XXXXXX)" || exit 1
	bg_pids=()
	ifa_det_bg_labels=()
	cleanup_probe() {
		local pid
		for pid in "${bg_pids[@]:-}"; do
			kill "${pid}" >/dev/null 2>&1 || true
		done
		wait >/dev/null 2>&1 || true
		rm -rf "${probe_dir}"
	}
	trap cleanup_probe EXIT

	bin_dir="${probe_dir}/bin"
	mkdir -p "${bin_dir}" || exit 1
	cat >"${bin_dir}/eshu-reducer" <<'EOF' || exit 1
#!/usr/bin/env bash
printf 'ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED=%s\n' "${ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED-<unset>}"
printf 'ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED=%s\n' "${ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED-<unset>}"
printf 'ESHU_RELATIONSHIP_BACKSTOP_ENABLED=%s\n' "${ESHU_RELATIONSHIP_BACKSTOP_ENABLED-<unset>}"
printf 'READY=1\n'
EOF
	printf '#!/usr/bin/env bash\nexit 0\n' >"${bin_dir}/eshu-ingester" || exit 1
	cat >"${bin_dir}/eshu-golden-corpus-gate" <<'EOF' || exit 1
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >"${IFA_PROBE_LOG_DIR}/gate-args.log"
for _ in $(seq 1 100); do
	for f in "${IFA_PROBE_LOG_DIR}"/reducer-*.log; do
		if [[ -f "$f" ]] && [[ "$(<"$f")" == *"READY=1"* ]]; then
			exit 0
		fi
	done
	sleep 0.02
done
printf 'probe reducer log did not flush READY=1 in %s\n' "${IFA_PROBE_LOG_DIR}" >&2
exit 1
EOF
	chmod +x "${bin_dir}/eshu-reducer" "${bin_dir}/eshu-ingester" "${bin_dir}/eshu-golden-corpus-gate" || exit 1

	assert_reducer_env() {
		local log_path="$1" expected_val="$2" contents
		[[ -f "${log_path}" ]] || { printf 'missing reducer probe log %s\n' "${log_path}" >&2; return 1; }
		contents="$(<"${log_path}")" || return 1
		for var_name in \
			ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED \
			ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED \
			ESHU_RELATIONSHIP_BACKSTOP_ENABLED; do
			[[ "${contents}" == *"${var_name}=${expected_val}"* ]] || {
				printf 'expected %s=%s in %s, got:\n%s\n' "${var_name}" "${expected_val}" "${log_path}" "${contents}" >&2
				return 1
			}
		done
	}

	export ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED=true
	export ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED=true
	export ESHU_RELATIONSHIP_BACKSTOP_ENABLED=true

	direct_log_dir="${probe_dir}/direct"
	mkdir -p "${direct_log_dir}" || exit 1
	direct_pre_pid=""
	ifa_det_start_pre_maintenance_reducer "${direct_log_dir}" "direct-pre" direct_pre_pid "${bin_dir}/eshu-reducer" || exit 1
	for _ in $(seq 1 100); do
		[[ -f "${direct_log_dir}/direct-pre.log" ]] && [[ "$(<"${direct_log_dir}/direct-pre.log")" == *"READY=1"* ]] && break
		sleep 0.02
	done
	ifa_det_stop_join_untrack_bg_pid "${direct_pre_pid}" TERM || exit 1
	assert_reducer_env "${direct_log_dir}/direct-pre.log" "false" || exit 1

	direct_post_pid=""
	ifa_det_start_bg "${direct_log_dir}" "direct-post" direct_post_pid "${bin_dir}/eshu-reducer" || exit 1
	for _ in $(seq 1 100); do
		[[ -f "${direct_log_dir}/direct-post.log" ]] && [[ "$(<"${direct_log_dir}/direct-post.log")" == *"READY=1"* ]] && break
		sleep 0.02
	done
	ifa_det_stop_join_untrack_bg_pid "${direct_post_pid}" TERM || exit 1
	assert_reducer_env "${direct_log_dir}/direct-post.log" "true" || exit 1

	run_drain_probe() {
		local fn_name="$1" label="$2" slug="$3" expected_val="$4"
		local case_log_dir="${probe_dir}/${fn_name}-${label}"
		mkdir -p "${case_log_dir}" || return 1
		IFA_PROBE_LOG_DIR="${case_log_dir}" "${fn_name}" "${label}" "${bin_dir}" "${case_log_dir}" 5s >/dev/null || return 1
		assert_reducer_env "${case_log_dir}/reducer-${slug}-${label}.log" "${expected_val}" || return 1
		if [[ "${label}" == "pre" ]]; then
			[[ "$(<"${case_log_dir}/gate-args.log")" == *"-drain-allow-readiness-deferred"* ]] || return 1
		else
			[[ "$(<"${case_log_dir}/gate-args.log")" != *"-drain-allow-readiness-deferred"* ]] || return 1
		fi
	}

	run_drain_probe ifa_deployable_unit_live_drain pre deployable-unit false || exit 1
	run_drain_probe ifa_deployable_unit_live_drain post deployable-unit true || exit 1
	run_drain_probe ifa_repo_dependency_live_drain pre repo-dependency false || exit 1
	run_drain_probe ifa_repo_dependency_live_drain post repo-dependency true || exit 1
	run_drain_probe ifa_workload_dependency_live_drain pre workload-dependency false || exit 1
	run_drain_probe ifa_workload_dependency_live_drain repo workload-dependency true || exit 1

	unset ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED ESHU_RELATIONSHIP_BACKSTOP_ENABLED
	run_drain_probe ifa_repo_dependency_live_drain pre repo-dependency false || exit 1
	run_drain_probe ifa_repo_dependency_live_drain post repo-dependency "<unset>" || exit 1
) || fail "pre-maintenance reducer isolation behavioral check failed"

# Stage 2B review closure (#11942): while pre-drain cells intentionally disable
# automatic maintenance to prove closed readiness gates before maintenance, at
# least one targeted cell in verify-ifa-determinism.sh must prove that
# readiness-gated deployable_unit_edges converges end-to-end under production
# defaults alone (no pre-maintenance toggle overrides, no bootstrap-index).
incremental_default_cell_line="$(rg -n --fixed-strings -- 'ifa_deployable_unit_live_run_incremental_default_cell' "${script}" | head -1 | cut -d: -f1 || true)"
[[ "${incremental_default_cell_line}" =~ ^[0-9]+$ \
	&& "${n_loop_done_line}" -lt "${incremental_default_cell_line}" \
	&& "${incremental_default_cell_line}" -lt "${compare_digests_line}" ]] \
	|| fail "verify-ifa-determinism.sh must invoke ifa_deployable_unit_live_run_incremental_default_cell after the N-loop and before digest comparison"
incremental_default_body="$(rg -U --pcre2 --only-matching -- '(?ms)^ifa_deployable_unit_live_run_incremental_default_cell\(\) \{.*?^\}' "${deployable_unit_converge_lib}" || true)"
[[ -n "${incremental_default_body}" ]] \
	|| fail "missing ifa_deployable_unit_live_run_incremental_default_cell definition in ${deployable_unit_converge_lib}"
if printf '%s\n' "${incremental_default_body}" | rg --quiet --fixed-strings -- 'ifa_det_start_pre_maintenance_reducer'; then
	fail "ifa_deployable_unit_live_run_incremental_default_cell must use production defaults, not ifa_det_start_pre_maintenance_reducer"
fi
if printf '%s\n' "${incremental_default_body}" | rg --quiet -- 'eshu-bootstrap-index|ifa_deployable_unit_live_run_maintenance_pass'; then
	fail "ifa_deployable_unit_live_run_incremental_default_cell must converge without bootstrap-index maintenance"
fi
if printf '%s\n' "${incremental_default_body}" | rg --quiet --fixed-strings -- '-drain-allow-readiness-deferred'; then
	fail "ifa_deployable_unit_live_run_incremental_default_cell drain must stay strict (no -drain-allow-readiness-deferred)"
fi
for inc_needle in \
	'ifa_det_start_bg "${log_dir}" "reducer-deployable-unit-incremental-default"' \
	"activation_obligations WHERE state = 'completed'" \
	"phase = 'backward_evidence_committed'" \
	'ifa_deployable_unit_live_assert "${bin_dir}" "${expected_edges}"'; do
	printf '%s\n' "${incremental_default_body}" | rg --quiet --fixed-strings -- "${inc_needle}" \
		|| fail "ifa_deployable_unit_live_run_incremental_default_cell missing ${inc_needle}"
done

# Behavioral proof for ifa_deployable_unit_live_run_incremental_default_cell (#11942 F15):
# verifies ifa_det_pg receives SQL as $4 and compose_file as $5, whitespace is
# trimmed cleanly, and non-zero ifa_det_pg exit fails closed under `||` even with
# stdout="1".
(
	# shellcheck source=scripts/lib/ifa_determinism_common.sh
	source "${lib}" || exit 1
	# shellcheck source=scripts/lib/ifa_deployable_unit_live_converge.sh
	source "${deployable_unit_converge_lib}" || exit 1

	probe_dir="$(mktemp -d -t ifa-det-inc-default-probe.XXXXXX)" || exit 1
	bg_pids=()
	ifa_det_bg_labels=()
	cleanup_inc_probe() {
		local pid
		for pid in "${bg_pids[@]:-}"; do
			kill "${pid}" >/dev/null 2>&1 || true
		done
		wait >/dev/null 2>&1 || true
		rm -rf "${probe_dir}"
	}
	trap cleanup_inc_probe EXIT

	bin_dir="${probe_dir}/bin"
	log_dir="${probe_dir}/logs"
	compose_stub="${probe_dir}/docker-compose.test.yml"
	mkdir -p "${bin_dir}" "${log_dir}" || exit 1
	printf '#!/usr/bin/env bash\nexit 0\n' >"${bin_dir}/eshu-bootstrap-data-plane" || exit 1
	printf '#!/usr/bin/env bash\nexec sleep 60\n' >"${bin_dir}/eshu-ingester" || exit 1
	printf '#!/usr/bin/env bash\nexec sleep 60\n' >"${bin_dir}/eshu-reducer" || exit 1
	printf '#!/usr/bin/env bash\nexit 0\n' >"${bin_dir}/eshu-golden-corpus-gate" || exit 1
	chmod +x "${bin_dir}"/eshu-* || exit 1

	log() { :; }
	ifa_deployable_unit_live_drive() { return 0; }
	ifa_deployable_unit_live_assert() { : >"${probe_dir}/asserted"; return 0; }

	# Case 1: arg order ($4=SQL, $5=compose_file) & whitespace trim.
	pg_calls_log="${probe_dir}/pg-calls.log"
	ifa_det_pg() {
		printf '%s\t%s\n' "$4" "$5" >>"${pg_calls_log}"
		[[ "$5" == "${compose_stub}" ]] || {
			printf 'expected compose_file in $5 (%s), got $4=%q $5=%q\n' "${compose_stub}" "$4" "$5" >&2
			return 1
		}
		[[ "$4" == SELECT\ count\(*\)* ]] || {
			printf 'expected SQL SELECT count(*) in $4, got $4=%q $5=%q\n' "$4" "$5" >&2
			return 1
		}
		printf ' 2 \n'
	}
	ifa_deployable_unit_live_run_incremental_default_cell \
		"${bin_dir}" "${log_dir}" "proj-inc" 0 "dsn-inc" "${compose_stub}" "5s" "cassette.json" "expected.json" >/dev/null \
		|| exit 1
	[[ -f "${probe_dir}/asserted" ]] || exit 1
	[[ "$(wc -l <"${pg_calls_log}" | tr -d '[:space:]')" -eq 4 ]] || exit 1
	pg_calls_text="$(<"${pg_calls_log}")"
	[[ "${pg_calls_text}" == *"activation_obligations WHERE state = 'completed'"*"phase = 'backward_evidence_committed'"* ]] || exit 1

	# Case 2: non-zero ifa_det_pg exit fails closed under `||` even with stdout="1".
	for fail_at in 1 2 3 4; do
		rm -f "${probe_dir}/asserted"
		call_count_file="${probe_dir}/call-count-${fail_at}"
		printf '0\n' >"${call_count_file}"
		ifa_det_pg() {
			local n
			n="$(<"${call_count_file}")"
			n=$((n + 1))
			printf '%s\n' "${n}" >"${call_count_file}"
			printf '1\n'
			[[ "${n}" -eq "${fail_at}" ]] && return 17
			return 0
		}
		inc_rc=0
		ifa_deployable_unit_live_run_incremental_default_cell \
			"${bin_dir}" "${log_dir}" "proj-inc" 0 "dsn-inc" "${compose_stub}" "5s" "cassette.json" "expected.json" >/dev/null 2>&1 \
			|| inc_rc=$?
		[[ "${inc_rc}" -ne 0 && "$(<"${call_count_file}")" -eq "${fail_at}" && ! -e "${probe_dir}/asserted" ]] \
			|| { printf 'expected short-circuit failure at call %s\n' "${fail_at}" >&2; exit 1; }
	done
	# Case 3: poll loop waits while obligations are pending before stopping daemons.
	rm -f "${probe_dir}/asserted"
	printf '0\n' >"${probe_dir}/poll-count"
	ifa_det_pg() {
		local n=$(( $(<"${probe_dir}/poll-count") + 1 ))
		printf '%s\n' "${n}" >"${probe_dir}/poll-count"
		if [[ "${n}" -le 2 ]]; then printf '0\n'; else printf '1\n'; fi
	}
	ifa_deployable_unit_live_incremental_poll_interval_secs=0 \
		ifa_deployable_unit_live_run_incremental_default_cell \
			"${bin_dir}" "${log_dir}" "proj-inc" 0 "dsn-inc" "${compose_stub}" "5s" "cassette.json" "expected.json" >/dev/null || exit 1
	[[ -f "${probe_dir}/asserted" && "$(<"${probe_dir}/poll-count")" -eq 6 ]] || exit 1
) || fail "incremental-default cell behavioral mock check failed"
}
