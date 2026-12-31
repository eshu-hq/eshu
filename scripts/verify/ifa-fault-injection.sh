#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154  # drive_workers and the *_operation_match
# anchors are assigned here and read by the cell functions in
# scripts/lib/ifa_fault_injection_*.sh, which shellcheck cannot see from
# this file. The mirror of the SC2154 case the libraries disable. SC2154
# added for use_compose/keep/list_cells/shard_spec/shard_k/shard_n: they are
# assigned by scripts/lib/ifa/fault-shard.sh's ifa_fault_shard_parse_args and
# read here, a cross-file assignment shellcheck likewise cannot see from
# this file alone.
# Ifá P6 part 2 (#4580) deterministic fault-injection Docker gate (design doc
# docs/internal/design/4389-ifa-conformance-platform.md, Layer 4). Drives the
# SAME demo-org GCP cassette (testdata/cassettes/gcpcloud/supply-chain-demo.json)
# PLUS a generated synth-multiscope GCP cassette (`eshu-ifa synth-cassette`) PLUS
# every other registered materialized-edge family's own committed cassette (see
# the numbered cell list below -- deliberately not enumerated by name here, since a fixed family list here goes stale)
# through a FRESH Postgres + graph-backend (Neo4j) Compose stack per cell (`down -v` between every cell,
# mirroring every sibling verify-ifa-*.sh script), then injects one scripted fault per cell into the
# real eshu-reducer binary and asserts that, after the fault and a full
# drain, the SHA-256 of the retained canonical graph dump is BYTE-IDENTICAL
# to the fault-free baseline and fact_work_items carries ZERO
# durable dead_letter rows -- Layer 4's unchanged acceptance clause: "still
# correct" is the same digest comparison Layers 1-2 already define, applied
# along the failure axis instead of the scheduling axis.
#
# The shard mirror derives the current cell count from its hand-authored
# roster and cross-checks this script's dispatch block. Cell libraries are
# split by family under scripts/lib/ifa_fault_injection_*_cells.sh.
# The delta cell's full-node collateral comparator is split into
# scripts/lib/ifa/fault-injection-collateral-nodes.sh:
#
# The numbered catalog of every cell this gate dispatches lives in
# docs/internal/ifa-fault-cell-catalog.md. It moved out when this script hit its
# 500-line cap; scripts/tests/test-verify-ifa-fault-injection.sh asserts the entry
# count there matches the ifa_fault_shard_run dispatch count below, so the two
# cannot drift apart silently.
#
# Cells 2, 3, 6, 7, 8, and 9 do NOT go through faultreplay's kill-worker-after-claim /
# expire-lease-mid-handler fault kinds: those two kinds only have a hermetic,
# in-process WorkSource decorator (go/tools/internal/replay/fault's
# FaultingWorkSource, consumed by faultreplay.RunFault) -- there is no
# ifafaultinjection-tagged wiring of FaultingWorkSource into go/cmd/reducer
# against real Postgres. Acting directly on the live process/row is this
# gate's own mechanism for those cells, matching the T2/T3 manual proofs this
# gate automates (see issue #4580 history): kill -9 the host reducer mid-
# drain converges via the 1-minute lease reclaim in ~65s with zero dead
# letters, and a forced lease expiry converges the same way from the
# handler-side trigger.
#
# fail-terminal is deliberately NOT included: it has no live seam --
# go/internal/storage/cypher/fault/executor/fault.go's applyFault leaves it
# explicitly inert, and its owning decorator is the same hermetic-only
# FaultingWorkSource the kill cells above cannot use live. Out of scope; an explicit, honest gap.
#
# Flake policy: NO retry-to-green, ever. A digest mismatch or a non-zero
# dead_letter count after a cell's drain is a real concurrency/recovery
# defect -- root-cause it, never lower workers, retry, or otherwise normalize
# it away (serializing work does not fix a race). A fault that never fires is an inert
# script, not a pass, so every cell checks that its own fault actually fired:
#   - a claimed-row proof for cells 2/3/6/7/8/9/17/20/23/26/29/32/35/38/41/44/47/50/53/56/59/62/65/68/71
#   - a once-fired marker for cells 4/12/13/14/15/18/21/24/27/30/33/36/39/42/45/48/51/54/57/60/63/66/69/72/74/75/76
#   - a sentinel-fired proof for cell 5
#
# Usage:
#   scripts/verify/ifa-fault-injection.sh [--no-compose] [--keep] [--list-cells] [--shard k/n]
#     --no-compose  assume Postgres + the graph backend are already running on the
#                   configured ports; skip compose up/down here. Cell 5
#                   (restart-backend-between-phase-groups) needs this script
#                   to own the compose lifecycle to restart the graph service, so
#                   --no-compose SKIPS cell 5 with an explicit warning rather
#                   than silently no-op'ing the restart.
#     --keep        leave the last cell's work dir (every digest + full
#                   canonical dump + logs, for a mismatch diff) in place.
#     --list-cells  print the ordered cell list (or, combined with --shard,
#                   just that shard's cells) and exit 0. Fully hermetic: no
#                   Docker, compose, build, or Postgres step runs first.
#     --shard k/n   run only the atomic cell groups assigned to shard k of n.
#                   Both k and n are required -- there is no default; a bare
#                   "--shard 2" is rejected as malformed. CI drives this gate
#                   with n=15, scripts/lib/ifa/fault-shard.sh's
#                   IFA_FAULT_SHARD_DEFAULT_N. cell_baseline still runs in
#                   every shard. See that file for the partition table.
#     --event/--ref/--changed-files-file
#                   cadence selector (scripts/lib/ifa/fault-path-select.sh): PR
#                   narrows (fail-safe full), push main runs smoke, else full.

