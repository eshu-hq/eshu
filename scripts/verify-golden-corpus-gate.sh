#!/usr/bin/env bash
# B-7 golden end-to-end corpus gate (#3800). The ONE command that runs the full
# pipeline (sync -> discover -> parse -> collect -> reduce -> query) over a
# minimal repo corpus with the B-10 cassette collectors, drains every queue, and
# diffs the result against the B-12 golden snapshot via golden-corpus-gate.
#
# Mirrors the e2e-tests.yml substrate: Docker Compose brings up Postgres and the
# graph backend, host binaries drive the pipeline. The reducer and projector
# have no finite drain mode, so they run as background processes that the gate's
# drain phase polls to terminal, then this script stops them.
#
# Usage:
#   scripts/verify-golden-corpus-gate.sh [--no-compose] [--keep]
#     --no-compose  assume Postgres + graph are already running (CI brings them
#                   up in a separate step); skip compose up/down here.
#     --keep        leave services running and the work dir in place on exit
#                   (for debugging a failed run).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${repo_root}"; export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 # #8673: keep fixture git out of host daemon Trace2 tracking (cf. test-verify-moved-file-refs.sh).

# B-11 (#3804) per-phase timing/baseline helper (defines emit_phase_timings_and_flags).
# shellcheck source=scripts/lib/golden-corpus-phase-timings.sh
. "${repo_root}/scripts/lib/golden-corpus-phase-timings.sh"
# shellcheck source=scripts/lib/golden-corpus-dead-code-fixtures.sh
. "${repo_root}/scripts/lib/golden-corpus-dead-code-fixtures.sh"
# shellcheck source=scripts/lib/golden-corpus-dead-letter-fixture.sh
. "${repo_root}/scripts/lib/golden-corpus-dead-letter-fixture.sh"
# shellcheck source=scripts/lib/golden-corpus-documentation-fixture.sh
. "${repo_root}/scripts/lib/golden-corpus-documentation-fixture.sh"
# host_tcp_port_open: HOST-side TCP readiness probe (#5813) — see the lib's
# header for why the "wait for backends" loop below needs this in addition
# to the in-container pg_isready check.
# shellcheck source=scripts/lib/golden-corpus-readiness.sh
. "${repo_root}/scripts/lib/golden-corpus-readiness.sh"
# shellcheck source=scripts/lib/golden-corpus-vulnerability-suppression.sh
. "${repo_root}/scripts/lib/golden-corpus-vulnerability-suppression.sh"
# shellcheck source=scripts/lib/golden-corpus-suppression-window-leg.sh
. "${repo_root}/scripts/lib/golden-corpus-suppression-window-leg.sh"
# issue #5594: resolves the non-deterministic backend-local fixture scope_id
# and stages a sentinel-substituted runtime cassette copy (defines
# stage_local_backend_cassette; see the lib's header for the full rationale).
# shellcheck source=scripts/lib/golden-corpus-local-backend.sh
. "${repo_root}/scripts/lib/golden-corpus-local-backend.sh"
# shellcheck source=scripts/lib/golden-corpus-container-image-demotion.sh
. "${repo_root}/scripts/lib/golden-corpus-container-image-demotion.sh"
# shellcheck source=scripts/lib/golden-corpus-service-changed-since.sh
. "${repo_root}/scripts/lib/golden-corpus-service-changed-since.sh"
# shellcheck source=scripts/lib/golden-corpus-changed-since.sh
. "${repo_root}/scripts/lib/golden-corpus-changed-since.sh"
# shellcheck source=scripts/lib/golden-corpus-metrics-source.sh
. "${repo_root}/scripts/lib/golden-corpus-metrics-source.sh"
# shellcheck source=scripts/lib/golden-corpus-relationship-evidence.sh
. "${repo_root}/scripts/lib/golden-corpus-relationship-evidence.sh"
# shellcheck source=scripts/lib/golden-corpus-aggregate-counts.sh
. "${repo_root}/scripts/lib/golden-corpus-aggregate-counts.sh"
# shellcheck source=scripts/lib/golden-corpus-ask-source.sh
. "${repo_root}/scripts/lib/golden-corpus-ask-source.sh"
# shellcheck source=scripts/lib/golden-corpus-vulnerability-readiness-fixture.sh
. "${repo_root}/scripts/lib/golden-corpus-vulnerability-readiness-fixture.sh"
# shellcheck source=scripts/lib/golden-corpus-delta-reader.sh
. "${repo_root}/scripts/lib/golden-corpus-delta-reader.sh" # #10022 delta-reader leg

