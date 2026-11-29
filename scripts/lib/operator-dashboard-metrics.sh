# operator-dashboard-metrics.sh — eshu_dp_* metric name registry for
# scripts/generate-operator-dashboard.sh. Sourced by the generator
# (and its test mirror) so the headline panel list stays in lockstep
# with the X1 telemetry-coverage contract at
# docs/internal/observability/telemetry-coverage.md and the metric
# registrations at go/internal/telemetry/instruments.go. When any
# metric here changes name, update the variable in this file and
# regenerate the dashboard.

# Generation liveness (the alarm row).
ACTIVE_GENERATIONS='eshu_dp_active_generations'
GENERATION_LIVENESS_FAILURES='eshu_dp_generation_liveness_failures_total'
GENERATION_LIVENESS_RECOVERED='eshu_dp_generation_liveness_recovered_total'
GENERATION_LIVENESS_SUPERSEDED='eshu_dp_generation_liveness_superseded_total'

# Queue and worker pool.
QUEUE_DEPTH='eshu_dp_queue_depth'
QUEUE_OLDEST_AGE='eshu_dp_queue_oldest_age_seconds'
WORKER_POOL_ACTIVE='eshu_dp_worker_pool_active'

# Graph and shared-projection state.
SHARED_ACCEPTANCE_ROWS='eshu_dp_shared_acceptance_rows'
GRAPH_ORPHAN_NODES='eshu_dp_graph_orphan_nodes'
CROSS_REPO_FENCED='eshu_dp_cross_repo_activation_fenced_total'

# Flux cross-repo GitRepository url->Repository resolution outcome (issue #5483
# C2). A sustained unresolved/ambiguous rate means cross-repo Flux lineage is
# under-linking (a url that names an unindexed repository, or -- structurally
# near-impossible -- two catalog repos sharing a normalized remote); linked is
# the healthy steady state and self is a same-repo GitRepository already covered
# by the RECONCILES_FROM edge.
FLUX_CROSS_REPO_URL_RESOLUTION='eshu_dp_flux_cross_repo_url_resolution_total'

# Typed-payload decode accuracy. A non-zero rate means the reducer skipped
# facts whose payload was missing a required identity field (input_invalid);
# the graph is under-projecting for that domain/fact_kind until the collector
# defect is fixed. A sustained spike is an accuracy alarm, not routine noise.
REDUCER_INPUT_INVALID_FACTS='eshu_dp_reducer_input_invalid_facts_total'

# Projector-side typed-payload decode accuracy. Same accuracy signal as the
# reducer counter above, but for the projector's canonical extractors (stage
# label, e.g. oci_registry_canonical): a non-zero rate means a canonical
# extractor skipped a fact whose payload was missing a required identity field,
# so the graph is under-projecting for that stage/fact_kind until the collector
# defect is fixed.
PROJECTOR_INPUT_INVALID_FACTS='eshu_dp_projector_input_invalid_facts_total'

# Extraction-provenance drift.
EDGES_BY_SOURCE_TOOL='eshu_dp_edges_by_source_tool'
FILES_BY_LANGUAGE='eshu_dp_files_by_language'

# Lock-only gate (graphowner) contention, issue #5062 follow-up #5101. Volume
# and lock-wait are a pair: rising rows on one family only matter next to a
# rising wait, and a wait spike with no volume is a different problem. Before
# these the only signal was a slow-wait log at a 100ms threshold, so every wait
# under it was invisible.
LOCK_ONLY_GATE_LOCKED_ROWS='eshu_dp_lock_only_gate_locked_rows_total'
LOCK_ONLY_GATE_LOCK_WAIT='eshu_dp_lock_only_gate_lock_wait_seconds'

# API surface.
API_REQUEST_DURATION='eshu_dp_api_request_duration_seconds_bucket'
API_REQUEST_ERRORS='eshu_dp_api_request_errors_total'

# Per-collector backpressure, retry, and reconciliation.
COLLECTOR_RECONCILIATION_FULL='eshu_dp_collector_reconciliation_full_snapshots_total'
COLLECTOR_RECONCILIATION_DRIFT='eshu_dp_reconciliation_drift_retractions_total'
COLLECTOR_RECONCILIATION_CONVERGENCE='eshu_dp_reconciliation_convergence_total'
COLLECTOR_BACKPRESSURE='eshu_dp_workflow_claim_provider_throttle_total'
COLLECTOR_RETRIES='eshu_dp_workflow_claim_retries_total'
COLLECTOR_DEAD_LETTER='eshu_dp_workflow_claim_attempt_budget_exhausted_total'