# Refuse to run under bash < 4.4 (or a non-bash shell): see
# scripts/verify/ifa-determinism.sh's identical guard for the false-pass
# hazard this avoids (a nounset abort masked by the EXIT trap as exit 0).
if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
	printf '%s: requires bash >= 4.4 (running under %s).
' "${0##*/}" "${BASH_VERSION:-non-bash shell}" >&2
	printf '  On bash < 4.4 a nounset abort can be masked by the EXIT trap as a false PASS;
' >&2
	printf '  re-run under bash >= 4.4 (e.g. /opt/homebrew/bin/bash, or run `brew install bash`).
' >&2
	exit 3
fi
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${repo_root}"

# shellcheck source=scripts/lib/ifa/determinism-common.sh
source "${repo_root}/scripts/lib/ifa/determinism-common.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-common.sh
source "${repo_root}/scripts/lib/ifa/fault-injection-common.sh"
# Cell 3's forced-expiry re-claim assertion. Separate file because
# ifa_fault_injection_common.sh sits at 498 of the 500-line cap.
# shellcheck source=scripts/lib/ifa/fault-reclaim-assert.sh
source "${repo_root}/scripts/lib/ifa/fault-reclaim-assert.sh"
# Per-statement hold script + marker helpers (#8539 seam). Separate file for
# the same cap reason: the hold helpers would push common.sh over 500.
# shellcheck source=scripts/lib/ifa/fault-injection-hold.sh
source "${repo_root}/scripts/lib/ifa/fault-injection-hold.sh"
# shellcheck source=scripts/lib/ifa/fault-lease-expiry-barrier.sh
source "${repo_root}/scripts/lib/ifa/fault-lease-expiry-barrier.sh"
# shellcheck source=scripts/lib/ifa/fault-injection-sources.sh
source "${repo_root}/scripts/lib/ifa/fault-injection-sources.sh"
# ----------------------------------------------------------------------------
# Configuration. One Compose project + one port triple reused across every
# cell (torn down with `down -v` between cells) -- distinct from every
# sibling verify-ifa-*.sh default: golden-corpus-gate (15432/7687/7474),
# replay-drive (15532/7788/7575), dead-letter-determinism (15635/7792/7679),
# determinism (15636/7793/7680), dead-letter-matrix (15637/7794/7681).
# ----------------------------------------------------------------------------
: "${FAULT_COMPOSE_PROJECT:=eshu-ifa-fault-injection-$$}"
export ESHU_POSTGRES_PORT="${ESHU_POSTGRES_PORT:-15642}"
export NEO4J_BOLT_PORT="${NEO4J_BOLT_PORT:-7801}"
export NEO4J_HTTP_PORT="${NEO4J_HTTP_PORT:-7688}"
: "${ESHU_POSTGRES_PASSWORD:=change-me}"
: "${ESHU_NEO4J_PASSWORD:=change-me}"
# Headroom over this gate's two slowest natural recovery mechanics: the fixed 1-minute reducer lease and the
# default 30s (+jitter) queue-retry lane below (cells 4/12/13/14/15/18/21/24/27/30/33/36/39/42/45/48/51/54/57/60/63/66/69/72/74/75/76's queue-retry lane -- see go/internal/app/reducer/main_helpers.go and go/internal/runtime/retry_policy.go).
: "${GATE_DRAIN_TIMEOUT:=4m}"
# 120s general CI margin; lock-vs-projector ordering fixed the CI codeowners failure, not this budget.
: "${CLAIMED_ROW_WAIT_TIMEOUT:=120}"
: "${RESTART_SENTINEL_WAIT_TIMEOUT:=90}"