# ----------------------------------------------------------------------------
# Configuration (override via environment).
#
# #5813: NEO4J_HTTP_PORT/NEO4J_BOLT_PORT/ESHU_POSTGRES_PORT/GATE_API_PORT/
# GATE_MCP_PORT below isolate this run from the DEFAULT ports, but they are a
# SHARED CONVENTION, not per-run isolation — the compose PROJECT name (derived
# from this directory) isolates containers and volumes, but Docker still binds
# these to fixed HOST ports. Two concurrent runs on one machine that both set
# the same override values collide. The benign failure is
# `Bind for 0.0.0.0:<port> failed: port is already allocated` at `docker
# compose up`. The DANGEROUS failure is silent: if a foreign, unrelated
# stack already owns ESHU_POSTGRES_PORT, this run's HOST binaries
# (bootstrap-index, collectors, reducer/projector) happily connect over TCP
# to THAT stack's Postgres and read/write its data — producing dead-lettered
# work items and query-phase assertion failures that look exactly like a
# flake. Concurrent runs MUST pick a genuinely private port set and verify
# each port is free before starting.
# ----------------------------------------------------------------------------
: "${ESHU_GRAPH_BACKEND:=neo4j}" # Neo4j is the supported backend (#7331); nornicdb is explicit opt-in, watch-only below the #11535 1.5 floor (#11645).
: "${ESHU_POSTGRES_PORT:=15432}"
: "${NEO4J_BOLT_PORT:=7687}"
: "${NEO4J_HTTP_PORT:=7474}"
: "${ESHU_NEO4J_PASSWORD:=change-me}"
: "${ESHU_POSTGRES_PASSWORD:=change-me}"
: "${GATE_API_PORT:=18080}"   # off the default 8080 so a sibling stack does not collide
: "${GATE_MCP_PORT:=18091}" "${GATE_MCP_RESULT_SHAPE:=}" # B-7(c) MCP port; shape dual|structured, empty = server default (#8800)
: "${GATE_PROMETHEUS_SOURCE_PORT:=19090}" # credential-free Prometheus-compatible range source
: "${GATE_ASK_PROVIDER_PORT:=19191}" # credential-free OpenAI-compatible Ask provider
: "${GATE_API_KEY:=golden-corpus-gate-local-key}"
: "${GATE_COMPOSE_PROJECT:=eshu-golden-corpus-$$}"
: "${ESHU_QUERY_PROFILE:=local_full_stack}"
: "${GATE_DRAIN_TIMEOUT:=10m}"
: "${GATE_BUDGET_SECONDS:=900}"   # baseline wall-time budget; ceiling is 2x.
: "${GATE_BUDGET_MULTIPLIER:=2}"
# GATE_COLLECTOR_SETTLE_SECONDS is a DEADLINE, not a sleep duration: the collect
# phase polls landed-source count every GATE_COLLECTOR_SETTLE_POLL_SECONDS and
# returns the moment the threshold is met, so a quiet machine finishes in a few
# seconds. The deadline only bounds how long a genuinely slow or contended
# machine gets before the gate fails loudly. Default is generous headroom over
# the highest value agents have historically needed to bump it to under real
# machine load (75s, see (#5426)
# and (#5428)) — raising
# it further only helps the genuinely-slow case, since the fast case never
# waits that long anyway.
: "${GATE_COLLECTOR_SETTLE_SECONDS:=90}"
: "${GATE_COLLECTOR_SETTLE_POLL_SECONDS:=2}"