# Fair-claim rotation (#8469): per-tier grant share, per-key pending depth,
# and the distinct-key denominator of the round-robin wait bound.
FAIR_CLAIM_TOTAL='eshu_dp_workflow_fair_claims_total'
FAIRNESS_KEY_DEPTH='eshu_dp_workflow_fairness_key_depth'
FAIRNESS_KEY_COUNT='eshu_dp_workflow_fairness_key_count'

# Claim pacing (#8470, depth #8472): latch engagements, whether pacing is
# on now, stuck engagements, the grant delay paced claims carry, and the
# pending depth behind each consult.
PACING_ENGAGED_TOTAL='eshu_dp_workflow_claim_pacing_engaged_total'
PACING_ACTIVE='eshu_dp_workflow_claim_pacing_active'
PACING_STUCK_TOTAL='eshu_dp_workflow_claim_pacing_stuck_total'
PACING_DELAY='eshu_dp_workflow_claim_pacing_delay_seconds'
PACING_DEPTH_PENDING='eshu_dp_workflow_claim_pacing_depth_pending'

# Workload materialization's stale repository-edge retract (#7285). Ordinary
# workload or endpoint removal, kept off COLLECTOR_RECONCILIATION_DRIFT.
WORKLOAD_REPOSITORY_EDGE_RETRACTIONS='eshu_dp_workload_repository_edge_retractions_total'

# Claim-plane client (#8875 C8): collector round-trip latency by
# operation, request rate by outcome (including pacing_signal_unknown
# remaps), and the commit-fence pin-slack health signal.
CLAIM_PLANE_REQUEST_DURATION_BUCKET='eshu_dp_workflow_claim_plane_request_duration_seconds_bucket'
CLAIM_PLANE_REQUESTS_TOTAL='eshu_dp_workflow_claim_plane_requests_total'
INGESTION_COMMIT_PIN_SLACK_BUCKET='eshu_dp_ingestion_commit_pin_slack_seconds_bucket'

# Terraform backend ownership read sensor (#8875): the canonical backends
# reader and its filtered sibling sharing the migration-273 hot arm. The
# histogram count and sum give calls and seconds for week-over-week
# comparison; outcome=error is the alertable error-rate signal.
TERRAFORM_BACKEND_CANONICAL_READ_BUCKET='eshu_dp_terraform_backend_canonical_read_duration_seconds_bucket'
TERRAFORM_BACKEND_CANONICAL_READ_COUNT='eshu_dp_terraform_backend_canonical_read_duration_seconds_count'

# Explicit allowlist of ${NAME} tokens the generator substitutes into the
# .json.tmpl template files under scripts/lib/. A space-separated string
# (not a bash array) so it stays safe under bash 3.2 with `set -u` — an
# empty-array expansion aborts under `set -u` on macOS's bash 3.2, and a
# string has no such trap. Every name here must be one of the metric
# variables defined above. Anything NOT in this list (the literal Grafana
# ${DS_PROMETHEUS} token and $__all) passes through the templates
# untouched, by construction, because it is never looked up.
OPERATOR_DASHBOARD_METRIC_VARS="ACTIVE_GENERATIONS GENERATION_LIVENESS_FAILURES \
GENERATION_LIVENESS_RECOVERED GENERATION_LIVENESS_SUPERSEDED QUEUE_DEPTH \
QUEUE_OLDEST_AGE WORKER_POOL_ACTIVE SHARED_ACCEPTANCE_ROWS GRAPH_ORPHAN_NODES \
CROSS_REPO_FENCED FLUX_CROSS_REPO_URL_RESOLUTION REDUCER_INPUT_INVALID_FACTS \
PROJECTOR_INPUT_INVALID_FACTS \
EDGES_BY_SOURCE_TOOL FILES_BY_LANGUAGE \
 LOCK_ONLY_GATE_LOCKED_ROWS LOCK_ONLY_GATE_LOCK_WAIT API_REQUEST_DURATION \
API_REQUEST_ERRORS COLLECTOR_RECONCILIATION_FULL \
COLLECTOR_RECONCILIATION_DRIFT COLLECTOR_RECONCILIATION_CONVERGENCE \
COLLECTOR_BACKPRESSURE COLLECTOR_RETRIES COLLECTOR_DEAD_LETTER \
WORKLOAD_REPOSITORY_EDGE_RETRACTIONS FAIR_CLAIM_TOTAL FAIRNESS_KEY_DEPTH \
FAIRNESS_KEY_COUNT PACING_ENGAGED_TOTAL PACING_ACTIVE PACING_STUCK_TOTAL \
PACING_DELAY PACING_DEPTH_PENDING TERRAFORM_BACKEND_CANONICAL_READ_BUCKET \
TERRAFORM_BACKEND_CANONICAL_READ_COUNT CLAIM_PLANE_REQUEST_DURATION_BUCKET \
CLAIM_PLANE_REQUESTS_TOTAL INGESTION_COMMIT_PIN_SLACK_BUCKET"
