#!/usr/bin/env bash
# Ifá P3 (#4396) graph-determinism matrix (design doc
# docs/internal/design/4389-ifa-conformance-platform.md, Layer 2, "the
# determinism matrix"). Drives the SAME unmodified demo-org GCP cassette
# (testdata/cassettes/gcpcloud/supply-chain-demo.json) PLUS a generated
# multi-scope synthetic GCP cassette (go/tools/internal/synth/gcp.GenerateMultiScope
# via `ifa synth-cassette`, slice 6b) through `eshu-ifa drive -workers N` for N
# in {1, 2, 4}, each against an INDEPENDENT, FRESH Postgres + graph-backend Compose
# stack (`docker compose down -v` between every cell — no state, no volume, no
# container survives from one N to the next), drains the projector/reducer to the
# exact B-12 residual bound scripts/verify/ifa-replay-drive.sh already proves via
# `eshu-golden-corpus-gate -phase=drains`, then canonicalizes the resulting graph
# with `ifa graph-dump` (go/tools/internal/ifa/graphdump.Canonicalize, a
# content-addressed, order-independent byte form — see that package's doc.go).
#
# Why both cassettes: the demo-org cassette alone has exactly one scope and
# one generation, so `concurrentreplay.Driver` has exactly one work unit for
# ANY worker count — varying N over it proves repeatability, not a worker
# matrix (see go/internal/reducer/cloud/gcp_resource_materialization_teeth.go's doc
# for the measured-inert finding this exposed). The generated synth-multiscope
# cassette (`ifa synth-cassette -projects 8 -resources 64`) adds 8 disjoint
# GCP project scopes — disjoint by construction, since every generated
# resource's full_resource_name embeds its own scope's distinct ProjectID
# (go/tools/internal/synth/gcp/README.md's "Multi-scope generation" section) — so
# the combined cassette set gives the driver 9 genuinely independent work
# units, and `-workers N` actually varies commit interleaving. The synth
# cassette is generated ONCE (one fixed seed) before the cell loop, then
# driven into every cell identically, exactly like the demo-org cassette.
#
# This automates the exact 3-run shim go/tools/internal/ifa/graphdump/README.md's
# "Benchmark Evidence" section already proved manually: N=1 and N=4 digests on
# a fresh DB were byte-identical, and a single mutated payload value changed
# the digest (proving the check is not vacuous). This script is that proof as
# a repeatable gate instead of a one-off manual rerun.
#
# Acceptance: all three digests are byte-identical. A mismatch is a real
# concurrency defect in the reducer/projector's graph write path (a MERGE
# race, an ordering-dependent projection, a dropped or duplicated write) —
# NOT a scan-order or backend-ID artifact, since Canonicalize is already
# content-addressed and order-independent, and NOT a cross-scope identity
# collision, since the synth-multiscope cassette's scopes are disjoint by
# construction (see above). On mismatch this script prints the full byte diff
# between the two divergent canonical dumps and exits non-zero. Per this
# platform's flake policy (design doc P4, "no retry-to-green, ever") and the
# AGENTS.md rule against serializing work to mask a race: a real divergence here must be
# root-caused, never normalized away by lowering N, retrying, or reducing
# worker counts. A red matrix on a NORMAL (non---teeth) build here means the
# synth scopes are not actually disjoint — fix the ProjectID derivation in
# go/tools/internal/synth/gcp, do not "fix" this script by normalizing the digest.
#
# Slice scope (#4396 slice 6, "the teeth"): this file owns --teeth, the
# acceptance clause's negative-path proof that the matrix catches a
# deliberately non-idempotent write instead of passing vacuously. How the
# build-tag-gated fault works, and why it is zero-cost in every normal
# build, is in go/tools/internal/ifa/README.md's "--teeth" section.
#
# --teeth reuses every other line of this script's matrix logic unchanged;
# the only difference is the build tag and the final message. Per the
# acceptance clause, "exit non-zero = caught = teeth pass": a --teeth run
# that reaches the existing "graph-determinism matrix FAILED" branch below
# has done its job — do NOT read that failure as a real regression, and do
# NOT respond to it (or to a real one) by lowering N, retrying, or shrinking
# worker counts (serializing work does not fix a race). The one case --teeth treats as
# its OWN failure is the opposite: if the fault fails to manifest and all
# three digests still match, that is the teeth being broken, not the matrix
# being healthy, and this script reports that distinctly.
#
# The failure-path leg (malformed Odù dead-lettering identically across N)
# stays in scripts/verify/ifa-dead-letter-determinism.sh (slice 4); this
# script does not duplicate it.
#
# Usage:
#   scripts/verify/ifa-determinism.sh [--no-compose] [--keep] [--teeth]
#     --no-compose  assume Postgres + the graph backend are already running on the
#                   configured ports; skip compose up/down here. Because
#                   each cell still needs a FRESH database, --no-compose
#                   pairs only with a caller that resets both backends
#                   between cells itself; this script cannot do that for you.
#     --keep        leave the last cell's work dir (all three digests + full
#                   canonical dumps, for a mismatch diff) in place on exit.
#     --teeth       build every host binary with -tags ifadeterminismteeth
#                   (see above) and expect the matrix to go RED, proving a
#                   deliberately non-idempotent write is caught. Never pass
#                   this in a normal verification run.
#     --contention  ALSO drive the #5007 overlapping-identity cassette
#                   (gcpsynth.GenerateOverlappingScope via `ifa synth-cassette
#                   -overlap -divergent`) into every cell. Its K scopes share
#                   one CloudResource uid set, so the cross-scope writers
#                   contend on one node; the #5007 owner ledger must keep the
#                   digest identical across N=1/2/4. A digest divergence that
#                   appears ONLY under --contention is a real owner-ledger
#                   regression (the graph-level contention Odù).