# Deploy lanes moved to eshu-deploy (#8871): Compose files come from the checkout (extraction pin in the gate workflow). Neo4j is the default (#7362 blocking leg); nornicdb is explicit opt-in only.
compose_file="${ESHU_DEPLOY_CHECKOUT:?set ESHU_DEPLOY_CHECKOUT to an eshu-deploy checkout}/compose/docker-compose.neo4j.yml"
graph_service="neo4j"
database="neo4j"
if [[ "${ESHU_GRAPH_BACKEND}" == "nornicdb" ]]; then
	compose_file="${ESHU_DEPLOY_CHECKOUT}/compose/docker-compose.yaml"
	graph_service="nornicdb"
	database="nornic"
fi
compose_args=(-p "${GATE_COMPOSE_PROJECT}" -f "${compose_file}")

# shellcheck source=scripts/lib/golden-corpus-fixtures.sh
source "${repo_root}/scripts/lib/golden-corpus-fixtures.sh"
# The credentialed collectors and their B-10 cassette directories. Do not restate
# a count here: the settle poll waits for the pairs these cassettes launch, and a
# hand-maintained number drifted to half the real value before it was noticed.
collector_specs=(
	"collector-component-extension:cicdrun"
)
# name:command:cassette-directory aliases let a generic cassette-capable binary
# replay a source that has no dedicated command without reusing its process log.
# Vehicle is collector-component-extension (cicd-run/pagerduty/grafana/mimir removed).
cassette_replay_alias_specs=(
	"semantic-extraction-cassette:collector-component-extension:semanticextraction"
	"grafana-cassette-replay:collector-component-extension:grafana"
	"prometheus-mimir-cassette-replay:collector-component-extension:prometheusmimir"
	"pagerduty-cassette-replay:collector-component-extension:pagerduty"
	"oci-registry-cassette-replay:collector-component-extension:ociregistry"
	"package-registry-cassette-replay:collector-component-extension:packageregistry"
	"security-alerts-cassette-replay:collector-component-extension:securityalerts"
	"jira-cassette-replay:collector-component-extension:jira"
	"tempo-cassette-replay:collector-component-extension:tempo"
	"aws-cassette-replay:collector-component-extension:awscloud"
	"terraform-state-cassette-replay:collector-component-extension:terraformstate"
	"vault-cassette-replay:collector-component-extension:vaultlive"
	"azure-cassette-replay:collector-component-extension:azurecloud"
	"gcp-cassette-replay:collector-component-extension:gcpcloud"
	"kubernetes-live-cassette-replay:collector-component-extension:kuberneteslive"
	"vulnerability-intelligence-cassette-replay:collector-component-extension:vulnerabilityintelligence"
	"sbom-attestation-cassette-replay:collector-component-extension:sbomattestation"
)
cassette_recording="supply-chain-demo.json"

use_compose=1
keep=0
for arg in "$@"; do
	case "${arg}" in
		--no-compose) use_compose=0 ;;
		--keep) keep=1 ;;
		-h|--help) sed -n '2,20p' "${BASH_SOURCE[0]}"; exit 0 ;;
		*) echo "verify-golden-corpus-gate: unknown argument: ${arg}" >&2; exit 2 ;;
	esac
done

bg_pids=()

log() { printf '\n=== %s ===\n' "$*"; }
die() { printf 'verify-golden-corpus-gate: %s\n' "$*" >&2; exit 1; }
# shellcheck source=scripts/lib/golden-corpus-gate-integrity.sh
. "${repo_root}/scripts/lib/golden-corpus-gate-integrity.sh"; golden_corpus_require_gate_tools die "${use_compose}"
. "${repo_root}/scripts/lib/live-gate-lock.sh"
acquire_live_gate_lock

