#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154
# fail(), require(), require_fixture(), require_delta_lib(),
# require_code_call_lib(), require_deployable_unit_lib(), require_rationale_lib(),
# require_documentation_lib(), and the ${script}/${delta_lib}/${registry_family_lib}/etc.
# path variables are all defined by scripts/tests/test-verify-ifa-determinism.sh
# before it sources this file; shellcheck cannot see that from this file alone.
# Per-family static cases for test-verify-ifa-determinism.sh, sourced so the top-level mirror stays below the cap
# (mirroring the fault-injection sibling's per-family case-module split, e.g.
# scripts/tests/test-ifa-fault-injection-documentation-cases.sh). Covers the
# fixture/assertion contract for the SQL relationship family (#5351), the
# code_calls family (#5991), the deployable_unit_edges standalone cell
# (#5993), the rationale_edges family (#5998), and the documentation_edges
# family (#5994) -- plus the cross-family delta-ordering assertions that tie
# the SQL and rationale delta replay together, since those checks read as
# part of the same family narrative in the original script and moving them
# apart would separate a check from the family it is about. The
# repo_dependency (#5999) and workload_dependency (#6003) maintenance-backed
# families' own cases were split OUT of this file into
# scripts/tests/test-ifa-determinism-maintenance-family-cases.sh once this
# file crossed the 500-line cap on its own; that module's
# run_ifa_determinism_maintenance_family_cases is called from inside this
# file's run_ifa_determinism_family_cases, in the same narrative position
# between deployable_unit_edges and rationale_edges.
#
# #6147 PR-0 family-registry extraction: the gate no longer hand-lists
# sql_relationships/code_calls/documentation_edges/rationale_edges inline --
# it iterates scripts/lib/ifa/family-registry.sh's shared_cell=1 rows and
# dispatches through ifa_family_registry_drive/ifa_family_registry_assert.
# The trailing "shared-cell family-registry dispatch loop" section proves the
# loop shape, totality against this module's own hand-authored family list
# (both directions, read live through the real registry accessors, never
# re-derived from the registry's own array literals), and that no leftover
# literal per-family drive/assert call survives outside the loop. Per the
# arbiter's D1 ruling (2026-08-18): mirror pins must not be co-derived from
# the registry/partitioner -- hand-written literal lists plus a bidirectional
# totality diff plus an executable declare -F dispatch check.
run_ifa_determinism_family_cases() {
# SQL relationship family cassette (#5351): the committed cassette driven into
# every cell so the ifa-determinism lane actually replays the SQL relationship
# materialization family (backing the materialized_edges:sql_relationships
# manifest row's proof_gate: ifa-determinism claim), plus the per-cell
# absolute-set assertion (`ifa assert-edges`) that the P2 digest cannot make: a
# family silently empty in ALL cells has an identical digest in every cell and
# passes the digest comparison vacuously; the absolute expected set catches it.
require_fixture "SQL cassette path" "testdata/cassettes/sqlrelationships/ifa-sql-family.json"
require_fixture "SQL expected-edge set path" "go/tools/internal/ifa/testdata/sqlrelationships/ifa-sql-family-expected-edges.json"
require_fixture "SQL delta cassette path" "testdata/cassettes/sqlrelationships/ifa-sql-family-delta.json"
require_fixture "SQL delta-live expected-edge set path" "go/tools/internal/ifa/testdata/sqlrelationships/ifa-sql-family-delta-live-expected-edges.json"
require_fixture "SQL cassette existence guard" 'SQL cassette not found'
require_fixture "SQL expected-edge set existence guard" 'SQL expected-edge set not found'
require_fixture "SQL delta cassette existence guard" 'SQL delta cassette not found'
require_fixture "SQL delta expected-edge set existence guard" 'SQL delta expected-edge set not found'
require_delta_lib "SQL cassette drive into every cell" 'eshu-ifa" drive -cassette "${sql_cassette}" -workers "${n}"'
require_code "SQL delta helper invocation in every cell" "ifa_det_run_sql_delta_live"
require_delta_lib "SQL delta cassette drive into every cell" 'eshu-ifa" drive -cassette "${sql_delta_cassette}" -workers "${n}"'
require_delta_lib "SQL delta populated guard" "SQL delta drive enqueued 0 new fact_work_items rows"
require_delta_lib "rationale delta populated guard" "rationale delta drive enqueued 0 new fact_work_items rows"
# Two assert-edges calls, pre-delta and post-delta, written identically. Either
# could be deleted with a -ge 1 pin green, taking half the delta proof with it.
require_delta_lib_count "assert-edges verb invocation, pre- and post-delta" '"${bin_dir}/eshu-ifa" assert-edges' 2
require_delta_lib_count "assert-edges domain flag on both calls" "-domain sql_relationships" 2
require_delta_lib "assert-edges expected flag" '-expected "${sql_expected_edges}"'
require_delta_lib "assert-edges non-vacuity framing" "non-vacuity"
require_delta_lib "assert-edges no-normalize-away directive" "do NOT normalize this away"
require_delta_lib "delta assert-edges expected flag" '-expected "${sql_delta_expected_edges}"'
require_delta_lib "delta assert-edges exactness framing" "SQL delta-live materialized edge set did not match the expected accumulated set"

# code_calls (#5991): every N cell must drive the committed cassette and assert
# its hand-derived five-edge set. Digest equality cannot detect empty == empty.
require_fixture "code-call cassette path" "testdata/cassettes/codecalls/ifa-code-call-family.json"
require_fixture "code-call expected-edge set path" "go/tools/internal/ifa/testdata/codecalls/ifa-code-call-family-expected-edges.json"
require_fixture "code-call cassette existence guard" "code-call cassette not found"
require_fixture "code-call expected-edge set existence guard" "code-call expected-edge set not found"
require_code_call_lib "code-call cassette drive" 'eshu-ifa" drive -cassette "${cassette}" -workers "${workers}"'
require_code_call_lib "code-call assert-edges domain" "-domain code_calls"
require_code_call_lib "code-call expected-set argument" '-expected "${expected_edges}"'
require_code_call_lib "code-call non-vacuity framing" "five-edge exact set"

# deployable_unit_edges (#5993): a STANDALONE cell, run once after the N-loop,
# not one of the N={1,2,4} cells and not folded into any of them -- unlike
# sql_relationships/code_calls, this family needs a bootstrap-index
# maintenance pass to materialize anything, so its live proof is not a
# worker-count invariance test.
require_fixture "deployable-unit cassette path" "testdata/cassettes/deployableunit/ifa-deployable-unit-family.json"
require_fixture "deployable-unit expected-edge set path" "go/tools/internal/ifa/testdata/deployableunit/ifa-deployable-unit-family-expected-edges.json"
require_fixture "deployable-unit cassette existence guard" "deployable-unit cassette not found"
require_fixture "deployable-unit expected-edge set existence guard" "deployable-unit expected-edge set not found"
require_code "sixth binary: bootstrap-index build" "ifa_det_build_bin \"\${bin_dir}\" bootstrap-index"
require_code "standalone cell helper invocation" "ifa_deployable_unit_live_run_standalone_cell"
require_deployable_unit_lib "standalone cell function definition" "ifa_deployable_unit_live_run_standalone_cell()"
# These two carry their first ARGUMENT, so they bind the CALL and not the
# definition. A bare function name has two code occurrences in that lib -- the
# `name() {` header and the single call -- so replacing either call with `true`
# left the pin green on the surviving definition, with the family cassette never
# replayed and the non-vacuity assertion never run (#6161). The sibling pins on
# either side already had an argument or a `()` suffix and were never exposed.
require_deployable_unit_lib "drive helper invocation inside the standalone cell" 'ifa_deployable_unit_live_drive "${bin_dir}"'
require_deployable_unit_lib "pre-maintenance drain before the maintenance pass" "ifa_deployable_unit_live_drain pre"
require_deployable_unit_lib "empty-before-maintenance non-vacuity assertion" 'ifa_deployable_unit_live_assert_empty_before_maintenance "${bin_dir}"'
require_deployable_unit_lib "bootstrap-index maintenance pass invocation" "eshu-bootstrap-index"
require_deployable_unit_lib "post-maintenance drain" "ifa_deployable_unit_live_drain post"
require_deployable_unit_lib "exact-set assert-edges domain" "-domain deployable_unit_edges"
require_deployable_unit_lib "exact-set assert-edges expected flag" '-expected "${expected_edges}"'

# repo_dependency (#5999) and workload_dependency (#6003): maintenance-backed
# families, split into their own module so this file stays below the 500-line
# cap -- see test-ifa-determinism-maintenance-family-cases.sh's own header.
run_ifa_determinism_maintenance_family_cases

# rationale_edges (#5998): every worker-count cell drives the production-shaped
# cassette, exact-asserts all three EXPLAINS records, and fails closed unless
# the durable queue/intent lifecycle is exactly 1|1|0|4|3|1|4|0 with one
# accepted generation. The shared SQL and rationale delta replay must then
# converge to exact-one EXPLAINS plus the exact Charge node before graph dump.
require_fixture "rationale cassette path" "testdata/cassettes/rationale/ifa-rationale-family.json"
require_fixture "rationale expected-edge set path" "go/tools/internal/ifa/testdata/rationale/ifa-rationale-family-expected-edges.json"
require_fixture "rationale delta cassette path" "testdata/cassettes/rationale/ifa-rationale-family-delta.json"
require_fixture "rationale delta expected-record set path" "go/tools/internal/ifa/testdata/rationale/ifa-rationale-family-delta-live-expected-records.json"
require_fixture "rationale cassette existence guard" "rationale cassette not found"
require_fixture "rationale expected-edge set existence guard" "rationale expected-edge set not found"
require_fixture "rationale delta cassette existence guard" "rationale delta cassette not found"
require_fixture "rationale delta expected-record existence guard" "rationale delta expected-record set not found"
# Two call sites, one before the delta replay and one after, and the label said
# "every cell" while binding neither in particular -- deleting either left the
# pin green on the survivor. They differ in their label argument, so name each
# one rather than counting: a count says how many, this says which.
require_code "rationale durable-count check in the main cell" 'ifa_rationale_assert_work_counts "N=${n}"'
require_code "rationale durable-count check after the delta replay" 'ifa_rationale_assert_work_counts "post-delta N=${n}"'
require_rationale_lib "rationale cassette drive" 'eshu-ifa" drive -cassette "${cassette}" -workers "${workers}"'
require_rationale_lib "rationale assert-edges domain" "-domain rationale_edges"
require_rationale_lib "rationale expected-set argument" '-expected "${expected_edges}"'
# Pinned to the ASSIGNMENT, not the bare tuple. The header comment a hundred
# lines below quotes both tuples verbatim, so a bare-value needle stayed
# green with the real oracles set to garbage -- the durable-lifecycle oracle
# for this family could be replaced wholesale and no gate would notice.
require_rationale_lib "exact durable tuple" 'ifa_rationale_expected_tuple="1|1|0|4|3|1|4|0"'
require_rationale_lib "exact delta-generation durable tuple" 'ifa_rationale_delta_expected_tuple="1|1|0|1|0|1|1|0"'
# Two occurrences of the bare table name -- the acceptance query and the printf
# that reports its result -- so an -ge 1 pin on it is satisfied by the printf
# alone. The note here used to claim mangling the SQL reds; re-measured, it left
# THIS mirror green and reddened the fault-injection one, which is a different
# gate and a different failure message. True of the tree, false where it was
# written, in a note whose whole job is to save the next person the measurement.
# Bound to the query text now, so mangling the SQL reds here, on this label.
# The printf stays unpinned on purpose: it reports, nothing reads it (#6161).
require_rationale_lib "accepted generation exact count" "SELECT count(*) FROM shared_projection_acceptance"
require_delta_lib "rationale delta is driven before the shared drain" 'ifa_rationale_drive "delta-n${n}"'
sql_delta_drive_line="$(rg -n --fixed-strings -- 'eshu-ifa" drive -cassette "${sql_delta_cassette}"' "${delta_lib}" | cut -d: -f1 || true)"
rationale_delta_drive_line="$(rg -n --fixed-strings -- 'ifa_rationale_drive "delta-n${n}"' "${delta_lib}" | cut -d: -f1 || true)"
shared_delta_drain_line="$(rg -n --fixed-strings -- 'drain SQL + rationale delta through caller-owned running projector + reducer' "${delta_lib}" | cut -d: -f1 || true)"
[[ "${sql_delta_drive_line}" =~ ^[0-9]+$ && "${rationale_delta_drive_line}" =~ ^[0-9]+$ && "${shared_delta_drain_line}" =~ ^[0-9]+$ \
	&& "${sql_delta_drive_line}" -lt "${rationale_delta_drive_line}" \
	&& "${rationale_delta_drive_line}" -lt "${shared_delta_drain_line}" ]] \
	|| fail "SQL and rationale delta cassettes must both be driven before their shared drain"
delta_call_line="$(rg -n -- '^[[:space:]]*ifa_det_run_sql_delta_live' "${script}" | cut -d: -f1 || true)"
post_delta_code_call_line="$(rg -n --fixed-strings -- 'ifa_code_call_assert "post-delta N=${n}"' "${script}" | cut -d: -f1 || true)"
post_delta_documentation_line="$(rg -n --fixed-strings -- 'ifa_documentation_assert "post-delta N=${n}"' "${script}" | cut -d: -f1 || true)"
post_delta_rationale_line="$(rg -n --fixed-strings -- 'ifa_rationale_assert_delta_truth "post-delta N=${n}"' "${script}" | cut -d: -f1 || true)"
post_delta_dump_line="$(rg -n --fixed-strings -- 'log "N=${n}: canonicalize post-delta graph (ifa graph-dump)"' "${script}" | cut -d: -f1 || true)"
[[ "${delta_call_line}" =~ ^[0-9]+$ && "${post_delta_code_call_line}" =~ ^[0-9]+$ \
	&& "${post_delta_documentation_line}" =~ ^[0-9]+$ && "${post_delta_rationale_line}" =~ ^[0-9]+$ \
	&& "${post_delta_dump_line}" =~ ^[0-9]+$ \
	&& "${delta_call_line}" -lt "${post_delta_code_call_line}" \
	&& "${post_delta_code_call_line}" -lt "${post_delta_documentation_line}" \
	&& "${post_delta_documentation_line}" -lt "${post_delta_rationale_line}" \
	&& "${post_delta_rationale_line}" -lt "${post_delta_dump_line}" ]] \
	|| fail "every N cell must exact-assert code_calls, documentation, rationale exact-one, and the delta-generation Charge survivor after the shared delta drain and before its graph dump"

# documentation_edges (#5994): every N cell must drive the committed cassette
# and assert its hand-derived five-edge set (DOCUMENTS to a Function, a Class,
# and the SqlTable-target case, batchCanonicalDocumentationEntityEdgeCypher's
# MATCH label alternation, plus the two DOCUMENTS_REPO edges of #12263). Digest equality cannot detect empty == empty.
require_documentation_lib "documentation cassette drive" 'eshu-ifa" drive -cassette "${cassette}" -workers "${workers}"'
require_documentation_lib "documentation assert-edges domain" "-domain documentation_edges"
require_documentation_lib "documentation expected-set argument" '-expected "${expected_edges}"'
require_documentation_lib "documentation non-vacuity framing" "five-edge exact set"
require_code "post-delta rationale durable generation" '"${ifa_rationale_delta_generation_id}"'
require_code "post-delta rationale durable tuple" '"${ifa_rationale_delta_expected_tuple}"'
delta_function="$(rg -U --pcre2 --only-matching -- '(?ms)^ifa_det_run_sql_delta_live\(\) \{.*?^\}' "${delta_lib}")"
[[ "${delta_function}" != *"ifa_det_start_bg"* ]] \
	|| fail "SQL+rationale delta helper must reuse the caller-owned projector/reducer lifecycle"
[[ "${delta_function}" == *"caller-owned running projector + reducer"* ]] \
	|| fail "SQL+rationale delta helper must document its one-lifecycle worker ownership"

# ============================================================================
# Shared-cell family-registry dispatch loop (#6147 PR-0)
# ============================================================================
# The gate's drive/assert loops iterate ifa_family_registry_names, filtered
# to shared_cell=1 rows, and dispatch through ifa_family_registry_drive /
# ifa_family_registry_assert -- replacing the four hand-copied inline
# drive/assert calls the require()s above used to pin directly. "The loop
# exists" alone is nearly vacuous (it passes whether or not the loop body
# does anything useful); the totality check below is what gives it teeth.
# Pinned on the REDIRECT, not the loop header. The loop reads names on stdin, so
# `done < <(ifa_family_registry_names)` is what supplies the data -- a
# `while IFS= read -r family` whose redirect was dropped reads EOF immediately
# and iterates zero times, passing every downstream assertion vacuously. Binding
# the header alone would not catch that.
require_code "drive loop iterates the family registry, not a hardcoded list" 'done < <(ifa_family_registry_names)'
# The filter is two statements, not one, and that is the point: a bare
# `[[ "$(accessor)" == "1" ]] || continue` cannot tell shared_cell=0 apart
# from an accessor FAILURE on a row missing IFA_FAMILY_SHARED_CELL -- a
# failed command substitution yields empty stdout and the comparison is
# false either way, so a malformed row was silently treated as "not a
# shared-cell family" and never driven or asserted while the gate stayed
# green. Pin BOTH halves so the fail-closed check cannot be collapsed back
# into the one-liner.
# EXACTLY TWO of each: the fail-closed filter is written out once in the DRIVE
# loop and once in the ASSERT loop, character for character. `-ge 1` was
# satisfied by whichever copy survived, so either loop could be collapsed back
# to the one-liner this comment warns about with the mirror green.
require_code_count "drive/assert loops capture the accessor's exit status separately" 'family_shared_cell="$(ifa_family_shared_cell "${family}")"' 2
require_code_count "drive/assert loops die when the shared_cell accessor fails" 'refusing to silently skip this family' 2
require_code_count "drive/assert loops skip non-shared_cell families" '[[ "${family_shared_cell}" == "1" ]] || continue' 2
require_code "drive loop dispatches through the registry, not a family-specific call" 'ifa_family_registry_drive "${family}" "${n}" "${bin_dir}" "${log_dir}"'
require_code "assert loop dispatches through the registry, not a family-specific call" 'ifa_family_registry_assert "${family}" "${n}" "${bin_dir}"'
# The registry-fed redirect must appear exactly twice (drive, then assert) -- a
# gate half-migrated to the registry (e.g. drive converted but assert still
# hand-listing families) would satisfy a single occurrence.
loop_header_count="$(rg --count --fixed-strings -- 'done < <(ifa_family_registry_names)' "${script}")"
[[ "${loop_header_count}" -eq 2 ]] \
	|| fail "expected exactly 2 occurrences of the family-registry drive/assert loop redirect (drive + assert), found ${loop_header_count} -- a while-read loop whose redirect was dropped iterates zero times and passes vacuously"

# Totality, both directions, read LIVE through the real registry accessors
# (never by re-deriving the expected set from ifa_family_registry.sh's own
# array literals -- a check that copies its expected values from the
# artifact it is checking can never fail). This module's hand-authored list
# below is independent of the registry file; only the comparison touches it.
#
# The map VALUE is each family's expected `-domain <family>` assert-edges
# needle, not a bare `=1` acknowledgement. A bare acknowledgement is
# satisfied by adding a key with zero real coverage anywhere in this module
# -- `[handles_route_edges]=1` alone made the totality check below green
# with that family having no fixture or assertion of any kind here. Storing
# the real expected needle as the value lets the loop right after this map
# verify it actually appears in one of this module's own target lib files,
# so a bare entry can no longer pass.
# codeowners_ownership_edges (#5992, wired into the shared determinism cell by
# #6160). Its drive/assert helpers live in scripts/lib/ifa/codeowners-live.sh
# and follow the majority labeled signature, so the registry loop dispatches
# them with no shim. The exact-set assert is what makes the coverage real: the
# MERGE key for this family deliberately includes pattern and source_path, so
# distinct CODEOWNERS rules must not collapse onto one edge.
require_codeowners_lib "codeowners assert-edges domain" "-domain codeowners_ownership_edges"
require_codeowners_lib "codeowners drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_codeowners_lib "codeowners assert is exact-set, not a digest" '-expected "${expected_edges}"'

# submodule_pin_edges (#6002), wired into the shared determinism cell from
# the start -- unlike codeowners_ownership_edges there is no interim
# shared_cell=0 state to have recorded. Its drive/assert helpers live in
# scripts/lib/ifa/submodule-pin-live.sh and follow the same majority labeled
# signature, so the registry loop dispatches them with no shim. The
# exact-set assert is what makes the coverage real: the MERGE key for this
# family deliberately includes path, so two distinct submodule paths (or
# two distinct targets) must not collapse onto one edge.
require_submodule_pin_lib "submodule-pin assert-edges domain" "-domain submodule_pin_edges"
require_submodule_pin_lib "submodule-pin drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_submodule_pin_lib "submodule-pin assert is exact-set, not a digest" '-expected "${expected_edges}"'
require_inheritance_lib "inheritance assert-edges domain" "-domain inheritance_edges"
require_inheritance_lib "inheritance drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_inheritance_lib "inheritance assert is exact-set, not a digest" '-expected "${expected_edges}"'

require_shell_exec_lib "shell-exec assert-edges domain" "-domain shell_exec"
require_shell_exec_lib "shell-exec drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_shell_exec_lib "shell-exec assert is exact-set, not a digest" '-expected "${expected_edges}"'

# kubernetes_namespace_environment, iam_instance_profile_role, iam_can_assume,
# iam_can_perform, workload_cloud_relationship, and iam_escalation (#6228):
# the DIRECT-materialization families in the shared cell. They share ONE lib
# file (scripts/lib/ifa/direct-family-live.sh, plus the cloud_resource sibling
# scripts/lib/ifa/direct-family-live-cloud-resource.sh split out under the
# 500-line cap) because their drive and assert bodies differ only in a
# cassette path and a domain, but each needle below names its OWN domain, so
# the shared file cannot let one family's wiring pass for another's.
#
# The exact-set assert carries more weight for these seven than for most. All
# seven fixtures are built around edges that must NOT exist -- two namespaces
# whose labels bind no Environment, two instance profiles (one naming an
# unscanned role, one with no attachment) that must produce nothing, seven
# trust statements (deny, wildcard, service principal, foreign, ghost-source,
# self-assume, non-trust source) that must resolve to nothing, eleven
# identity statements (type-mismatch, deny, conditioned, NotAction,
# uncatalogued, wildcards, unscanned target, non-identity source, unscanned
# principal, wrong target) that must grant nothing, three cloud resources
# (service-only anchor, ambiguous anchor, missing environment) that must
# attach to nothing, nine privilege statements (self-loop, deny,
# conditioned, NotAction, wildcard, unscanned target, unscanned principal,
# deferred AssumeRole, wrong target) that must escalate nothing, and three
# instance postures (a bare instance with no profile, a terminated instance,
# an instance naming an unscanned profile) plus one scanned profile with no
# posture that must attach to nothing, and two content entities (a plain
# Python function with no semantic marker, a Class that is not a semantic
# type) that must contribute no containment edge -- and a count-only or
# digest check cannot tell "correct" from "invented an endpoint".
require_direct_family_lib "kubernetes-namespace-environment assert-edges domain" "-domain kubernetes_namespace_environment"
require_direct_family_lib "kubernetes-namespace-environment drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "direct-family assert is exact-set, not a digest" '-expected "${expected_edges}"'
require_direct_family_lib "iam-instance-profile-role assert-edges domain" "-domain iam_instance_profile_role"
require_direct_family_lib "iam-can-assume assert-edges domain" "-domain iam_can_assume"
require_direct_family_lib "iam-can-perform assert-edges domain" "-domain iam_can_perform"
require_direct_family_lib "iam-can-perform drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "workload-cloud-relationship assert-edges domain" "-domain workload_cloud_relationship"
require_direct_family_lib "workload-cloud-relationship drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "iam-escalation assert-edges domain" "-domain iam_escalation"
require_direct_family_lib "iam-escalation drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "ec2-uses-profile assert-edges domain" "-domain ec2_uses_profile"
require_direct_family_lib "ec2-uses-profile drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "s3-logs-to assert-edges domain" "-domain s3_logs_to"
require_direct_family_lib "s3-logs-to drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
run_ifa_determinism_direct_leaf_cases
# The vault families share one lib file (ifa_vault_family_live.sh); needles
# still name each family's own domain, so one family's wiring cannot pass for another's.
require_vault_family_lib() {
	local label="$1" needle="$2"
	[[ "$(_ifa_det_count_code_matches "${needle}" "${vault_family_lib}")" -ge 1 ]] \
		|| fail "missing ${label} (vault-family lib): ${needle}, or it survives only inside a comment"
}
require_vault_family_lib "authenticates-vault-role assert-edges domain" "-domain authenticates_vault_role"
require_vault_family_lib "authenticates-vault-role drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_vault_family_lib "uses-vault-policy assert-edges domain" "-domain uses_vault_policy"; require_vault_family_lib "grants-secret-read assert-edges domain" "-domain grants_secret_read"; require_vault_family_lib "assumes-iam-role assert-edges domain" "-domain assumes_iam_role"; require_vault_family_lib "uses-service-account assert-edges domain" "-domain uses_service_account"  # vault siblings, packed for the 500-line cap
require_vault_family_lib "uses-vault-policy drive takes the labeled signature" 'ifa_uses_vault_policy_drive()'; require_vault_family_lib "grants-secret-read drive takes the labeled signature" 'ifa_grants_secret_read_drive()'; require_vault_family_lib "assumes-iam-role drive takes the labeled signature" 'ifa_assumes_iam_role_drive()'; require_vault_family_lib "uses-service-account drive takes the labeled signature" 'ifa_uses_service_account_drive()'  # vault siblings, packed for the 500-line cap
require_direct_family_lib "kubernetes-correlation assert-edges domain" "-domain kubernetes_correlation"
require_direct_family_lib "kubernetes-correlation drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "cloud-resource assert-edges domain" "-domain cloud_resource"
require_direct_family_lib "cloud-resource drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "semantic-entity-containment assert-edges domain" "-domain semantic_entity_containment"
require_direct_family_lib "semantic-entity-containment drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "workload-cloud-relationship drive seeds the positive anchor endpoints" 'materialize-workload-endpoints'
require_direct_family_lib "workload-cloud-relationship seed keys the Odùs own positive anchor" '-workload-id workload:repo-orders:orders-api -environment prod'
# The seed keys the ladder-resolved scoped identity of the committed
# cassette's own positive anchor, not a stale copy in the drive fn: after the
# #5385 flip the writer only ever MATCHes resolved scoped ids, so a seed that
# drifted back to the bare handle would key nodes the edges never attach to.
# Pin the agreement where the failure names the drift: the cassette still
# carries the bare anchor the ladder resolves, and the live expected-edge set
# carries the scoped instance id the writer MATCHes.
workload_cassette_path="$(cd "$(dirname "${script}")/../.." && pwd)/testdata/cassettes/workloadcloudrelationship/ifa-workload-cloud-relationship-family.json"
workload_live_expected_path="$(cd "$(dirname "${script}")/../.." && pwd)/go/tools/internal/ifa/testdata/workloadcloudrelationship/ifa-workload-cloud-relationship-family-expected-edges.json"
rg --fixed-strings --quiet -- '"workload_id": "workload:orders-api"' "${workload_cassette_path}" \
	|| fail "workload-cloud-relationship seed keys the resolved repo-orders anchor but the committed cassette carries no bare orders-api anchor for the ladder to resolve -- seed and Odù have drifted"
rg --fixed-strings --quiet -- '"environment": "prod"' "${workload_cassette_path}" \
	|| fail "workload-cloud-relationship seed keys environment prod but the committed cassette carries no such environment -- seed and Odù have drifted"
rg --fixed-strings --quiet -- '"source_entity_id": "workload-instance:repo-orders:orders-api:prod"' "${workload_live_expected_path}" \
	|| fail "workload-cloud-relationship seed keys workload:repo-orders:orders-api but the live expected-edge set carries no such scoped source -- seed and live expectation have drifted"

# handles_route/runs_in/invokes_cloud_action (#5995/#6000/#5997) share ONE lib
# file and drive fn (same production entry point); each still asserts its OWN
# exact-set -- three relationship types, three assertions.
require_symbol_runtime_lib "handles_route assert-edges domain" "-domain handles_route"
require_symbol_runtime_lib "runs_in assert-edges domain" "-domain runs_in"
require_symbol_runtime_lib "invokes_cloud_action assert-edges domain" "-domain invokes_cloud_action"
require_symbol_runtime_lib "symbol-runtime drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
# One per family, three in all: the old label named handles_route while any of the three satisfied the pin, so runs_in or invokes_cloud_action could drop its exact-set flag -- weakening that family's assertion below the promised exact set -- and stay green.
require_symbol_runtime_lib_count "all three trio asserts are exact-set, not digests" '-expected "${expected_edges}"' 3

declare -A ifa_det_family_cases_hand_authored=(
	[sql_relationships]="-domain sql_relationships"
	[code_calls]="-domain code_calls"
	[documentation_edges]="-domain documentation_edges"
	[rationale_edges]="-domain rationale_edges"
	[codeowners_ownership_edges]="-domain codeowners_ownership_edges"
	[submodule_pin_edges]="-domain submodule_pin_edges"
	[inheritance_edges]="-domain inheritance_edges"
	[shell_exec]="-domain shell_exec"
	[handles_route]="-domain handles_route"
	[runs_in]="-domain runs_in"
	[invokes_cloud_action]="-domain invokes_cloud_action"
	[kubernetes_namespace_environment]="-domain kubernetes_namespace_environment"
	[iam_instance_profile_role]="-domain iam_instance_profile_role"
	[iam_can_assume]="-domain iam_can_assume"
	[iam_can_perform]="-domain iam_can_perform"
	[workload_cloud_relationship]="-domain workload_cloud_relationship"
	[iam_escalation]="-domain iam_escalation"
	[ec2_uses_profile]="-domain ec2_uses_profile"
	[s3_logs_to]="-domain s3_logs_to"
	[built_from]="-domain built_from"
	[cloud_resource_container_image]="-domain cloud_resource_container_image"
	[crossplane_satisfied_by]="-domain crossplane_satisfied_by"
	[derived_from]="-domain derived_from"
	[code_interproc_evidence]="-domain code_interproc_evidence"
	[code_taint_evidence]="-domain code_taint_evidence"
	[observability_coverage]="-domain observability_coverage"
	[incident_routing_evidence]="-domain incident_routing_evidence" [publishes]="-domain publishes" [runtime_declaration]="-domain runtime_declaration" [security_group_sg_rule]="-domain security_group_sg_rule" [security_group_rule_endpoint]="-domain security_group_rule_endpoint" [s3_external_principal_grant]="-domain s3_external_principal_grant"  # packed for the 500-line cap
	[authenticates_vault_role]="-domain authenticates_vault_role"
	[uses_vault_policy]="-domain uses_vault_policy" [grants_secret_read]="-domain grants_secret_read" [assumes_iam_role]="-domain assumes_iam_role" [uses_service_account]="-domain uses_service_account"  # packed for the 500-line cap
	[kubernetes_correlation]="-domain kubernetes_correlation"
	[cloud_resource]="-domain cloud_resource"
	[semantic_entity_containment]="-domain semantic_entity_containment"
)
# First, the map value must literally be this family's own `-domain
# <family>` flag -- never a bare placeholder like `1` and never another
# family's value copy-pasted in. A bare-string check alone (e.g. an
# fixed-string rg search for whatever the value happens to be) is not
# enough on its own: `1` is common enough to appear somewhere in these
# multi-hundred-line lib files by accident, which would let a lazy `=1`
# entry slide through a needle search that never verifies the needle looks
# like a real domain flag in the first place.
#
# Second, with the shape confirmed, the needle must actually appear in one
# of this module's own target lib files -- i.e. a real require_*_lib call
# for it exists somewhere in this module, not merely a map entry. Each
# needle is family-specific by construction (`-domain <family>` embeds the
# family name), so searching the union of the target lib files is safe: two
# different family keys can never produce the same needle, so this cannot
# pass by matching a sibling family's real assertion.
for family in "${!ifa_det_family_cases_hand_authored[@]}"; do
	domain_needle="${ifa_det_family_cases_hand_authored[${family}]}"
	expected_needle="-domain ${family}"
	[[ "${domain_needle}" == "${expected_needle}" ]] \
		|| fail "family registry totality: '${family}' is hand-authored in ifa_det_family_cases_hand_authored with value '${domain_needle}', which is not this family's own '${expected_needle}' assert-edges flag -- the value must be the family's real domain needle, never a bare acknowledgement or a value copied from another family"
	rg --fixed-strings --quiet -- "${domain_needle}" \
		"${delta_lib}" "${code_call_lib}" "${documentation_lib}" "${rationale_lib}" "${codeowners_lib}" \
		"${submodule_pin_lib}" "${inheritance_lib}" "${shell_exec_lib}" "${symbol_runtime_lib}" \
		 "${direct_family_lib}" "${direct_family_cloud_lib}" "${direct_family_built_from_lib}" "${direct_family_crc_image_lib}" "${direct_family_xplane_lib}" "${direct_family_derived_from_lib}" "${direct_family_ciproc_lib}" "${direct_family_ctaint_lib}" "${direct_family_obscov_lib}" "${direct_family_incident_lib}" "${direct_family_pub_lib}" "${direct_family_rdecl_lib}" "${direct_family_secgroup_lib}" "${direct_family_s3grant_lib}" "${vault_family_lib}" \
		|| fail "family registry totality: '${family}' is hand-authored in ifa_det_family_cases_hand_authored with expected needle '${domain_needle}' but it does not appear in any of this module's target lib files -- add fixtures + a require_*_lib drive/assert-shape needle for it, a bare map-key acknowledgement is not acceptable"
done
# shellcheck source=scripts/lib/ifa/family-registry.sh
source "${registry_family_lib}"
declare -F ifa_family_registry_names >/dev/null \
	|| fail "${registry_family_lib} does not define ifa_family_registry_names -- its accessor API changed"
declare -F ifa_family_shared_cell >/dev/null \
	|| fail "${registry_family_lib} does not define ifa_family_shared_cell -- its accessor API changed"
declare -A ifa_det_family_cases_seen_shared_cell=()
while IFS= read -r family; do
	[[ -n "${family}" ]] || continue
	[[ "$(ifa_family_shared_cell "${family}")" == "1" ]] || continue
	ifa_det_family_cases_seen_shared_cell["${family}"]=1
	[[ -n "${ifa_det_family_cases_hand_authored[${family}]+set}" ]] \
		|| fail "family registry totality: ${registry_family_lib} declares shared_cell family '${family}' which has no hand-authored section in scripts/tests/test-ifa-determinism-family-cases.sh -- add one (fixtures + require_*_lib drive/assert-shape needles), do not silently skip it"
done < <(ifa_family_registry_names)
for family in "${!ifa_det_family_cases_hand_authored[@]}"; do
	[[ -n "${ifa_det_family_cases_seen_shared_cell[${family}]+set}" ]] \
		|| fail "family registry totality: this module hand-authors a shared-cell section for '${family}' which ${registry_family_lib} no longer declares shared_cell=1 for -- remove the stale section or confirm the family was genuinely dropped from the shared cell"
done

# No leftover literal per-family drive/assert call survives outside the
# loop. A stray one would double-drive/assert that family in every N-loop
# cell, silently changing what every digest in the matrix covers -- exactly
# the defect class a half-finished refactor leaves behind. The four drive
# functions and SQL's assert function are never legitimately called by name
# in the gate script anymore (dispatch is entirely through the registry's
# function-name table), so their absence is asserted outright. rationale's
# bare assert function is included in that same blanket list: unlike
# code_calls/documentation, rationale has no legitimate bare-name call
# anywhere else in the gate -- its post-delta re-assertion uses the
# DIFFERENT function ifa_rationale_assert_delta_truth, and its durable-
# lifecycle assertion (ifa_rationale_assert_work_counts, the one deliberate
# exception noted above) is also a different function name, so neither can
# collide with this pattern.
# codeowners joins the blanket list on the same footing as the other drives:
# #6160 gave this family a shared-cell drive, this change removed its inline
# call along with the other four, and it has no legitimate bare-name drive
# anywhere else in the gate (`rg -c 'ifa_codeowners_drive "'` on the gate
# returns 0). It was missed when the family landed mid-branch.
# submodule_pin_edges joins on BOTH names, drive and assert -- unlike
# codeowners/code_calls/documentation/rationale it has no post-delta
# re-assertion of any kind, so neither ifa_submodule_pin_drive nor
# ifa_submodule_pin_assert has a legitimate bare-name call anywhere in the
# gate; dispatch is entirely through the registry loop for this family.
# The fifteen DIRECT families (#6228/#8358; #8359 last; the two vault
# families and the slice C/D live leaves) join the drive half of this list only.
# All thirteen are dispatched into every N cell through the registry loop, so
# no drive function has a legitimate bare-name call in the gate -- but each
# ASSERT function does have exactly one (the post-delta re-assertion pinned
# below), so the asserts take a count pin instead of a place here.
for leftover_fn in ifa_det_drive_sql_baseline ifa_code_call_drive ifa_documentation_drive ifa_rationale_drive \
	ifa_codeowners_drive ifa_submodule_pin_drive ifa_submodule_pin_assert \
	ifa_kubernetes_namespace_environment_drive ifa_iam_instance_profile_role_drive ifa_iam_can_assume_drive ifa_iam_can_perform_drive ifa_workload_cloud_relationship_drive ifa_iam_escalation_drive ifa_ec2_uses_profile_drive ifa_s3_logs_to_drive ifa_authenticates_vault_role_drive ifa_uses_vault_policy_drive ifa_built_from_drive ifa_cloud_resource_container_image_drive ifa_kubernetes_correlation_drive ifa_cloud_resource_drive ifa_semantic_entity_containment_drive \
	ifa_det_assert_sql_baseline ifa_rationale_assert; do
	if rg --fixed-strings --quiet -- "${leftover_fn} \"" "${script}"; then
		fail "leftover literal per-family call survives outside the registry loop: ${leftover_fn} (would double-drive/assert that family and change what every N-loop digest covers)"
	fi
done
# code_calls and documentation each keep exactly ONE legitimate bare-name
# call outside the loop: the post-delta re-assertion after the shared SQL +
# rationale delta replay (asserted to run in order above). A second
# occurrence would be a genuine leftover double-assert; a blanket-absence
# check would wrongly flag the legitimate one.
code_call_assert_count="$(rg --count --fixed-strings -- 'ifa_code_call_assert "' "${script}")"
[[ "${code_call_assert_count}" -eq 1 ]] \
	|| fail "expected exactly 1 occurrence of ifa_code_call_assert (the post-delta re-assertion) outside the registry loop; found ${code_call_assert_count} -- an extra occurrence would double-assert this family in every N-loop cell"
documentation_assert_count="$(rg --count --fixed-strings -- 'ifa_documentation_assert "' "${script}")"
[[ "${documentation_assert_count}" -eq 1 ]] \
	|| fail "expected exactly 1 occurrence of ifa_documentation_assert (the post-delta re-assertion) outside the registry loop; found ${documentation_assert_count} -- an extra occurrence would double-assert this family in every N-loop cell"
# codeowners has the same single legitimate post-delta re-assertion shape as
# the two above, so it gets a count pin rather than a place in the blanket
# list.
codeowners_assert_count="$(rg --count --fixed-strings -- 'ifa_codeowners_assert "' "${script}")"
[[ "${codeowners_assert_count}" -eq 1 ]] \
	|| fail "expected exactly 1 occurrence of ifa_codeowners_assert (the post-delta re-assertion) outside the registry loop; found ${codeowners_assert_count} -- an extra occurrence would double-assert this family in every N-loop cell"

# The thirteen DIRECT families post-delta ordering cases live in a sourced
# sibling so this module stays below the 500-line cap (the same split the
# maintenance-backed families took once this file crossed the cap).
# run_ifa_determinism_post_delta_cases takes the gate script path plus the
# delta-drain call and post-delta dump lines located above.
run_ifa_determinism_post_delta_cases "${script}" "${delta_call_line}" "${post_delta_dump_line}"
}