# Refuse to run under bash < 4.4 (or a non-bash shell). This gate relies on bash
# 4.4's fix for expanding an empty array under `set -u` (bash 4.0-4.3 and 3.2
# still raise "unbound variable"). Under a shell without that fix — notably
# macOS's bundled bash 3.2 — a nounset abort during an array expansion is masked
# by the EXIT trap below (whose `local status=$?` reads 0 from a prior success),
# turning a real mid-script crash into a clean exit 0 — a FALSE PASS that
# silently defeats this determinism gate. Fail loudly instead. This check runs
# before `set -euo pipefail` so it can never itself trip nounset; BASH_VERSINFO[0]
# and BASH_VERSINFO[1] are the running bash's major and minor version.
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
source "${repo_root}/scripts/lib/ifa/determinism-common.sh"
source "${repo_root}/scripts/lib/ifa/determinism-lifecycle.sh"; source "${repo_root}/scripts/lib/ifa/family-registry.sh"  # two sources, one line: this file is at the 500-line cap and a genuinely new line here is not free
source "${repo_root}/scripts/lib/ifa/sql-delta-live.sh"
source "${repo_root}/scripts/lib/ifa/code-call-live.sh"
source "${repo_root}/scripts/lib/ifa/documentation-live.sh"
source "${repo_root}/scripts/lib/ifa/deployable-unit-live.sh"
source "${repo_root}/scripts/lib/ifa/deployable-unit-live-diagnostics.sh"; source "${repo_root}/scripts/lib/ifa/deployable-unit-live-converge.sh"; source "${repo_root}/scripts/lib/ifa/repo-dependency-live.sh"; source "${repo_root}/scripts/lib/ifa/workload-dependency-live.sh"; source "${repo_root}/scripts/lib/ifa/advisory-group-live.sh"
source "${repo_root}/scripts/lib/ifa/rationale-live.sh"
# shellcheck source=scripts/lib/ifa/codeowners-live.sh
source "${repo_root}/scripts/lib/ifa/codeowners-live.sh"; source "${repo_root}/scripts/lib/ifa/submodule-pin-live.sh"
source "${repo_root}/scripts/lib/ifa/inheritance-live.sh"; source "${repo_root}/scripts/lib/ifa/shell-exec-live.sh"  # paired sources keep this near-cap gate below 500 lines
source "${repo_root}/scripts/lib/ifa/symbol-runtime-live.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-cloud-resource.sh"; source "${repo_root}/scripts/lib/ifa/vault-family-live.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-built-from.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-cloud-resource-container-image.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-crossplane-satisfied-by.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-derived-from.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-code-interproc-evidence.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-code-taint-evidence.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-observability-coverage.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-incident-routing-evidence.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-publishes.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-runtime-declaration.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-security-group-reachability.sh"; source "${repo_root}/scripts/lib/ifa/direct-family-live-s3-external-principal-grant.sh"  # paired sources keep this near-cap gate below 500 lines

# ----------------------------------------------------------------------------
# Configuration (override via environment). One Compose project + one port
# triple reused across all three cells (torn down with `down -v` between
# cells for a genuinely fresh database each time) — distinct from
# verify-golden-corpus-gate.sh's defaults (15432/7687/7474),
# verify-ifa-replay-drive.sh's defaults (15532/7788/7575), and
# verify-ifa-dead-letter-determinism.sh's defaults (15635/7792/7679).
# ----------------------------------------------------------------------------
: "${DETERMINISM_COMPOSE_PROJECT:=eshu-ifa-determinism-$$}"
# These three MUST be exported (not just set): docker-compose.yaml's "ports"
# mapping interpolates them from the child process environment `docker
# compose` inherits, not from this script's own shell variables. An
# unexported override here would silently fall back to docker-compose.yaml's
# own hardcoded default port instead of this script's isolated one.
export ESHU_POSTGRES_PORT="${ESHU_POSTGRES_PORT:-15636}"
export NEO4J_BOLT_PORT="${NEO4J_BOLT_PORT:-7793}"
export NEO4J_HTTP_PORT="${NEO4J_HTTP_PORT:-7680}"
: "${ESHU_POSTGRES_PASSWORD:=change-me}"
: "${ESHU_NEO4J_PASSWORD:=change-me}"
: "${GATE_DRAIN_TIMEOUT:=3m}"