. "${repo_root}/scripts/lib/golden-corpus-ci-compose.sh"; golden_corpus_preflight_ci_overlay
# After the mutex, so a refused run leaves no temp dir. The EXIT trap stays
# further down on purpose: cleanup runs `docker compose down -v`, and arming it
# before the lock is held would let a blocked run kill the live holder's stack.
work_dir="$(mktemp -d -t golden-corpus-gate.XXXXXX)"
bin_dir="${work_dir}/bin"
corpus_dir="${work_dir}/corpus"
home_dir="${work_dir}/home"
log_dir="${work_dir}/logs"
mkdir -p "${bin_dir}" "${corpus_dir}" "${home_dir}" "${log_dir}"

# Extracted to scripts/lib/golden-corpus-cleanup.sh (defines cleanup()) to keep
# this orchestrator under the 500-line cap.
# shellcheck source=scripts/lib/golden-corpus-cleanup.sh
. "${repo_root}/scripts/lib/golden-corpus-cleanup.sh"
trap cleanup EXIT

# ----------------------------------------------------------------------------
# Shared runtime environment for every host binary.
# ----------------------------------------------------------------------------
export ESHU_GRAPH_BACKEND
export NEO4J_URI="bolt://localhost:${NEO4J_BOLT_PORT}"
export NEO4J_USERNAME="neo4j"
export NEO4J_PASSWORD="${ESHU_NEO4J_PASSWORD}"
export NEO4J_DATABASE="${database}"
export ESHU_NEO4J_DATABASE="${database}"
export DEFAULT_DATABASE="${database}"
export ESHU_POSTGRES_DSN="postgresql://eshu:${ESHU_POSTGRES_PASSWORD}@localhost:${ESHU_POSTGRES_PORT}/eshu"
export ESHU_CONTENT_STORE_DSN="${ESHU_POSTGRES_DSN}"
export ESHU_HOME="${home_dir}"
export ESHU_REPOS_DIR="${ESHU_REPOS_DIR:-${work_dir}/repos}"
export ESHU_REPO_SOURCE_MODE="filesystem"
export ESHU_FILESYSTEM_DIRECT="false"
export ESHU_FILESYSTEM_ROOT="${corpus_dir}"
export ESHU_GIT_AUTH_METHOD="none"
# Filesystem repos have no real git remote; the collector synthesizes one from the
# repo id + this org (repoRemoteURL in git_selection_discovery.go). Pinning it to a
# fictional org makes the corpus repos' remotes deterministic
# (github.com/acme/<repo>) so package-registry source_hint URLs resolve to the
# in-corpus owner repo, producing cross-repo DEPENDS_ON (rc-3).
export ESHU_GITHUB_ORG="acme"
export ESHU_REPOSITORY_RULES_JSON="[]"
export ESHU_QUERY_PROFILE
export ESHU_EMIT_DATAFLOW=true
log "query profile: ${ESHU_QUERY_PROFILE}"
export ESHU_API_KEY="${GATE_API_KEY}"
export ESHU_API_ADDR=":${GATE_API_PORT}"
export ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ=true # #10880 PR-C2: serve the rebuilt canonical winners; post-C2 the read-time dedup over fact_records is empty for findings.
# The SSM host inventory readback fails closed without freshness bounds
# (#9558: the API/MCP handlers 503 when any bound is unset). The corpus
# carries no SSM fixtures, so the gate asserts the empty shape served —
# which needs the bounds configured, not absent. Values mirror the
# coherent test limits (skew within capture age).
export ESHU_SSM_HOST_MAX_CAPTURE_AGE="2h"
export ESHU_SSM_HOST_MAX_CROSS_TYPE_SKEW="30m"
export ESHU_SSM_HOST_MAX_PLATFORM_OBSERVATION_AGE="1h"
# ESHU_AUTH_BOOTSTRAP_MODE defaults to "generated" (#4963), which requires a
# configured data-encryption key to seal the one-time admin credential;
# without it the query-truth shell fails closed at startup and its readyz never returns.
# Fixed, publicly-known, all-zero dev-only placeholder — never a real secret.
export ESHU_AUTH_SECRET_ENC_KEY="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
# Every Lifecycle binary (each collector in collector_specs, projector, reducer) starts an
# operator status server on ESHU_LISTEN_ADDR and a metrics scrape server on
# ESHU_METRICS_ADDR, both defaulting to fixed ports (8080 / 9464). Run
# concurrently they would all collide on those ports and exit on startup, so each
# process gets an ephemeral port. The api's data server is separate
# (ESHU_API_ADDR, set above) and is the one the gate queries. pprof stays off
# because ESHU_PPROF_ADDR is left unset.
export ESHU_LISTEN_ADDR="127.0.0.1:0"
export ESHU_METRICS_ADDR="127.0.0.1:0"
unset ESHU_PPROF_ADDR || true
mkdir -p "${ESHU_REPOS_DIR}"