# Deploy lanes moved to eshu-deploy under #8871: the Compose file comes
# from the ESHU_DEPLOY_CHECKOUT checkout (CI pins the extraction commit).
: "${ESHU_DEPLOY_CHECKOUT:?ESHU_DEPLOY_CHECKOUT must point at an eshu-hq/eshu-deploy checkout; the gate workflow checks it out at the pinned extraction commit}"
# Neo4j is the default graph backend; ESHU_GRAPH_BACKEND=nornicdb restores the
# retired NornicDB variant for a manual run (scripts/lib/ifa/graph-backend.sh).
ifa_graph_backend_init || exit 2
compose_file="$(ifa_graph_compose_file "${ESHU_DEPLOY_CHECKOUT}")"
[[ -f "${compose_file}" ]] || { printf 'verify-ifa-fault-injection: compose file %s missing from ESHU_DEPLOY_CHECKOUT=%s\n' "${compose_file}" "${ESHU_DEPLOY_CHECKOUT}" >&2; exit 1; }
cassette="${repo_root}/testdata/cassettes/gcpcloud/supply-chain-demo.json"
drive_workers=4

# Committed materialized-edge family cassettes and their expected-set files,
# shared verbatim with scripts/verify/ifa-determinism.sh. Every family below
# is driven into every cell alongside the demo-org + synth-multiscope
# cassettes (the deployable-unit family excepted -- see drive_all_cassettes'
# header), and the fault-free baseline's own graph is exact-set asserted, so a
# fault that silently dropped an edge on recovery diverges the digest and
# fails instead of passing vacuously.
# shellcheck source=scripts/lib/ifa/family-fixtures.sh
source "${repo_root}/scripts/lib/ifa/family-fixtures.sh"

: "${SYNTH_MULTISCOPE_SEED:=4580}"
: "${SYNTH_MULTISCOPE_PROJECTS:=8}"
: "${SYNTH_MULTISCOPE_RESOURCES:=64}"

# Edge-operation MERGE anchors (one per fail-graph-write cell family) live in
# scripts/lib/ifa/fault-injection-edge-anchors.sh -- extracted when this gate
# hit its 500-line cap. Sourced here, before any cell reads them.
# shellcheck source=scripts/lib/ifa/fault-injection-edge-anchors.sh
source "${repo_root}/scripts/lib/ifa/fault-injection-edge-anchors.sh"

# EXIT-trap cleanup lives in scripts/lib/ifa/fault-injection-cleanup.sh --
# extracted when this gate hit its 500-line cap a second time. Sourced here,
# before `trap cleanup EXIT` below can fire.
# shellcheck source=scripts/lib/ifa/fault-injection-cleanup.sh
source "${repo_root}/scripts/lib/ifa/fault-injection-cleanup.sh"

ifa_fault_shard_parse_args "${BASH_SOURCE[0]}" "$@"

[[ -f "${cassette}" ]] || { echo "verify-ifa-fault-injection: cassette not found: ${cassette}" >&2; exit 1; }
ifa_family_fixtures_require verify-ifa-fault-injection