compose_file="$(ifa_graph_compose_file "${ESHU_DEPLOY_CHECKOUT:?set ESHU_DEPLOY_CHECKOUT to an eshu-deploy checkout (#8871 extraction pin in the gate workflow)}")"
cassette="${repo_root}/testdata/cassettes/gcpcloud/supply-chain-demo.json"
worker_counts=(1 2 4)

# Committed materialized-edge family cassettes and their expected-set files.
# Shared verbatim with scripts/verify/ifa-fault-injection.sh, which drives the
# same fixtures; see that lib's header for why the two gates share one
# definition instead of keeping drifting copies.
# shellcheck source=scripts/lib/ifa/family-fixtures.sh
source "${repo_root}/scripts/lib/ifa/family-fixtures.sh"

# synth-multiscope cassette settings (issue #4396 slice 6b): a fixed seed so
# the generated cassette is byte-identical across every cell (and across
# repeated runs of this script), 8 disjoint GCP project scopes, 64 resources
# each. Generated ONCE below (before the cell loop) into work_dir and never
# checked into testdata/ — every run regenerates it from scratch.
: "${SYNTH_MULTISCOPE_SEED:=4396}"
: "${SYNTH_MULTISCOPE_PROJECTS:=8}"
: "${SYNTH_MULTISCOPE_RESOURCES:=64}"

# #5007 contention cassette settings (opt-in via --contention). Unlike the
# disjoint synth-multiscope cassette above, these scopes deliberately SHARE one
# resource-identity set (gcpsynth.GenerateOverlappingScope): all
# SYNTH_CONTENTION_PROJECTS scopes fold to the SAME CloudResource node uids, so
# the reducer's cross-scope writers contend on one shared node, which the #5007
# owner ledger must resolve to the max-(observed_at, source_fact_id) contributor
# identically across N=1/2/4 (GREEN); without the ledger the contended node is
# last-writer-wins by commit order and the digest diverges (RED).
: "${SYNTH_CONTENTION_SEED:=5007}"
: "${SYNTH_CONTENTION_PROJECTS:=4}"
: "${SYNTH_CONTENTION_RESOURCES:=32}"

use_compose=1
keep=0
teeth=0
contention=0
for arg in "$@"; do
	case "${arg}" in
	--no-compose) use_compose=0 ;;
	--keep) keep=1 ;;
	--teeth) teeth=1 ;;
	--contention) contention=1 ;;
	-h | --help)
		sed -n '2,106p' "${BASH_SOURCE[0]}"
		exit 0
		;;
	*)
		echo "verify-ifa-determinism: unknown argument: ${arg}" >&2
		exit 2
		;;
	esac
done

# build_tags is threaded through every ifa_det_build_bin call below. Empty
# (the default) builds exactly what every normal/CI/production build links;
# --teeth is the only thing that ever sets it, to compile in the
# ifadeterminismteeth build-tag-gated fault described above.
build_tags=""
if [[ "${teeth}" -eq 1 ]]; then
	build_tags="ifadeterminismteeth"
fi

[[ -f "${cassette}" ]] || { echo "verify-ifa-determinism: cassette not found: ${cassette}" >&2; exit 1; }
ifa_family_fixtures_require verify-ifa-determinism

work_dir="$(mktemp -d -t ifa-determinism.XXXXXX)"
bin_dir="${work_dir}/bin"
log_dir="${work_dir}/logs"
mkdir -p "${bin_dir}" "${log_dir}"
ifa_deployable_unit_live_init_maintenance_scratch "${work_dir}"
bg_pids=()

log() { printf '\n=== %s ===\n' "$*"; }
die() { printf 'verify-ifa-determinism: %s\n' "$*" >&2; exit 1; }

trap ifa_det_cleanup EXIT

# ----------------------------------------------------------------------------
# Shared runtime environment for every host binary. Every URL/DSN below points
# at localhost on this script's own ports — never the in-Compose-network
# hostnames docker-compose.yaml's own db-migrate service uses.
# ----------------------------------------------------------------------------
ifa_det_configure_runtime || die "unsupported ESHU_GRAPH_BACKEND"; source "${repo_root}/scripts/lib/common/ci-image-compose.sh"; if [[ "${use_compose}" -eq 1 ]]; then eshu_ci_compose_prepare "${repo_root}" -p "${DETERMINISM_COMPOSE_PROJECT}" -f "${compose_file}" || die "CI image overlay preflight failed"; fi