# Extracted to scripts/lib/golden-corpus-host-helpers.sh (defines build_bin,
# start_bg, pg) to keep this orchestrator under the 500-line cap.
# shellcheck source=scripts/lib/golden-corpus-host-helpers.sh
. "${repo_root}/scripts/lib/golden-corpus-host-helpers.sh"
# #11513 backend-split query shell (build_query_shell/start_query_shell).
# shellcheck source=scripts/lib/golden-corpus-query-shell.sh
. "${repo_root}/scripts/lib/golden-corpus-query-shell.sh"

# ----------------------------------------------------------------------------
log "stage minimal corpus (${#corpus_fixtures[@]} repos)"
# Extracted to scripts/lib/golden-corpus-stage.sh (defines
# stage_minimal_corpus) to keep this orchestrator under the 500-line cap.
# shellcheck source=scripts/lib/golden-corpus-stage.sh
. "${repo_root}/scripts/lib/golden-corpus-stage.sh"
stage_minimal_corpus
golden_corpus_assert_pinned_fixtures "${corpus_dir}" die

log "build host binaries"
build_bin bootstrap-index
build_bin projector
build_bin reducer
build_query_shell
build_bin mcp-server
build_bin golden-corpus-gate; build_bin ifa # ifa: #10880 PR-C2 winners resweep (impact-digest -resweep) before query truth
build_bin eshu; build_bin collector-git # collector-git: #10022 delta-reader leg
build_bin mock-prometheus-mimir
build_bin mock-openai-compatible
for spec in "${collector_specs[@]}"; do build_bin "${spec%%:*}"; done

start_golden_corpus_backends

pipeline_start="$(date +%s)"
phase_bootstrap_start="${pipeline_start}"

log "bootstrap-index over minimal corpus (schema + filesystem facts + projection)"
"${bin_dir}/eshu-bootstrap-index" >"${log_dir}/bootstrap-index.log" 2>&1 \
	|| { tail -40 "${log_dir}/bootstrap-index.log"; die "bootstrap-index failed"; }
phase_bootstrap_end="$(date +%s)"

run_container_image_identity_demotion_proof
run_container_image_identity_cloud_reopen_ordering_proof
phase_collect_start="$(date +%s)"

log "resolve local-backend fixture scope_id (issue #5594)"
stage_local_backend_cassette

log "replay B-10 cassette collectors (credential-free)"
# shellcheck source=scripts/lib/golden-corpus-cassette-replay.sh
. "${repo_root}/scripts/lib/golden-corpus-cassette-replay.sh"
golden_corpus_start_cassette_replays
printf 'launched %d collectors; polling for full cassette replay (%d launched scope generations, interval %ss, deadline %ss)\n' \
	"${#collector_pids[@]}" "${#GATE_EXPECTED_SCOPE_PAIRS[@]}" "${GATE_COLLECTOR_SETTLE_POLL_SECONDS}" "${GATE_COLLECTOR_SETTLE_SECONDS}"

# Prove the cassette facts actually landed: every (scope_id, generation_id)
# pair the replay launched must be committed before the collectors are killed.
# A count threshold was satisfiable with a collector still mid-commit, because
# the population also carries bootstrap-seeded scopes (#6965), and the kill
# then rolled that commit back, silently. wait_for_collector_settle (extracted
# to scripts/lib/golden-corpus-collector-settle.sh to keep this orchestrator
# under the 500-line cap and independently testable) polls for the launched
# set instead of sleeping a fixed duration; see the lib's header.
# shellcheck source=scripts/lib/golden-corpus-collector-settle.sh
. "${repo_root}/scripts/lib/golden-corpus-collector-settle.sh"
wait_for_collector_settle
phase_collect_end="$(date +%s)"
phase_first_drain_start="${phase_collect_end}"