work_dir="$(mktemp -d -t ifa-fault-injection.XXXXXX)"
bin_dir="${IFA_FAULT_PREBUILT_BIN_DIR:-${work_dir}/bin}"
tagged_bin_dir="${IFA_FAULT_PREBUILT_TAGGED_BIN_DIR:-${work_dir}/bin-fault}"
log_dir="${work_dir}/logs"
mkdir -p "${bin_dir}" "${tagged_bin_dir}" "${log_dir}"
ifa_deployable_unit_live_init_maintenance_scratch "${work_dir}"

bg_pids=()
ifa_documentation_ack_barrier_active=0
ifa_documentation_ack_holder_owned=0
ifa_documentation_ack_ddl_owned=0
ifa_documentation_ack_barrier_cell=""
ifa_documentation_ack_holder_pid=""
ifa_documentation_ack_holder_backend_pid=""
ifa_documentation_ack_waiter_pid=""
ifa_documentation_ack_run_id=""
ifa_documentation_ack_producers_safe=1
ifa_documentation_ack_producer_pids=()

log() { printf '\n=== %s ===\n' "$*"; }
die() { printf 'verify-ifa-fault-injection: %s\n' "$*" >&2; exit 1; }

trap cleanup EXIT

# ----------------------------------------------------------------------------
# Shared runtime environment (mirrors verify-ifa-determinism.sh's block).
# ESHU_REDUCER_WORKERS is pinned >1 so cell 3 (expire-lease-mid-handler) can
# be reclaimed by a DIFFERENT worker goroutine in the same process while the
# original handler is still in flight, mirroring faultreplay.Config's own
# Workers>=2 requirement for the hermetic equivalent (runner.go's validate).
# ----------------------------------------------------------------------------
export NEO4J_URI="bolt://localhost:${NEO4J_BOLT_PORT}"
export NEO4J_USERNAME=neo4j
export NEO4J_PASSWORD="${ESHU_NEO4J_PASSWORD}"
export NEO4J_DATABASE="${IFA_GRAPH_DATABASE}"
export ESHU_NEO4J_DATABASE="${IFA_GRAPH_DATABASE}"
export DEFAULT_DATABASE="${IFA_GRAPH_DATABASE}"
export ESHU_POSTGRES_DSN="postgresql://eshu:${ESHU_POSTGRES_PASSWORD}@localhost:${ESHU_POSTGRES_PORT}/eshu"
export ESHU_CONTENT_STORE_DSN="${ESHU_POSTGRES_DSN}"
export ESHU_LISTEN_ADDR="127.0.0.1:0"
export ESHU_METRICS_ADDR="127.0.0.1:0"
export ESHU_REDUCER_WORKERS=4
unset ESHU_PPROF_ADDR || true

# shellcheck source=scripts/lib/common/ci-image-compose.sh
source "${repo_root}/scripts/lib/common/ci-image-compose.sh"
if [[ "${use_compose}" -eq 1 ]]; then
	eshu_ci_compose_prepare "${repo_root}" -p "${FAULT_COMPOSE_PROJECT}" -f "${compose_file}" || die "CI image overlay preflight failed"
fi

if ifa_fault_prebuilt_bins_ready "${bin_dir}" "${tagged_bin_dir}"; then
	log "reuse prebuilt host binaries (${bin_dir}, ${tagged_bin_dir})"
else
	log "build host binaries"
	ifa_det_build_bin "${bin_dir}" bootstrap-data-plane || die "build bootstrap-data-plane failed"
	ifa_det_build_bin "${bin_dir}" ifa || die "build ifa failed"
	ifa_det_build_bin "${bin_dir}" ingester || die "build ingester failed"
	ifa_det_build_bin "${bin_dir}" reducer || die "build reducer failed"
	ifa_det_build_bin "${bin_dir}" golden-corpus-gate || die "build golden-corpus-gate failed"
	# Sixth binary (#5993): deployable_unit cells run one bootstrap-index maintenance pass (untagged).
	ifa_det_build_bin "${bin_dir}" bootstrap-index || die "build bootstrap-index failed"
	log "build tagged host reducer (-tags ifafaultinjection, graph-fault and restart cells)"
	ifa_det_build_bin "${tagged_bin_dir}" reducer "ifafaultinjection" || die "build tagged reducer failed"