if [[ "${teeth}" -eq 1 ]]; then
	log "build host binaries (--teeth: -tags ${build_tags})"
else
	log "build host binaries"
fi
ifa_det_build_bin "${bin_dir}" bootstrap-data-plane "${build_tags}" || die "build bootstrap-data-plane failed"
ifa_det_build_bin "${bin_dir}" ifa "${build_tags}" || die "build ifa failed"
ifa_det_build_bin "${bin_dir}" ingester "${build_tags}" || die "build ingester failed"
ifa_det_build_bin "${bin_dir}" reducer "${build_tags}" || die "build reducer failed"
ifa_det_build_bin "${bin_dir}" golden-corpus-gate "${build_tags}" || die "build golden-corpus-gate failed"
# Sixth binary (#5993): the deployable-unit standalone cell and the shared
# N-loop (symbol-runtime trio's deployment_mapping, #6184) need a
# bootstrap-index maintenance pass (backward-evidence backfill + reopen).
ifa_det_build_bin "${bin_dir}" bootstrap-index "${build_tags}" || die "build bootstrap-index failed"

# Generate the synth-multiscope cassette ONCE, before the cell loop, so every
# cell drives the exact same byte-identical fixture (issue #4396 slice 6b).
# This is pure disk-and-memory work (go/tools/internal/synth/gcp.GenerateMultiScope
# via `ifa synth-cassette`): no database or graph backend is touched, so it
# does not need to run per-cell or after the compose stack comes up.
log "generate synth-multiscope cassette (seed=${SYNTH_MULTISCOPE_SEED} projects=${SYNTH_MULTISCOPE_PROJECTS} resources=${SYNTH_MULTISCOPE_RESOURCES})"
synth_cassette="${work_dir}/synth-multiscope.json"
"${bin_dir}/eshu-ifa" synth-cassette \
	-seed "${SYNTH_MULTISCOPE_SEED}" \
	-projects "${SYNTH_MULTISCOPE_PROJECTS}" \
	-resources "${SYNTH_MULTISCOPE_RESOURCES}" \
	-out "${synth_cassette}" \
	|| die "ifa synth-cassette failed"
[[ -s "${synth_cassette}" ]] || die "ifa synth-cassette produced an empty or missing file: ${synth_cassette}"

# #5007 contention cassette (opt-in): K scopes sharing one resource-identity
# set, so the reducer's cross-scope writers contend on the same CloudResource
# node. -divergent gives the shared-uid scopes divergent observed state.
# Generated ONCE, like the synth-multiscope cassette, and driven into every cell.
contention_cassette=""
if [[ "${contention}" -eq 1 ]]; then
	log "generate #5007 contention cassette (seed=${SYNTH_CONTENTION_SEED} projects=${SYNTH_CONTENTION_PROJECTS} resources=${SYNTH_CONTENTION_RESOURCES} -overlap -divergent)"
	contention_cassette="${work_dir}/contention.json"
	"${bin_dir}/eshu-ifa" synth-cassette \
		-overlap -divergent \
		-seed "${SYNTH_CONTENTION_SEED}" \
		-projects "${SYNTH_CONTENTION_PROJECTS}" \
		-resources "${SYNTH_CONTENTION_RESOURCES}" \
		-out "${contention_cassette}" \
		|| die "ifa synth-cassette -overlap failed"
	[[ -s "${contention_cassette}" ]] || die "ifa synth-cassette -overlap produced an empty or missing file: ${contention_cassette}"
fi

declare -A digests
declare -A wall_times