log "drain projector + reducer — first pass (background; gate polls to terminal)"
start_bg projector projector_pid "${bin_dir}/eshu-projector"
start_bg reducer reducer_pid "${bin_dir}/eshu-reducer"

# First drain: let the reducer reach terminal. This produces the cross-scope
# package-registry ownership facts (reducer_package_ownership_correlation) from
# the cassette source hints, and runs the code_import_repo_edge projection once —
# which resolves no owner yet (the ownership fact is produced in the same drain)
# and so succeeds as a retraction. We do not assert here; this is the shard-drain
# whose completion the deferred maintenance below keys off.
if ! "${bin_dir}/eshu-golden-corpus-gate" \
	-phase=drains \
	-snapshot=testdata/golden/e2e-20repo-snapshot.json \
	-require-populated-domains="repo_dependency" \
	-drain-timeout="${GATE_DRAIN_TIMEOUT}"; then
	tail -30 "${log_dir}/reducer.log" || true
	tail -30 "${log_dir}/projector.log" || true
	die "first drain pass failed"
fi
kill "${projector_pid}" "${reducer_pid}" >/dev/null 2>&1 || true
# issue #5594: start the cumulative reducer-log history this pass, before
# start_bg's truncating redirect overwrites reducer.log on the next drain.
# See scripts/lib/golden-corpus-maintenance-drains.sh's matching append for
# why this file exists (config_state_drift intents for cassette-landed
# scopes are not enqueueable until bootstrap-index's Phase 3.5 re-runs
# during the maintenance loop below, but capturing this pass too costs
# nothing and removes a "was it actually this early" question later).
cat "${log_dir}/reducer.log" >"${log_dir}/reducer-config-state-drift-history.log" 2>/dev/null || true
golden_service_changed_since_capture_prior
golden_changed_since_capture_prior
golden_service_changed_since_mutate_owner
golden_changed_since_mutate_fixture
phase_first_drain_end="$(date +%s)"
golden_delta_reader_collect_full; phase_maintenance_start="$(date +%s)" # fixture staging (#10022) is not maintenance work

# Deferred maintenance + drain cycles. Extracted to
# scripts/lib/golden-corpus-maintenance-drains.sh (defines
# run_maintenance_drain_cycles, and carries the full rationale for the cycle
# count and for what the loop does and does not prove) to keep this
# orchestrator under the 500-line cap.
# shellcheck source=scripts/lib/golden-corpus-maintenance-drains.sh
. "${repo_root}/scripts/lib/golden-corpus-maintenance-drains.sh"
run_maintenance_drain_cycles
golden_service_changed_since_validate_current
golden_changed_since_validate_current
golden_relationship_evidence_capture_resolved_id

log "local-backend drift diagnostics (issue #5594)"
print_local_backend_drift_diagnostics

pipeline_end="$(date +%s)"
elapsed=$(( pipeline_end - pipeline_start ))
phase_maintenance_end="${pipeline_end}"
phase_graph_query_start="${pipeline_end}"
golden_delta_reader_run_delta_leg # brackets itself out of graph_query (#10022)

log "seed cross-repo dead-code query fixture"
seed_cross_repo_dead_code_fixture

log "capture independent persisted aggregate truth"
golden_aggregate_counts_oracle="${log_dir}/persisted-aggregate-counts.json"
"${bin_dir}/eshu-golden-corpus-gate" -print-persisted-aggregate-counts >"${golden_aggregate_counts_oracle}" ||
	die "persisted aggregate-count oracle failed"
golden_aggregate_counts_capture "${golden_aggregate_counts_oracle}"