fi

log "generate synth-multiscope cassette (seed=${SYNTH_MULTISCOPE_SEED} projects=${SYNTH_MULTISCOPE_PROJECTS} resources=${SYNTH_MULTISCOPE_RESOURCES})"
synth_cassette="${work_dir}/synth-multiscope.json"
"${bin_dir}/eshu-ifa" synth-cassette \
	-seed "${SYNTH_MULTISCOPE_SEED}" \
	-projects "${SYNTH_MULTISCOPE_PROJECTS}" \
	-resources "${SYNTH_MULTISCOPE_RESOURCES}" \
	-out "${synth_cassette}" \
	|| die "ifa synth-cassette failed"
[[ -s "${synth_cassette}" ]] || die "ifa synth-cassette produced an empty or missing file: ${synth_cassette}"

declare -A digests
declare -A wall_times

ifa_fault_shard_run cell_baseline
ifa_fault_shard_run cell_killworker
ifa_fault_shard_run cell_expirelease
ifa_fault_shard_run cell_failgraphwrite
ifa_fault_shard_run cell_restartbackend
ifa_fault_shard_run cell_killworker_sql
ifa_fault_shard_run cell_killworker_code_calls
ifa_fault_shard_run cell_killworker_documentation
ifa_fault_shard_run cell_killworker_rationale
ifa_fault_shard_run cell_duplicatedelivery
ifa_fault_shard_run cell_deltaretract
# cell_failgraphwrite_sql is a permanent member of the matrix as of #5974.
# The full account of why it was held out for months on three successive wrong
# diagnoses -- and the lesson that outlives the cell -- now lives beside the
# cell itself, in scripts/lib/ifa/fault-injection-sql-cells.sh's header.
ifa_fault_shard_run cell_failgraphwrite_sql
ifa_fault_shard_run cell_failgraphwrite_code_calls
ifa_fault_shard_run cell_failgraphwrite_documentation
ifa_fault_shard_run cell_failgraphwrite_rationale

# deployable_unit_edges cells (#5993). Ordering matters: the family-scoped
# baseline must precede its two fault cells. The full ruling on why a scoped
# baseline is required at all lives in that family's own cell library.
ifa_fault_shard_run cell_baseline_deployable_unit
ifa_fault_shard_run cell_killworker_deployable_unit
ifa_fault_shard_run cell_failgraphwrite_deployable_unit