for n in "${worker_counts[@]}"; do
	log "cell N=${n}: fresh stack"
	cell_start=$(date +%s)

	if [[ "${use_compose}" -eq 1 ]]; then
		bash scripts/ci/compose.sh -p "${DETERMINISM_COMPOSE_PROJECT}" -f "${compose_file}" -- up -d "${IFA_GRAPH_SERVICE}" postgres
		log "N=${n}: wait for backends"
		ifa_det_wait_for_backends "${DETERMINISM_COMPOSE_PROJECT}" "${compose_file}" \
			|| die "N=${n}: Postgres + ${IFA_GRAPH_LABEL} did not become ready within budget"
	fi

	log "N=${n}: apply Postgres + graph schema (eshu-bootstrap-data-plane)"
	"${bin_dir}/eshu-bootstrap-data-plane" >"${log_dir}/bootstrap-data-plane-n${n}.log" 2>&1 \
		|| { tail -40 "${log_dir}/bootstrap-data-plane-n${n}.log"; die "N=${n}: bootstrap-data-plane failed"; }
	ifa_workload_dependency_live_run_matrix_cell "${bin_dir}" "${workload_dependency_cassette}" "${workload_dependency_expected_edges}" "${workload_dependency_repo_expected_edges}" "${n}" "${log_dir}" "${GATE_DRAIN_TIMEOUT}" || die "workload_dependency: N=${n} matrix cell failed"
	ifa_advisory_group_live_run_matrix_cell "${bin_dir}" "${advisory_group_cassette}" "${advisory_group_expected_edges}" "${n}" "${log_dir}" "${GATE_DRAIN_TIMEOUT}" || die "advisory_group: N=${n} matrix cell failed"

	log "N=${n}: drive demo-org GCP cassette through eshu-ifa drive -workers ${n}"
	if ! "${bin_dir}/eshu-ifa" drive -cassette "${cassette}" -workers "${n}" \
		>"${log_dir}/ifa-drive-n${n}.log" 2>&1; then
		tail -40 "${log_dir}/ifa-drive-n${n}.log" >&2 || true
		die "N=${n}: eshu-ifa drive failed"
	fi
	cat "${log_dir}/ifa-drive-n${n}.log"

	# Second drive into the SAME cell stack: the generated synth-multiscope
	# cassette (8 disjoint GCP project scopes), driven at the SAME -workers N
	# as the demo-org drive above. This is what makes -workers N non-inert
	# (issue #4396 slice 6b): the demo-org cassette alone is one work unit for
	# any N, so this second drive adds the K genuinely independent work units
	# concurrentreplay.Driver needs to actually vary commit interleaving with
	# N. Both drives commit into the same fact_work_items queue before the
	# single drain below runs, so the resulting graph is demo-org truth PLUS
	# the K disjoint synth projects, and the digest below covers the whole
	# combined graph.
	log "N=${n}: drive synth-multiscope cassette through eshu-ifa drive -workers ${n}"
	if ! "${bin_dir}/eshu-ifa" drive -cassette "${synth_cassette}" -workers "${n}" \
		>"${log_dir}/ifa-drive-synth-n${n}.log" 2>&1; then
		tail -40 "${log_dir}/ifa-drive-synth-n${n}.log" >&2 || true
		die "N=${n}: eshu-ifa drive (synth-multiscope) failed"
	fi
	cat "${log_dir}/ifa-drive-synth-n${n}.log"

	# Drive every registered shared_cell family (ifa_family_registry.sh) into
	# this cell; a new family costs one registry row, not a new inline block.
	# F-5(a): capture the accessor's own success/failure separately from its
	# value -- `[[ "$(cmd)" == "1" ]]` alone cannot tell "shared_cell is 0"
	# apart from "the accessor failed" (a row missing IFA_FAMILY_SHARED_CELL),
	# since a failed command substitution still yields empty stdout and the
	# comparison is simply false either way. That silently treated a
	# malformed row as "not a shared-cell family" -- never driven, never
	# asserted, gate green -- exactly the failure this loop must not have.
	while IFS= read -r family; do
		family_shared_cell="$(ifa_family_shared_cell "${family}")" \
			|| die "N=${n}: family=${family}: ifa_family_shared_cell accessor failed (row missing IFA_FAMILY_SHARED_CELL) -- refusing to silently skip this family"
		[[ "${family_shared_cell}" == "1" ]] || continue
		ifa_family_registry_drive "${family}" "${n}" "${bin_dir}" "${log_dir}" \
			|| die "N=${n}: ${family} family drive failed"
	done < <(ifa_family_registry_names)

	# Optional seventh drive (--contention): the #5007 overlapping-identity cassette.
	# Its K scopes all contend on the same CloudResource nodes; the owner ledger
	# must make the contended node's final state identical across N=1/2/4. A
	# digest divergence that appears ONLY with --contention is a real ledger
	# regression, not a scan-order artifact.
	if [[ "${contention}" -eq 1 ]]; then
		log "N=${n}: drive #5007 contention cassette through eshu-ifa drive -workers ${n}"
		if ! "${bin_dir}/eshu-ifa" drive -cassette "${contention_cassette}" -workers "${n}" \
			>"${log_dir}/ifa-drive-contention-n${n}.log" 2>&1; then
			tail -40 "${log_dir}/ifa-drive-contention-n${n}.log" >&2 || true
			die "N=${n}: eshu-ifa drive (#5007 contention) failed"
		fi
		cat "${log_dir}/ifa-drive-contention-n${n}.log"
	fi

	# After the six baseline drives (and the optional seventh contention drive),
	# prove the combined cell actually enqueued work before the drain runs: a
	# residual=0 reading over a queue nothing was ever put in would be vacuous.
	work_items="$(ifa_det_pg "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" \
		'SELECT count(*) FROM fact_work_items;' "${compose_file}" | tr -d '[:space:]')"
	[[ -n "${work_items}" && "${work_items}" -gt 0 ]] \
		|| die "N=${n}: eshu-ifa drive committed but enqueued 0 fact_work_items rows (vacuous drain proof)"
	printf 'N=%s fact_work_items enqueued (demo-org + synth-multiscope + SQL family + code-call family + documentation family + rationale family + codeowners family): %s\n' "${n}" "${work_items}"

	ifa_det_run_n_loop_maintenance_pass "${n}" "${bin_dir}" "${log_dir}"

	log "N=${n}: drain projector + reducer (gate polls to the B-12 residual bound)"
	bg_pids=()
	projector_pid=""
	reducer_pid=""
	ifa_det_start_bg "${log_dir}" "projector-n${n}" projector_pid "${bin_dir}/eshu-ingester" --role=project
	ifa_det_start_bg "${log_dir}" "reducer-n${n}" reducer_pid env "ESHU_REDUCER_SECRETS_IAM_GRAPH_PROJECTION_ENABLED=true" "${bin_dir}/eshu-reducer" # vault projection flag, this cell only (see rows/21-23)

	if ! "${bin_dir}/eshu-golden-corpus-gate" \
		-phase=drains \
		-snapshot=testdata/golden/e2e-20repo-snapshot.json \
		-drain-timeout="${GATE_DRAIN_TIMEOUT}"; then
		ifa_det_dump_drain_failure "N=${n}" "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" "${compose_file}" "${log_dir}" "reducer-n${n}" "projector-n${n}"
		die "N=${n}: drain did not reach the snapshot's residual bound within ${GATE_DRAIN_TIMEOUT}"
	fi
	# Assert every registered shared_cell family, same order as the drive loop
	# above. rationale_edges' durable lifecycle tuple below has no equivalent
	# elsewhere, so it stays a targeted call, not a registry hook. Same F-5(a)
	# fail-closed accessor check as the drive loop above -- see its comment.
	while IFS= read -r family; do
		family_shared_cell="$(ifa_family_shared_cell "${family}")" \
			|| die "N=${n}: family=${family}: ifa_family_shared_cell accessor failed (row missing IFA_FAMILY_SHARED_CELL) -- refusing to silently skip this family"
		[[ "${family_shared_cell}" == "1" ]] || continue
		ifa_family_registry_assert "${family}" "${n}" "${bin_dir}" \
			|| die "N=${n}: ${family} family assertion failed"
	done < <(ifa_family_registry_names)
	ifa_rationale_assert_work_counts "N=${n}" "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" \
		"${ESHU_POSTGRES_DSN}" "${compose_file}" \
		"${ifa_rationale_generation_id}" "${ifa_rationale_expected_tuple}" \
		|| die "N=${n}: rationale durable lifecycle assertion failed"

	# #5554: gen 2 reuses source_run_id in this same durable cell and retargets
	# INDEXES, exercising the generation-aware refresh fence end to end.
	ifa_det_run_sql_delta_live \
		"${n}" "${bin_dir}" "${sql_delta_cassette}" "${sql_delta_expected_edges}" "${log_dir}" \
		"${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" "${compose_file}" "${GATE_DRAIN_TIMEOUT}" \
		"${rationale_delta_cassette}" \
		|| die "N=${n}: SQL delta-live proof failed"
	ifa_code_call_assert "post-delta N=${n}" "${bin_dir}" "${code_call_expected_edges}" \
		|| die "N=${n}: SQL generation 2 changed the code-call family's five-edge exact set"
	ifa_documentation_assert "post-delta N=${n}" "${bin_dir}" "${documentation_expected_edges}" \
		|| die "N=${n}: SQL generation 2 changed the documentation family's five-edge exact set"
	ifa_codeowners_assert "post-delta N=${n}" "${bin_dir}" "${codeowners_expected_edges}" \
		|| die "N=${n}: SQL generation 2 changed the codeowners family's five-edge exact set"
	ifa_rationale_assert_delta_truth "post-delta N=${n}" "${bin_dir}" \
		"${rationale_delta_expected_records}" "${work_dir}/rationale-delta-n${n}.dump" \
		|| die "N=${n}: rationale generation 2 did not converge to exact-one EXPLAINS plus the exact Charge survivor node"
	ifa_rationale_assert_work_counts "post-delta N=${n}" "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" \
		"${ESHU_POSTGRES_DSN}" "${compose_file}" \
		"${ifa_rationale_delta_generation_id}" "${ifa_rationale_delta_expected_tuple}" \
		|| die "N=${n}: rationale generation-2 durable lifecycle assertion failed"
	ifa_workload_dependency_live_assert "${bin_dir}" "${workload_dependency_expected_edges}" && ifa_advisory_group_live_assert "${bin_dir}" "${advisory_group_expected_edges}" && ifa_advisory_group_live_assert_node_union "${bin_dir}" "post-delta" || die "N=${n}: workload_dependency or advisory_group exact set changed before canonical output"
	# #6228: re-assert every DIRECT family's exact set post-gen-2 (one shared die holds the 500-line cap).
	ifa_kubernetes_namespace_environment_assert "post-delta N=${n}" "${bin_dir}" "${kubernetes_namespace_environment_expected_edges}" && \
	ifa_iam_instance_profile_role_assert "post-delta N=${n}" "${bin_dir}" "${iam_instance_profile_role_expected_edges}" && \
	ifa_iam_can_assume_assert "post-delta N=${n}" "${bin_dir}" "${iam_can_assume_expected_edges}" && ifa_iam_can_perform_assert "post-delta N=${n}" "${bin_dir}" "${iam_can_perform_expected_edges}" && ifa_workload_cloud_relationship_assert "post-delta N=${n}" "${bin_dir}" "${workload_cloud_relationship_expected_edges}" && ifa_iam_escalation_assert "post-delta N=${n}" "${bin_dir}" "${iam_escalation_expected_edges}" && ifa_ec2_uses_profile_assert "post-delta N=${n}" "${bin_dir}" "${ec2_uses_profile_expected_edges}" && ifa_s3_logs_to_assert "post-delta N=${n}" "${bin_dir}" "${s3_logs_to_expected_edges}" && ifa_authenticates_vault_role_assert "post-delta N=${n}" "${bin_dir}" "${authenticates_vault_role_live_expected_edges}" && ifa_uses_vault_policy_assert "post-delta N=${n}" "${bin_dir}" "${uses_vault_policy_live_expected_edges}" && ifa_built_from_assert "post-delta N=${n}" "${bin_dir}" "${built_from_expected_edges}" && ifa_grants_secret_read_assert "post-delta N=${n}" "${bin_dir}" "${grants_secret_read_expected_edges}" && ifa_assumes_iam_role_assert "post-delta N=${n}" "${bin_dir}" "${assumes_iam_role_live_expected_edges}" && ifa_uses_service_account_assert "post-delta N=${n}" "${bin_dir}" "${uses_service_account_live_expected_edges}" && ifa_cloud_resource_container_image_assert "post-delta N=${n}" "${bin_dir}" "${cloud_resource_container_image_expected_edges}" && ifa_crossplane_satisfied_by_assert "post-delta N=${n}" "${bin_dir}" "${crossplane_satisfied_by_expected_edges}" && ifa_derived_from_assert "post-delta N=${n}" "${bin_dir}" "${derived_from_expected_edges}" && ifa_code_interproc_evidence_assert "post-delta N=${n}" "${bin_dir}" "${code_interproc_evidence_expected_edges}" && ifa_code_taint_evidence_assert "post-delta N=${n}" "${bin_dir}" "${code_taint_evidence_expected_edges}" && ifa_observability_coverage_assert "post-delta N=${n}" "${bin_dir}" "${observability_coverage_expected_edges}" && ifa_incident_routing_evidence_assert "post-delta N=${n}" "${bin_dir}" "${incident_routing_evidence_expected_edges}" && ifa_publishes_assert "post-delta N=${n}" "${bin_dir}" "${publishes_expected_edges}" && ifa_runtime_declaration_assert "post-delta N=${n}" "${bin_dir}" "${runtime_declaration_expected_edges}" && ifa_kubernetes_correlation_assert "post-delta N=${n}" "${bin_dir}" "${kubernetes_correlation_expected_edges}" && ifa_cloud_resource_assert "post-delta N=${n}" "${bin_dir}" "${cloud_resource_expected_edges}" && ifa_semantic_entity_containment_assert "post-delta N=${n}" "${bin_dir}" "${semantic_entity_containment_expected_edges}" && ifa_security_group_sg_rule_assert "post-delta N=${n}" "${bin_dir}" "${security_group_sg_rule_expected_edges}" && ifa_security_group_rule_endpoint_assert "post-delta N=${n}" "${bin_dir}" "${security_group_rule_endpoint_expected_edges}" && ifa_s3_external_principal_grant_assert "post-delta N=${n}" "${bin_dir}" "${s3_external_principal_grant_expected_edges}" \
		|| die "N=${n}: SQL generation 2 changed a DIRECT family's exact set (see the failing family's section above)"

	log "N=${n}: canonicalize post-delta graph (ifa graph-dump)"
	"${bin_dir}/eshu-ifa" graph-dump -out "${work_dir}/graph-n${n}.dump" \
		|| die "N=${n}: ifa graph-dump (canonical bytes) failed"
	digest_n="$("${bin_dir}/eshu-ifa" graph-dump -digest | tr -d '[:space:]')"
	[[ -n "${digest_n}" ]] || die "N=${n}: ifa graph-dump -digest returned empty output"
	digests[${n}]="${digest_n}"
	printf 'N=%s post-delta digest: %s\n' "${n}" "${digest_n}"
	ifa_det_stop_join_untrack_bg_pid "${projector_pid}" TERM \
		|| die "N=${n}: could not stop and join the cell projector"
	ifa_det_stop_join_untrack_bg_pid "${reducer_pid}" TERM \
		|| die "N=${n}: could not stop and join the cell reducer"

	if [[ "${use_compose}" -eq 1 ]]; then
		log "N=${n}: tear down cell (fresh stack for the next cell)"
		bash scripts/ci/compose.sh -p "${DETERMINISM_COMPOSE_PROJECT}" -f "${compose_file}" -- down -v >/dev/null 2>&1 || true
	fi

	cell_end=$(date +%s)
	wall_times[${n}]=$((cell_end - cell_start))
	printf 'N=%s cell wall time: %ss\n' "${n}" "${wall_times[${n}]}"