# #11513 (refs #11456/#11467/#11514): core-api on Neo4j, eshu-local-api on
# NornicDB; either serves GATE_API_PORT, so the MCP core-base-url is unchanged.
golden_metrics_source_start
golden_ask_source_start
# Resweep (#10880) plus backend-split query shell (#11513).
start_api_with_winners_resweep

log "B-7 suppression producer truth: B-expired -> hidden -> A-expired"
# #5837: this proof runs inside the phase_graph_query window but is assertion
# work, not pipeline startup — and it cannot go faster than the expiry waits
# it schedules for itself (B's 20s window plus the hidden-leg window, #7740).
# Left unbracketed it billed those waits to graph_query, whose effective
# ceiling is 8s (3s baseline + 5s absolute_slack_seconds) -- so any wait fails
# on any host, from source alone, with no pipeline slowdown behind it. The
# ~23s figure quoted around this change is an illustrative local reading, not
# a captured measurement; see #5837 (retired evidence record),
# "Golden-gate phase-timing note". Bracket it so the phase keeps measuring what the
# baseline note says it measures: query-truth shell + eshu-mcp-server startup. Move these
# stamps if the proof moves; do not delete them to "fix" a timing warning.
phase_graph_query_excluded_starts+=("$(date +%s)")
golden_suppression_verify_producer_truth
phase_graph_query_excluded_ends+=("$(date +%s)")

golden_service_runtime_snapshot="${log_dir}/e2e-20repo-service-runtime-snapshot.json"
golden_service_changed_since_compose_snapshot \
	"${golden_suppression_runtime_snapshot}" \
	"${golden_service_runtime_snapshot}"
golden_repository_runtime_snapshot="${log_dir}/e2e-20repo-repository-runtime-snapshot.json"
golden_changed_since_compose_snapshot \
	"${golden_service_runtime_snapshot}" \
	"${golden_repository_runtime_snapshot}"
golden_relationship_runtime_snapshot="${log_dir}/e2e-20repo-relationship-runtime-snapshot.json"
golden_relationship_evidence_compose_snapshot \
	"${golden_repository_runtime_snapshot}" \
	"${golden_relationship_runtime_snapshot}"
golden_query_runtime_snapshot="${log_dir}/e2e-20repo-query-runtime-snapshot.json"
golden_aggregate_counts_compose_snapshot \
	"${golden_relationship_runtime_snapshot}" \
	"${golden_query_runtime_snapshot}"

golden_documentation_run_proof

log "seed post-drain dead-letter + vulnerability-readiness query fixtures"
seed_golden_dead_letter_fixture
seed_golden_vulnerability_readiness_fixture

log "start satellite eshu-mcp (http) for MCP query truth"
ESHU_MCP_TRANSPORT=http ESHU_MCP_QUERY_PROFILE="${ESHU_QUERY_PROFILE:-}" \
	start_bg mcp-server mcp_pid "${bin_dir}/eshu-mcp-server" \
		-addr=":${GATE_MCP_PORT}" -core-base-url="http://localhost:${GATE_API_PORT}"
wait_for_gate_http "eshu-mcp-server /health never returned on port ${GATE_MCP_PORT}" "http://localhost:${GATE_MCP_PORT}/health" "mcp-server"