# codeowners_ownership_edges (#5992), cells 19-21; baseline first (it sets digests[baseline_codeowners] + baseline_codeowners_retried).
# Wrapped: #6160 landed these before sharding, so bare dispatch would run in all shards and the partition would be false.
# mirror's exact-cover proof no longer described. The shard-cases count pin
# caught it on the merge.
ifa_fault_shard_run cell_baseline_codeowners
ifa_fault_shard_run cell_killworker_codeowners
ifa_fault_shard_run cell_failgraphwrite_codeowners
ifa_fault_shard_run cell_baseline_repo_dependency
ifa_fault_shard_run cell_killworker_repo_dependency
ifa_fault_shard_run cell_failgraphwrite_repo_dependency
# submodule_pin_edges (#6002), cells 25-27; baseline first (it sets
# digests[baseline_submodule_pin] + baseline_submodule_pin_retried), same trio
# shape as codeowners above.
ifa_fault_shard_run cell_baseline_submodule_pin
ifa_fault_shard_run cell_killworker_submodule_pin
ifa_fault_shard_run cell_failgraphwrite_submodule_pin
# kubernetes_namespace_environment (#6309), iam_instance_profile_role
# (#6309), iam_can_assume, iam_can_perform, ec2_uses_profile, s3_logs_to,
# iam_escalation (#6228 fault halves), and authenticates_vault_role (#6228
# slice A): direct-materialization
# families in this gate. Each trio is baseline first (sole writer of that
# family's digest and retry baseline), same shape as codeowners above.
ifa_fault_shard_run cell_baseline_kubernetes_namespace_environment
ifa_fault_shard_run cell_killworker_kubernetes_namespace_environment
ifa_fault_shard_run cell_failgraphwrite_kubernetes_namespace_environment
ifa_fault_shard_run cell_baseline_iam_instance_profile_role
ifa_fault_shard_run cell_killworker_iam_instance_profile_role
ifa_fault_shard_run cell_failgraphwrite_iam_instance_profile_role
ifa_fault_shard_run cell_baseline_iam_can_assume
ifa_fault_shard_run cell_killworker_iam_can_assume
ifa_fault_shard_run cell_failgraphwrite_iam_can_assume
# iam_can_perform (#6228 fault half): fourth direct-materialization family in
# this gate. Trio is baseline first (sole writer of that family's digest and
# retry baseline), same shape as the #6309 trios and the iam_can_assume trio above.
ifa_fault_shard_run cell_baseline_iam_can_perform
ifa_fault_shard_run cell_killworker_iam_can_perform
ifa_fault_shard_run cell_failgraphwrite_iam_can_perform
# ec2_uses_profile (#6228 fault half): fifth direct-materialization family in
# this gate. Trio is baseline first (sole writer of that family's digest and
# retry baseline), same shape as the #6309 trios and the iam_can_assume trio above.
ifa_fault_shard_run cell_baseline_ec2_uses_profile
ifa_fault_shard_run cell_killworker_ec2_uses_profile
ifa_fault_shard_run cell_failgraphwrite_ec2_uses_profile
# s3_logs_to (#6228 fault half): sixth direct-materialization family in
# this gate. Trio is baseline first (sole writer of that family's digest and
# retry baseline), same shape as the trios above.
ifa_fault_shard_run cell_baseline_s3_logs_to
ifa_fault_shard_run cell_killworker_s3_logs_to
ifa_fault_shard_run cell_failgraphwrite_s3_logs_to
# cloud_resource (#8358): the predicate-scoped direct family. Baseline
# first (sole writer of the family digest and the
# aws_relationship_materialization retry baseline), same trio shape.
ifa_fault_shard_run cell_baseline_cloud_resource
ifa_fault_shard_run cell_killworker_cloud_resource
ifa_fault_shard_run cell_failgraphwrite_cloud_resource
# iam_escalation (#6228 fault half): seventh direct family, baseline first,
# same trio shape as above.
ifa_fault_shard_run cell_baseline_iam_escalation
ifa_fault_shard_run cell_killworker_iam_escalation
ifa_fault_shard_run cell_failgraphwrite_iam_escalation
# authenticates_vault_role (#6228 slice A): eighth direct family, baseline
# first, same trio shape as above.
ifa_fault_shard_run cell_baseline_authenticates_vault_role
ifa_fault_shard_run cell_killworker_authenticates_vault_role
ifa_fault_shard_run cell_failgraphwrite_authenticates_vault_role
# uses_vault_policy (#6228 slice A + #8539 seam): ninth direct family,
# baseline first, full trio -- the kill cell holds the family's own
# USES_VAULT_POLICY MERGE at the graph-executor seam
# (hold-statement-before-delegation), so no handler-stage wait is borrowed
# from authenticates_vault_role.
ifa_fault_shard_run cell_baseline_uses_vault_policy
ifa_fault_shard_run cell_kill_uses_vault_policy
ifa_fault_shard_run cell_failgraphwrite_uses_vault_policy
# built_from (#6228 slice C live leaf): tenth direct family, baseline
# first, same trio shape as above.
ifa_fault_shard_run cell_baseline_built_from
ifa_fault_shard_run cell_killworker_built_from
ifa_fault_shard_run cell_failgraphwrite_built_from
# cloud_resource_container_image (#6228 slice D live leaf): eleventh direct
# family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_cloud_resource_container_image
ifa_fault_shard_run cell_killworker_cloud_resource_container_image
ifa_fault_shard_run cell_failgraphwrite_cloud_resource_container_image
# crossplane_satisfied_by (#6228 crossplane live leaf): twelfth direct
# family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_crossplane_satisfied_by
ifa_fault_shard_run cell_killworker_crossplane_satisfied_by
ifa_fault_shard_run cell_failgraphwrite_crossplane_satisfied_by
# derived_from (#6228 derived_from live leaf): thirteenth direct
# family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_derived_from
ifa_fault_shard_run cell_killworker_derived_from
ifa_fault_shard_run cell_failgraphwrite_derived_from
# code_interproc_evidence (#6228 code_interproc_evidence live leaf):
# fourteenth direct family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_code_interproc_evidence
ifa_fault_shard_run cell_killworker_code_interproc_evidence
ifa_fault_shard_run cell_failgraphwrite_code_interproc_evidence
# code_taint_evidence (#6228 code_taint_evidence live leaf):
# fifteenth direct family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_code_taint_evidence
ifa_fault_shard_run cell_killworker_code_taint_evidence
ifa_fault_shard_run cell_failgraphwrite_code_taint_evidence
# observability_coverage (#6228 observability_coverage live leaf): sixteenth
# direct family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_observability_coverage
ifa_fault_shard_run cell_killworker_observability_coverage
ifa_fault_shard_run cell_failgraphwrite_observability_coverage
# incident_routing_evidence (#6228 incident_routing_evidence live leaf):
# seventeenth direct family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_incident_routing_evidence
ifa_fault_shard_run cell_killworker_incident_routing_evidence
ifa_fault_shard_run cell_failgraphwrite_incident_routing_evidence
# publishes (#6228 publishes live leaf): eighteenth
# direct family, baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_publishes
ifa_fault_shard_run cell_killworker_publishes
ifa_fault_shard_run cell_failgraphwrite_publishes
# grants_secret_read (#6228 remainder + #8539 seam): nineteenth direct
# family, same trio shape as above (statement-hold kill, no handler wait).
ifa_fault_shard_run cell_baseline_grants_secret_read
ifa_fault_shard_run cell_kill_grants_secret_read
ifa_fault_shard_run cell_failgraphwrite_grants_secret_read
# semantic_entity_containment (#6228 live drive): twentieth direct family, same trio shape.
ifa_fault_shard_run cell_baseline_semantic_entity_containment
ifa_fault_shard_run cell_killworker_semantic_entity_containment
ifa_fault_shard_run cell_failgraphwrite_semantic_entity_containment
# security_group_sg_rule (#6228 secgroup-pair live leaf, FIRST-LANDED):
# twenty-first direct family, handler-stage kill trio (table_lock:fact_records
# with the triple readiness banked before the lock), baseline first, same
# trio shape as above.
ifa_fault_shard_run cell_baseline_security_group_sg_rule
ifa_fault_shard_run cell_killworker_security_group_sg_rule
ifa_fault_shard_run cell_failgraphwrite_security_group_sg_rule
# security_group_rule_endpoint (#6228 secgroup-pair live leaf, SECOND):
# twenty-second direct family, per-statement-hold kill trio (the sg_rule
# row owns the handler wait by first-landed tie-break), baseline first,
# same trio shape as above.
ifa_fault_shard_run cell_baseline_security_group_rule_endpoint
ifa_fault_shard_run cell_killworker_security_group_rule_endpoint
ifa_fault_shard_run cell_failgraphwrite_security_group_rule_endpoint
# s3_external_principal_grant (#6228 s3-grant live leaf): twenty-third
# direct family, standard handler-stage kill trio, baseline first, same
# trio shape as above.
ifa_fault_shard_run cell_baseline_s3_external_principal_grant
ifa_fault_shard_run cell_killworker_s3_external_principal_grant
ifa_fault_shard_run cell_failgraphwrite_s3_external_principal_grant
# assumes_iam_role (#6228 assumes_iam_role live leaf): twenty-fourth
# direct family, per-statement-hold kill trio (statement_hold wait, no
# handler wait -- the shared handler wait stays first-landed-owned by
# authenticates_vault_role, arbiter verdict Option B on #6228), baseline
# first, same trio shape as above.
ifa_fault_shard_run cell_baseline_assumes_iam_role
ifa_fault_shard_run cell_kill_assumes_iam_role
ifa_fault_shard_run cell_failgraphwrite_assumes_iam_role
# inheritance_edges (#5996) and shell_exec (#6001): generic dispatch, baseline
# first in each trio (sole writer of that family's digest and retry baseline;
# the atomic-group ordering check enforces it). Both are FAULT_SHARED_DRIVE=0,
# which is why each needs its own baseline -- see ifa_fault_generic_cells.sh.
ifa_fault_shard_run cell_baseline_inheritance
ifa_fault_shard_run cell_killworker_inheritance
ifa_fault_shard_run cell_failgraphwrite_inheritance
ifa_fault_shard_run cell_baseline_shell_exec
ifa_fault_shard_run cell_killworker_shell_exec
ifa_fault_shard_run cell_failgraphwrite_shell_exec

