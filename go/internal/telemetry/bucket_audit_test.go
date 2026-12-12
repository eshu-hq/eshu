// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// bucketAuditEntry describes one _seconds histogram for the bucket audit.
type bucketAuditEntry struct {
	MetricName string
	Buckets    []float64
	Note       string
}

// bucketAuditTable lists the histograms registered in instruments.go that
// this audit has boundaries for — both the _seconds duration histograms and
// the count/size histograms that carry no unit suffix. Histograms listed
// here with nil Buckets use the default OTEL bucket set (no
// WithExplicitBucketBoundaries call); auditEntry reports a nil-Buckets
// _seconds row as "fails" (#7084: the default set is millisecond-scaled and
// cannot resolve sub-5-second work) and any other nil-Buckets row as
// "default". The table was originally _seconds-only; #5096
// added the count/size family after finding a new count histogram
// registered with no explicit boundaries. This table is NOT auto-derived
// from instruments.go and this test does not check that every registered
// histogram has a row here, so a histogram can go unregistered-in-the-table
// (or a row can go stale after a rename) without failing anything below.
func bucketAuditTable() []bucketAuditEntry {
	collectorBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	workflowClaimWaitBuckets := []float64{0, 0.1, 0.5, 1, 5, 10, 30, 60, 300, 900, 1800, 3600}
	reducerWaitBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
	scannerWorkerWaitBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
	sharedProjectionProcessingBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	neo4jQueryBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	backfillBuckets := []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	claimDurationBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	freshnessLagBuckets := []float64{1, 5, 15, 30, 60, 300, 900, 1800, 3600, 7200, 21600, 86400}

	return []bucketAuditEntry{
		// ---- collector and workflow histograms ----
		{MetricName: "eshu_dp_collector_observe_duration_seconds", Buckets: collectorBuckets},
		{MetricName: "eshu_dp_workflow_claim_wait_seconds", Buckets: workflowClaimWaitBuckets},
		{MetricName: "eshu_dp_tfstate_claim_wait_seconds", Buckets: workflowClaimWaitBuckets},
		{MetricName: "eshu_dp_workflow_claim_lease_age_seconds", Buckets: workflowClaimWaitBuckets},
		{MetricName: "eshu_dp_graph_write_backpressure_wait_seconds", Buckets: workflowClaimWaitBuckets},
		{MetricName: "eshu_dp_tfstate_parse_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}},
		{MetricName: "eshu_dp_webhook_request_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}},
		{MetricName: "eshu_dp_webhook_store_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}},

		// ---- collector fetch histograms ----
		{MetricName: "eshu_dp_oci_registry_scan_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_kubernetes_list_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_dependency_list_duration_seconds", Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}},
		{MetricName: "eshu_dp_manifest_dependency_list_duration_seconds", Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}, Note: "same sub-second store-read shape as the dependency list"},
		{MetricName: "eshu_dp_package_registry_observe_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_package_registry_generation_lag_seconds", Buckets: collectorBuckets},
		{MetricName: "eshu_dp_vulnerability_intelligence_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_nvd_baseline_chunk_cycle_seconds", Buckets: nvdBaselineChunkCycleBuckets, Note: "plan-to-drained time of one baseline chunk: minutes to hours, one minute to one day"},
		{MetricName: "eshu_dp_vulnerability_nvd_window_claim_duration_seconds", Buckets: []float64{1, 2.5, 5, 10, 30, 60, 120, 300, 600, 900}, Note: "one NVD window claim: a feed-served claim is seconds, an API walk runs up to the 600 s envelope and a lease is 10 minutes (#10716)"},
		{MetricName: "eshu_dp_security_alert_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_ci_cd_run_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_pagerduty_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_pagerduty_generation_lag_seconds", Buckets: collectorBuckets},
		{MetricName: "eshu_dp_jira_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_grafana_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_prometheus_mimir_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_loki_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_tempo_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_confluence_fetch_duration_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_component_extension_source_latency_seconds", Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}},
		{MetricName: "eshu_dp_ocr_recognition_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 60}},
		{MetricName: "eshu_dp_ocr_engine_peak_rss_bytes", Buckets: []float64{16 << 20, 32 << 20, 64 << 20, 128 << 20, 256 << 20, 512 << 20, 1 << 30, 2 << 30}},
		{MetricName: "eshu_dp_aws_carry_forward_age_seconds", Buckets: AWSCarryForwardAgeBuckets, Note: "age of carried or expired predecessor rows: hours to days; 72h is the default carry bound and 30d the longest an operator may set (720h)"},
		{MetricName: "eshu_dp_aws_scan_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}},

		// ---- cloud collector freshness lag (registered outside instruments.go) ----
		{MetricName: "eshu_dp_gcp_cloud_freshness_lag_seconds", Buckets: freshnessLagBuckets},

		// ---- scanner worker histograms ----
		{MetricName: "eshu_dp_scanner_worker_queue_wait_seconds", Buckets: scannerWorkerWaitBuckets},
		{MetricName: "eshu_dp_scanner_worker_scan_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200}},
		{MetricName: "eshu_dp_scanner_worker_cpu_seconds", Buckets: []float64{0.01, 0.1, 1, 10, 30, 60, 120, 300, 600, 1800}},

		// ---- reducer / projector histograms ----
		{MetricName: "eshu_dp_reducer_run_duration_seconds", Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900}},
		{MetricName: "eshu_dp_reducer_queue_wait_seconds", Buckets: reducerWaitBuckets},
		{MetricName: "eshu_dp_search_index_write_duration_seconds", Buckets: reducerWaitBuckets},
		{MetricName: "eshu_dp_gcp_materialization_duration_seconds", Buckets: reducerWaitBuckets},
		{MetricName: "eshu_dp_projector_run_duration_seconds", Buckets: []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_projector_stage_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_config_artifact_derive_duration_seconds", Buckets: ConfigArtifactDeriveDurationBuckets(), Note: "1 ms floor; 2 s S1 cap; 10 s deadline; 15 s deadline plus failure record (#8155)"},

		// ---- scope / fact / queue ----
		{MetricName: "eshu_dp_scope_assign_duration_seconds", Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}},
		{MetricName: "eshu_dp_fact_emit_duration_seconds", Buckets: []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}},
		{MetricName: "eshu_dp_queue_claim_duration_seconds", Buckets: claimDurationBuckets},

		// ---- generation retention ----
		{MetricName: "eshu_dp_generation_retention_duration_seconds", Buckets: []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900}},
		{MetricName: "eshu_dp_generation_retention_oldest_eligible_age_seconds", Buckets: []float64{3600, 21600, 43200, 86400, 259200, 604800, 1209600, 2592000, 7776000}},
		{MetricName: "eshu_dp_generation_retention_phase_duration_seconds", Buckets: []float64{0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300}},
		{MetricName: "eshu_dp_generation_retention_scope_lock_hold_seconds", Buckets: []float64{0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300}},
		{MetricName: "eshu_dp_generation_retention_supports_predrain_batch_duration_seconds", Buckets: []float64{0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300}},
		{MetricName: "eshu_dp_search_index_partition_reindex_duration_seconds", Buckets: searchIndexPartitionReindexBuckets, Note: "0.1 s lock-skip floor through 1800 s default REINDEX timeout and 3600 s ceiling (#11944)"},

		// ---- canonical write / retract / phase ----
		{MetricName: "eshu_dp_canonical_write_duration_seconds", Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_canonical_retract_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}},
		{MetricName: "eshu_dp_canonical_phase_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}},
		{MetricName: "eshu_dp_canonical_projection_duration_seconds", Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},

		// ---- query / API histograms ----
		{MetricName: "eshu_dp_postgres_query_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}, Note: "owned-package planner read is 14 s on the QA replica, 19-129 s on the coordinator (#9422)"},
		{MetricName: "eshu_dp_neo4j_query_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_iac_resource_list_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}},
		{MetricName: "eshu_dp_cloud_resource_list_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_query_repo_deployed_infrastructure_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_query_repo_working_context_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_query_toxic_combinations_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_query_security_findings_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_query_host_blast_radius_duration_seconds", Buckets: neo4jQueryBuckets},
		{MetricName: "eshu_dp_api_request_duration_seconds", Buckets: neo4jQueryBuckets},

		// ---- shared acceptance / projection ----
		{MetricName: "eshu_dp_shared_acceptance_upsert_duration_seconds", Buckets: claimDurationBuckets},
		{MetricName: "eshu_dp_shared_acceptance_lookup_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}},
		{MetricName: "eshu_dp_shared_projection_intent_wait_seconds", Buckets: sharedProjectionWaitBuckets()},
		{MetricName: "eshu_dp_shared_projection_processing_seconds", Buckets: sharedProjectionProcessingBuckets},
		{MetricName: "eshu_dp_shared_projection_step_seconds", Buckets: sharedProjectionProcessingBuckets},
		{MetricName: "eshu_dp_shared_projection_partition_processing_seconds", Buckets: sharedProjectionProcessingBuckets},
		{MetricName: "eshu_dp_shared_projection_lane_gate_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}},
		{MetricName: "eshu_dp_shared_projection_prefetch_seconds", Buckets: sharedProjectionPrefetchBuckets},
		{MetricName: "eshu_dp_documentation_drift_generation_duration_seconds", Buckets: sharedProjectionProcessingBuckets},
		{MetricName: "eshu_dp_identity_cache_reload_duration_seconds", Buckets: []float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_identity_cache_probe_duration_seconds", Buckets: claimDurationBuckets},

		// ---- repo snapshot / collector stage / file parse ----
		{MetricName: "eshu_dp_repo_snapshot_duration_seconds", Buckets: []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}},
		{MetricName: "eshu_dp_collector_snapshot_stage_duration_seconds", Buckets: []float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120}},
		{MetricName: "eshu_dp_file_parse_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}},

		// ---- SCIP / large repo / edge write / code call ----
		{MetricName: "eshu_dp_scip_process_wait_seconds", Buckets: []float64{0, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_large_repo_semaphore_wait_seconds", Buckets: []float64{0, 0.1, 0.5, 1, 5, 10, 30, 60, 120, 300}},
		{MetricName: "eshu_dp_shared_edge_write_group_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_code_call_edge_batch_duration_seconds", Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}},

		// ---- deferred backfill / IAC reachability / cross-repo ----
		{MetricName: "eshu_dp_deferred_backfill_duration_seconds", Buckets: backfillBuckets},
		{MetricName: "eshu_dp_deferred_backfill_batch_duration_seconds", Buckets: backfillBuckets},
		{MetricName: "eshu_dp_deferred_backfill_partition_load_duration_seconds", Buckets: backfillBuckets},
		{MetricName: "eshu_dp_relationship_incremental_trigger_duration_seconds", Buckets: relationshipMaintenanceDurationBuckets},
		{MetricName: "eshu_dp_relationship_backstop_shard_duration_seconds", Buckets: relationshipMaintenanceDurationBuckets},
		{MetricName: "eshu_dp_iac_reachability_materialization_duration_seconds", Buckets: backfillBuckets},
		{MetricName: "eshu_dp_cross_repo_resolution_duration_seconds", Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}},

		// ---- bootstrap / workflow claim run / pipeline overlap ----
		{MetricName: "eshu_dp_bootstrap_pipeline_phase_seconds", Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600}},
		{MetricName: "eshu_dp_workflow_claim_run_duration_seconds", Buckets: []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800}},
		{MetricName: "eshu_dp_workflow_claim_plane_request_duration_seconds", Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}},
		{MetricName: "eshu_dp_reducer_admission_source_consult_duration_seconds", Buckets: sourceConsultBuckets, Note: "per-source backpressure consult: bounded probe about 100 ms over 13k source rows, 160 to 300 ms with 6,500 parked rows (replay), edge at the 100 ms enablement gate (#10882)"},
		{MetricName: "eshu_dp_pipeline_overlap_seconds", Buckets: []float64{1, 5, 10, 30, 60, 120, 300, 600, 1800}},

		// ---- count / size histograms (non-_seconds) ----
		{MetricName: "eshu_dp_reducer_input_invalid_fact_write_batch_size", Buckets: []float64{0, 1, 2, 5, 10, 25, 50, 100, 250, 500}},
		{MetricName: "eshu_dp_gcp_freshness_fanout_scope_count", Buckets: []float64{1, 2, 4, 8, 16, 32, 64}},
		{MetricName: "eshu_dp_tfstate_snapshot_bytes", Buckets: []float64{1024, 10240, 102400, 1048576, 10485760, 52428800, 104857600}},
		{MetricName: "eshu_dp_repository_catalog_load_rows", Buckets: []float64{0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000}},
		{MetricName: "eshu_dp_repository_catalog_load_payload_bytes", Buckets: []float64{1024, 10240, 102400, 1048576, 10485760, 52428800, 104857600, 268435456}},
		{MetricName: "eshu_dp_scanner_worker_target_count", Buckets: []float64{1, 10, 100, 1000, 10000, 100000}},
		{MetricName: "eshu_dp_scanner_worker_result_count", Buckets: []float64{1, 10, 100, 1000, 10000, 100000}},
		{MetricName: "eshu_dp_scanner_worker_memory_bytes", Buckets: []float64{1048576, 16777216, 67108864, 268435456, 1073741824, 2147483648, 4294967296, 8589934592, 17179869184}},
		{MetricName: "eshu_dp_generation_retention_batch_size", Buckets: []float64{1, 2, 4, 8, 16, 32, 64, 100}},
		{MetricName: "eshu_dp_generation_fact_count", Buckets: []float64{10, 50, 100, 500, 1000, 5000, 10000, 50000, 100000, 300000}},
		{MetricName: "eshu_dp_reducer_batch_claim_size", Buckets: []float64{1, 4, 8, 16, 32, 64, 128}},
		{MetricName: "eshu_dp_reducer_batch_buffer_dwell_seconds", Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}},
		{MetricName: "eshu_dp_reducer_batch_claim_candidates", Buckets: []float64{1, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384}},
		{MetricName: "eshu_dp_reducer_batch_claim_representatives", Buckets: []float64{1, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384}},
		{MetricName: "eshu_dp_neo4j_batch_size", Buckets: []float64{1, 10, 50, 100, 250, 500, 1000}},
		{MetricName: "eshu_dp_shared_edge_write_group_statement_count", Buckets: []float64{1, 2, 4, 8, 16, 32, 64, 128}},
		{MetricName: "eshu_dp_deferred_backfill_partition_workers", Buckets: []float64{1, 2, 4, 8, 16, 32}},
		{MetricName: "eshu_dp_deferred_backfill_partition_load_fact_count", Buckets: []float64{0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 25000, 50000, 100000}},
	}
}

func sharedProjectionWaitBuckets() []float64 {
	return []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
}

// bucketVerdict records the result of one histogram's bucket boundary audit.
type bucketVerdict struct {
	MetricName string
	Verdict    string
	Reason     string
}

// TestBucketAudit math-validates the bucket boundaries listed in
// bucketAuditTable (monotonicity, no negative/NaN/Inf values, no >100x gap).
// This test is the Q-3 bucket audit from Epic Q #3743, extended by #5096 to
// cover count/size histograms alongside the original _seconds set. It does
// NOT detect a histogram registered in instruments.go with no row here, and
// a listed histogram with Buckets: nil reports "default" rather than
// failing for non-_seconds rows. The #5096 gap class (a new histogram shipped
// with no explicit boundaries and no audit row) is caught for _seconds
// histograms by TestSecondsHistogramsHaveExplicitBuckets, which scans the
// module source instead of trusting this table.
func TestBucketAudit(t *testing.T) {
	table := bucketAuditTable()
	var verdicts []bucketVerdict

	for _, entry := range table {
		v := auditEntry(entry)
		verdicts = append(verdicts, v)
		if v.Verdict == "fails" {
			t.Errorf("%s: FAILS — %s", v.MetricName, v.Reason)
		}
	}

	t.Logf("\n=== BUCKET AUDIT SUMMARY (%d histograms) ===", len(table))
	t.Logf("%-60s %-8s %s", "METRIC", "VERDICT", "NOTE")
	t.Logf("%-60s %-8s %s", strings.Repeat("-", 60), strings.Repeat("-", 8), strings.Repeat("-", 40))

	passing, failing, usingDefault := 0, 0, 0
	for _, v := range verdicts {
		note := v.Reason
		if len(note) > 50 {
			note = note[:47] + "..."
		}
		t.Logf("%-60s %-8s %s", v.MetricName, v.Verdict, note)
		switch v.Verdict {
		case "passes":
			passing++
		case "fails":
			failing++
		case "default":
			usingDefault++
		}
	}
	t.Logf("\nPass: %d  Fail: %d  Default-OTEL-buckets: %d  Total: %d",
		passing, failing, usingDefault, len(table))
}

func auditEntry(entry bucketAuditEntry) bucketVerdict {
	if entry.Buckets == nil && strings.HasSuffix(entry.MetricName, "_seconds") {
		return bucketVerdict{
			MetricName: entry.MetricName,
			Verdict:    "fails",
			Reason:     "_seconds histogram on the default OTEL buckets (0..10000, millisecond-scaled); set explicit second-scale boundaries",
		}
	}
	if entry.Buckets == nil {
		return bucketVerdict{
			MetricName: entry.MetricName,
			Verdict:    "default",
			Reason:     "uses default OTEL histogram buckets (no explicit boundaries); evaluate in follow-up",
		}
	}
	return auditBuckets(entry.MetricName, entry.Buckets)
}

func auditBuckets(name string, buckets []float64) bucketVerdict {
	problems := make([]string, 0)

	if len(buckets) == 0 {
		problems = append(problems, "bucket array is empty")
		return bucketVerdict{MetricName: name, Verdict: "fails", Reason: strings.Join(problems, "; ")}
	}

	// 1. Monotonicity: buckets must be strictly increasing.
	for i := 1; i < len(buckets); i++ {
		if buckets[i] <= buckets[i-1] {
			problems = append(problems,
				fmt.Sprintf("non-monotonic at index %d: %.6g <= %.6g", i, buckets[i], buckets[i-1]))
		}
	}

	// 2. No negative buckets (zero is allowed for wait/lag histograms).
	for i, b := range buckets {
		if b < 0 {
			problems = append(problems, fmt.Sprintf("negative bucket at index %d: %.6g", i, b))
		}
	}

	// 3. No NaN or Inf buckets.
	for i, b := range buckets {
		if math.IsNaN(b) {
			problems = append(problems, fmt.Sprintf("NaN bucket at index %d", i))
		}
		if math.IsInf(b, 0) {
			problems = append(problems, fmt.Sprintf("Inf bucket at index %d", i))
		}
	}

	// 4. Gap check: no pathological gaps where the ratio between adjacent
	//    buckets exceeds 100x (indicating a missing intermediate bucket
	//    where real measurements would land with zero resolution).
	//    Exempt the first pair when the first bucket is 0 (wait/lag).
	startIdx := 0
	if buckets[0] == 0 && len(buckets) > 1 {
		startIdx = 1
	}
	for i := startIdx + 1; i < len(buckets); i++ {
		if buckets[i-1] > 0 && buckets[i]/buckets[i-1] > 100 {
			problems = append(problems,
				fmt.Sprintf("large gap between bucket %d and %d: %.6g → %.6g (%.1fx jump)",
					i-1, i, buckets[i-1], buckets[i], buckets[i]/buckets[i-1]))
		}
	}

	if len(problems) > 0 {
		return bucketVerdict{MetricName: name, Verdict: "fails", Reason: strings.Join(problems, "; ")}
	}
	return bucketVerdict{MetricName: name, Verdict: "passes", Reason: fmt.Sprintf("%d buckets, range [%g, %g]", len(buckets), buckets[0], buckets[len(buckets)-1])}
}