log "B-7(b) graph truth + B-7(c) query truth + B-7(d) timing"
# Minimal-corpus graph assertions prove projection plus deterministic
# correlations from static fixtures and credential-free cassettes.
# rc-1 uses the deployable-source/deployable-config pair; rc-2 and rc-8 use the
# api-svc Flask/Kubernetes bridge, with php_comprehensive covering Laravel route
# resolution. rc-4 uses matching kuberneteslive/ociregistry digest evidence.
# rc-5/rc-6 and rc-27/rc-28 use terraform_comprehensive Atlantis and GitLab
# fixtures. rc-11..rc-23 cover the already-materialized code, workload,
# deployable, and evidence edge families. rc-9/rc-10 remain reserved until
# their fixture/projection work is complete.
# rc-164/rc-172 require #5827's two independently-owned PUBLISHES assertions
# for the same package_registry source_hint: publication and ownership must
# both survive. rc-165 uses matching cicdrun/ociregistry digests and pins
# exact-digest OCI evidence; scope_id+evidence_source identity keeps it safe
# for another BUILT_FROM writer or scope. rc-173 proves that second writer:
# run 9100's exact GitHub Actions workflow-image decision must independently
# assert the same image/repository pair under workflow-specific evidence.
# rc-167 (DERIVED_FROM) is issue #5460's base-image lineage projection. Unlike
# rc-164/rc-165 it is driven by a STATIC-PARSE fixture rather than a cassette
# join: the container-base-lineage fixture's Dockerfile pins its final stage to
# a digest the ociregistry cassette also observes, and its k8s Deployment runs a
# second observed digest, so the base and the built image resolve as two
# exact_digest decisions anchored to the same repository. It pins
# attribution_basis=repository_single_base so a future, more precise CI/SLSA
# attribution cannot silently satisfy the Dockerfile-only assertion.
# rc-168 (HAS_ARTIFACT) uses #5458's package_artifact fixture and the same
# deferred-edge-group path as rc-24/rc-25.
# -required-correlations="all" (below) single-sources the blocking set from
# the snapshot's own required_correlations ids (#4596): promoting an rc-N to
# blocking is now a one-file edit (add/confirm it in
# testdata/golden/e2e-20repo-snapshot.json) instead of also hand-editing a
# second, duplicated comma-separated id list here. To stage a newly-added rc
# as advisory-only before it is proven, pass an explicit comma-separated
# subset instead of "all".
# B-11 (#3804): the sourced phase-timing helper emits wall-clock evidence and
# sets phase_timings_file plus phase_flags from the epochs captured above.
emit_phase_timings_and_flags

gate_status=0
# demo-answers (#4776): after graph/query truth, execute the five
# specs/demo-first-answers.v1.yaml questions live with their SPECIFIC arguments
# and assert each returns a populated answer. The generic query shapes assert
# each tool/route with example arguments; this phase guards the demo oracle's
# own pinned arguments so a demo answer cannot silently regress to empty.
"${bin_dir}/eshu-golden-corpus-gate" \
	-phase=graph,query,timing,demo-answers,delta-union,delta-readers -delta-reader-stage=delta -delta-reader-ignore-expected-failures="${GATE_DELTA_READER_IGNORE_EXPECTED_FAILURES:-0}" \
	-snapshot="${golden_query_runtime_snapshot}" \
	-demo-manifest=specs/demo-first-answers.v1.yaml \
	-api-base-url="http://localhost:${GATE_API_PORT}" \
	-mcp-base-url="http://localhost:${GATE_MCP_PORT}" -mcp-result-shape="${GATE_MCP_RESULT_SHAPE:-}" \
	-graph-required-only=false \
	-required-node-labels="Repository,Directory,File,Function,AtlantisProject,AtlantisWorkflow,Platform,GitlabPipeline,GitlabJob,CloudAction" \
	-required-correlations="all" \
	-local-backend-scope-id="${local_backend_scope_id}" \
	-budget-seconds="${GATE_BUDGET_SECONDS}" \
	-budget-multiplier="${GATE_BUDGET_MULTIPLIER}" \
	-elapsed-seconds="${elapsed}" \
	${phase_flags[@]+"${phase_flags[@]}"} || gate_status=$?
kill "${api_pid}" >/dev/null 2>&1 || true
kill "${mcp_pid}" >/dev/null 2>&1 || true
kill "${metrics_source_pid}" >/dev/null 2>&1 || true
kill "${ask_provider_pid}" >/dev/null 2>&1 || true

if [[ "${gate_status}" -ne 0 ]]; then
	die "graph/query/timing phase failed (elapsed ${elapsed}s)"
fi

log "PASS: B-7 golden corpus gate green (elapsed ${elapsed}s, budget ceiling $((GATE_BUDGET_SECONDS * GATE_BUDGET_MULTIPLIER))s)"