# workload_dependency (#6003, cells 70-72) and the handles_route/runs_in/
# invokes_cloud_action group (#5995/#6000/#5997, cells 73-79,
# scripts/lib/ifa/fault-injection-symbol-runtime-cells.sh): each baseline
# must run before its recovery cells in the same atomic shard group. The
# trio's runner-lease kill cells follow the three graph-write cells.
ifa_fault_shard_run cell_baseline_workload_dependency
ifa_fault_shard_run cell_killworker_workload_dependency
ifa_fault_shard_run cell_failgraphwrite_workload_dependency
ifa_fault_shard_run cell_baseline_symbol_runtime
ifa_fault_shard_run cell_failgraphwrite_handles_route
ifa_fault_shard_run cell_failgraphwrite_runs_in
ifa_fault_shard_run cell_failgraphwrite_invokes_cloud_action
ifa_fault_shard_run cell_killworker_handles_route
ifa_fault_shard_run cell_killworker_runs_in
ifa_fault_shard_run cell_killworker_invokes_cloud_action
ifa_fault_shard_run cell_baseline_kubernetes_correlation
ifa_fault_shard_run cell_killworker_kubernetes_correlation
ifa_fault_shard_run cell_failgraphwrite_kubernetes_correlation
ifa_fault_shard_run cell_baseline_workload_cloud_relationship
ifa_fault_shard_run cell_killworker_workload_cloud_relationship
ifa_fault_shard_run cell_failgraphwrite_workload_cloud_relationship
# runtime_declaration (#6228 runtime_declaration live leaf): twenty-seventh
# direct family (dispatched here, after the workload_cloud_relationship
# trio, by gate order), baseline first, same trio shape as above.
ifa_fault_shard_run cell_baseline_runtime_declaration
ifa_fault_shard_run cell_killworker_runtime_declaration
ifa_fault_shard_run cell_failgraphwrite_runtime_declaration
# uses_service_account (#6228 uses_service_account live leaf): twenty-eighth
# direct family (dispatched here, after the runtime_declaration trio, by
# gate order), baseline first, same trio shape as above except the kill cell
# holds the USES_SERVICE_ACCOUNT MERGE at the per-statement hold seam (#8539)
# instead of a handler-stage killworker cell.
ifa_fault_shard_run cell_baseline_uses_service_account
ifa_fault_shard_run cell_kill_uses_service_account
ifa_fault_shard_run cell_failgraphwrite_uses_service_account
# advisory_group (#10466): twenty-ninth direct family in this gate's order, baseline first.
ifa_fault_shard_run cell_baseline_advisory_group
ifa_fault_shard_run cell_killworker_advisory_group
ifa_fault_shard_run cell_failgraphwrite_advisory_group
# supply_chain_impact (#10880 PR-C2): one fault-free Postgres-digest cell, trigger armed.
ifa_fault_shard_run cell_impact_family

log "PASS: fault-injection matrix green (project ${FAULT_COMPOSE_PROJECT}, postgres:${ESHU_POSTGRES_PORT}, neo4j-bolt:${NEO4J_BOLT_PORT})"
for cell in "${!digests[@]}"; do
	printf '  %s: digest=%s wall=%ss\n' "${cell}" "${digests[${cell}]}" "${wall_times[${cell}]:-n/a}"
done