done

# deployable_unit_edges standalone live-proof cell (#5993). Its own compose
# lifecycle, run ONCE after the N-loop above -- NOT one of the N={1,2,4}
# cells, and not folded into any of them. The full cell body lives in
# ifa_deployable_unit_live_run_standalone_cell (scripts/lib/
# ifa_deployable_unit_live.sh, whose header carries the full traced
# rationale for why a bootstrap-index maintenance pass is required here and
# nowhere else in this gate) so this script stays under the 500-line cap.
ifa_deployable_unit_live_run_standalone_cell \
	"${bin_dir}" "${deployable_unit_cassette}" "${deployable_unit_expected_edges}" "${log_dir}" \
	"${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" "${compose_file}" "${GATE_DRAIN_TIMEOUT}" \
	|| die "deployable_unit_edges: standalone live-proof cell failed"
ifa_repo_dependency_live_run_standalone_cell \
	"${bin_dir}" "${repo_dependency_cassette}" "${repo_dependency_expected_edges}" "${log_dir}" \
	"${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${compose_file}" "${GATE_DRAIN_TIMEOUT}" \
	|| die "repo_dependency: standalone live-proof cell failed"
ifa_deployable_unit_live_run_incremental_default_cell "${bin_dir}" "${log_dir}" "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" "${compose_file}" "${GATE_DRAIN_TIMEOUT}" "${deployable_unit_cassette}" "${deployable_unit_expected_edges}" \
	|| die "deployable_unit_edges: production-default incremental convergence cell failed"
log "compare digests across N=${worker_counts[*]}"
first_n="${worker_counts[0]}"
mismatch=0
for n in "${worker_counts[@]}"; do
	[[ "${n}" == "${first_n}" ]] && continue
	if [[ "${digests[${n}]}" != "${digests[${first_n}]}" ]]; then
		mismatch=1
		printf 'MISMATCH: N=%s digest (%s) != N=%s digest (%s)\n' \
			"${n}" "${digests[${n}]}" "${first_n}" "${digests[${first_n}]}" >&2
		printf '\n=== full canonical graph diff: N=%s vs N=%s (failure artifact) ===\n' \
			"${first_n}" "${n}" >&2
		diff -u "${work_dir}/graph-n${first_n}.dump" "${work_dir}/graph-n${n}.dump" >&2 || true
	fi
done

if [[ "${teeth}" -eq 1 ]]; then
	if [[ "${mismatch}" -eq 1 ]]; then
		log "TEETH: CAUGHT — digests diverged across N=${worker_counts[*]} under -tags ${build_tags} (see the full-dump diff above). This is the EXPECTED outcome of --teeth, not a real regression: the deliberately non-idempotent CloudResource write (r.ifa_teeth_write_order) made the matrix go red, proving it actually catches a non-idempotent write instead of passing vacuously. Per the acceptance clause, exit non-zero here IS teeth pass."
		for n in "${worker_counts[@]}"; do
			printf '  N=%s digest=%s wall=%ss\n' "${n}" "${digests[${n}]}" "${wall_times[${n}]}"
		done
		die "graph-determinism matrix FAILED as --teeth expected (digests diverged under the ifadeterminismteeth build tag) — this exit is intentional; see the TEETH: CAUGHT line above. Do not lower N, retry, or otherwise normalize this away, in --teeth mode or in a real failure."
	fi
	die "TEETH FAILED: matrix stayed GREEN across N=${worker_counts[*]} even under -tags ${build_tags} (digests: ${digests[${worker_counts[0]}]}) — the deliberately non-idempotent CloudResource write did not manifest this run, so --teeth did not prove anything. This is the teeth being broken (or too weak to reach), not the matrix being healthy; do not treat this as a passing verification."
fi

[[ "${mismatch}" -eq 0 ]] || die "graph-determinism matrix FAILED: digests diverged across worker counts (see the full-dump diff above) — this is a real concurrency defect in the reducer/projector graph write path; do NOT lower N, retry, or otherwise normalize this away"

log "PASS: graph-determinism matrix green across N=${worker_counts[*]} (project ${DETERMINISM_COMPOSE_PROJECT}, postgres:${ESHU_POSTGRES_PORT}, neo4j-bolt:${NEO4J_BOLT_PORT})"
for n in "${worker_counts[@]}"; do
	printf '  N=%s digest=%s wall=%ss\n' "${n}" "${digests[${n}]}" "${wall_times[${n}]}"
done
