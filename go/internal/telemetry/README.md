# Telemetry

## Purpose

`telemetry` owns Eshu's frozen Go data-plane OpenTelemetry contract: metric instruments, span names,
structured log keys, pipeline phase constants, attribute helpers, OTEL provider
initialization, and the trace-injecting `slog` handler. Every runtime-affecting
package in the data plane imports this package and nothing imports it back.

## Ownership boundary

`RuntimeStatusSnapshotAvailableMetric` names a per-response Prometheus gauge assembled by `internal/runtime`. It is intentionally not registered on the OTEL meter: concurrent scrapes can have different status outcomes. `RuntimeStatusSummaryStaleMetric` and `RuntimeStatusSummaryAgeSecondsMetric` are the same kind of gauge for the stored active-work summary served on the scrape (`model_key` label).

This package is the single source of truth for all `eshu_dp_*` metric names, span names, and log key constants. New names are registered here before being used anywhere else.
It does not own queue workers, graph writers, or HTTP handlers — it only defines the naming contract and the bootstrapping seams those packages call at startup.
Pipeline stage, graph-backend, and failure-class labels stay here so runtime packages do not invent local observability vocabularies.

See `docs/public/reference/telemetry/index.md` for the project-wide rules that flow from this package.

## Package layout

The frozen per-family declarations (span names, metric dimensions, log keys,
and their bounded values) live one file per family under three leaf
subpackages so no single directory holds an unbounded, unreviewable pile of
files (issue #6777):

- `contract/` — most families: admission decisions, Azure relationships, bootstrap ingestion, CI/CD,
  collector runs and snapshot stages, graph-read outcomes, Kubernetes, language and language-query,
  package registry, prompt-facing query and code-topic partition spans, S3 external-principal
  grants, scanner-worker, security alerts, semantic extraction, service catalog, source-tool
  provenance, supply-chain/vulnerability findings, vulnerability intelligence, incident context,
  observability coverage, secrets/IAM, work-item evidence, generation lifecycle, changed-since
  reads, and config-artifact derives.
- `contract/observability/` — Grafana, Loki, Prometheus/Mimir, Tempo.
- `contract/thirdparty/` — Jira, PagerDuty, the live Vault collector's
  redaction dimension.

Root `contract.go` (untouched by #6777) still holds the majority-share frozen contract and is the
file to read first. `registration.go` and `registration_steps.go` hold the ONE explicit, ordered
`registrationSteps` list that splices every subpackage family into the root `spanNames`,
`metricDimensionKeys`, and `logKeys` slices — replacing the 23 independent, filename-sort-ordered
`func init()` bodies the flat `contract_*.go` layout relied on. That order is load-bearing
(anchor-based inserts) and pinned by `TestSpanNames`, `TestMetricDimensionKeys`, and `TestLogKeys`
in `contract_test.go`; see `registration.go`'s own comment before reordering it. Every identifier
the subpackages export is still available as a root `telemetry.*` name via `compat_contract.go`,
`compat_observability.go`, and `compat_thirdparty.go`, so no caller outside this package needed to
change.

## Where this fits in the runtime

```mermaid
flowchart LR
  A["cmd/* entrypoints"] --> B["telemetry.NewBootstrap\ntelemetry.NewProviders"]
  B --> C["*sdktrace.TracerProvider\n*sdkmetric.MeterProvider\nPrometheusHandler"]
  B --> D["telemetry.NewInstruments\n(Instruments struct)"]
  B --> E["telemetry.NewLogger\n(TraceHandler + slog.Logger)"]
  D --> F["internal/projector\ninternal/reducer\ninternal/collector\n..."]
  E --> F
  C --> G["/metrics endpoint\n(Prometheus always active,\nplus Go runtime and process collectors)"]
  C --> H["OTLP gRPC exporters\n(when OTEL_EXPORTER_OTLP_ENDPOINT set)"]
```

## Exported surface

See `doc.go` for the godoc contract. Key groups:

### Bootstrap and providers

- `Bootstrap` — minimum OTEL runtime settings (service name, namespace, meter
  name, tracer name, logger name); built by `NewBootstrap`
- `Providers` — holds `*sdktrace.TracerProvider`, `*sdkmetric.MeterProvider`,
  `PrometheusHandler`, and a combined `Shutdown` function; built by `NewProviders`
- `NewProviders` — configures OTLP gRPC trace and metric exporters when OTEL_EXPORTER_OTLP_ENDPOINT is set; always creates a Prometheus exporter
- `RecordGOMEMLIMIT` — registers `eshu_dp_gomemlimit_bytes`; `NewProviders`
  calls it, so every runtime exports the gauge without its own call (#9567)

### Metric instruments

`Instruments` holds all pre-registered OTEL metric instruments. Create with `NewInstruments(meter)`.
Observable gauges require a separate `RegisterObservableGauges` call once the queue and worker observers are wired.
`RegisterAcceptanceObservableGauges` adds the `eshu_dp_shared_acceptance_rows` gauge when a shared-acceptance observer is available.
`RegisterGraphOrphanObservableGauge` adds `eshu_dp_graph_orphan_nodes` when the reducer has a graph orphan observer. Graph-backed gauge callbacks must
not read the graph on the collection goroutine; `telemetry/snapshot` refreshes them off the scrape path (#7062).

#### Counters (Int64)

The holder fan-out's in-flight narrowing (#10972 D4b) adds the
`SupplyChainImpactFanOut` outcomes `in_flight_kept`, `in_flight_narrowed`,
`in_flight_early_read_failed`, and `in_flight_early_read_skipped` (one point
per in-flight claim the fan-out read), the read site `in_flight_early`, and the
`SupplyChainImpactFanOutReadDuration` kind `in_flight_early`; the contract is in
`reducer/supplychain/core/HOLDER_FANOUT_INFLIGHT.md`.

| Field | Metric name |
| --- | --- |
| `CollectorInstanceProjectionRepairPasses`, `CollectorInstanceProjectionRepairRows`, `CollectorInstanceProjectionNotCurrentRows` | `eshu_dp_collector_instance_projection_repair_passes_total` (`outcome` = `success` \| `error` \| `canceled`), `eshu_dp_collector_instance_projection_repair_rows_total` (`outcome` = `repaired` \| `raced` \| `suppressed`), synchronous gauge `eshu_dp_collector_instance_projection_not_current_rows` (#11715; recorded by `RecordCollectorInstanceProjectionRepair`; span `contract.SpanCollectorInstanceProjectionRepair`) |
| `CrossScopeCompletionSuppressed` | `eshu_dp_cross_scope_completion_suppressed_total` (label: `domain`; ack adds no cross-scope completion event when nothing changed; #10972) |
| `FactsEmitted` | `eshu_dp_facts_emitted_total` |
| `FactsCommitted` | `eshu_dp_facts_committed_total` |
| `IngestionGenerationOutcomes` | `eshu_dp_ingestion_generation_outcomes_total` |
| `ProjectionsCompleted` | `eshu_dp_projections_completed_total` |
| `ProjectorAckDeferrals` | `eshu_dp_projector_ack_deferrals_total` |
| `ProjectorDeltaBaseMissingReindex` | `eshu_dp_projector_delta_base_missing_reindex_total` (`outcome`: `requested`, `failed`, `incomplete`, `skipped_unsupported_scope`): the best-effort reindex-watermark request after a delta base-missing refusal |
| `ProjectorWriteMarkerDeferrals` | `eshu_dp_projector_write_marker_deferrals_total` |
| `QueueDeadLetters` | `eshu_dp_queue_dead_letters_total` |
| `ReducerIntentsEnqueued` | `eshu_dp_reducer_intents_enqueued_total` |
| `ReducerAdmissionDeferrals` | `eshu_dp_reducer_admission_deferrals_total` |
| `CrossScopeCompletionMarkersSkipped` | `eshu_dp_cross_scope_completion_markers_skipped_total` (`domain` = producer domain; #10972) |
| `ReducerAdmissionDepthReads` | `eshu_dp_reducer_admission_depth_reads_total` (`operation`, `outcome`; #11233) |
| `ReducerAdmissionReadBackoff` | `eshu_dp_reducer_admission_read_backoff_seconds` (Float64 gauge; #11233) |
| `ReducerReadinessWaits` | `eshu_dp_reducer_readiness_waits_total` |
| `ReducerWorkloadCandidateProbe` | `eshu_dp_reducer_workload_candidate_probe_total` |
| `ReducerExecutions` | `eshu_dp_reducer_executions_total` |
| `ReducerHeartbeatMissed` | `eshu_dp_reducer_heartbeat_missed_total` |
| `CloudSecurityFindingSliceSkippedWarnings` | `eshu_dp_cloud_security_finding_slice_skipped_warnings_total` (label: `service` = `guardduty` \| `securityhub` \| `inspector2` \| `trustedadvisor`; covered-service `aws_warning` facts a finding pass left out because the scope's slice is dedicated to another service; #12538) |
| `CloudSecurityFindingTransientTAWarningsExcluded` | `eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total` (labels: `service` = `trustedadvisor`, `error_class` = `throttled` \| `network_timeout`; transient Trusted Advisor `aws_warning` facts excluded from TA coverage, so prior TA rows stay with no carry age bound unless TA facts — including sole-loader carried TA facts under #12482 — a control-plane fact, or a covering non-transient TA warning in the same generation covers TA; #12523) |
| `WorkWakeNotifications` | `eshu_dp_work_wake_notifications_total` (label: closed `stage` = `projector`, `reducer`; #11941) |
| `WorkWakeReconnects` | `eshu_dp_work_wake_reconnects_total` (label: closed `stage` = `projector`, `reducer`; #11941) |
| `WorkWakeFallbackPolls` | `eshu_dp_work_wake_fallback_polls_total` (label: closed `stage` = `projector`, `reducer`; #11941) |
| `InvariantViolations` | `eshu_dp_runtime_invariant_violations_total` (label `invariant` = closed assertion name from `go/internal/invariant/README.md`; issue #12388) |
| `SearchIndexMutations` | `eshu_dp_search_index_mutations_total` |
| `QueryReadCacheRequests`, `QueryReadCacheEvictions`, `QueryReadCacheEntries`, `QueryReadCacheBytes` | `eshu_dp_query_read_cache_requests_total` (`family`, `outcome`), `eshu_dp_query_read_cache_evictions_total` (`family`, `reason`), gauges `eshu_dp_query_read_cache_entries` and `eshu_dp_query_read_cache_bytes` (#12490) |
| `SearchIndexErrors` | `eshu_dp_search_index_errors_total` |
| `CanonicalWrites` | `eshu_dp_canonical_writes_total` |
| `CanonicalAtomicWrites` | `eshu_dp_canonical_atomic_writes_total` |
| `CanonicalAtomicFallbacks` | `eshu_dp_canonical_atomic_fallbacks_total` |
| `GraphOversizedIndexKeysSkipped` | `eshu_dp_graph_oversized_index_keys_skipped_total` |
| `GraphIndexKeyGuardUnanalyzed` | `eshu_dp_graph_index_key_guard_unanalyzed_total` |
| `SharedProjectionCycles` | `eshu_dp_shared_projection_cycles_total` |
| `SharedProjectionStaleIntents` | `eshu_dp_shared_projection_stale_intents_total` |
| `SharedProjectionPartitionHeartbeatMissed` | `eshu_dp_shared_projection_partition_heartbeat_missed_total` |
| `SharedProjectionLeaseQuarantines` | `eshu_dp_shared_projection_lease_quarantines_total` |
| `SharedAcceptanceUpserts` | `eshu_dp_shared_acceptance_upserts_total` |
| `SharedAcceptanceLookupErrors` | `eshu_dp_shared_acceptance_lookup_errors_total` |
| `SharedAcceptanceStaleWrites` | `eshu_dp_shared_acceptance_stale_writes_total` |
| `PackageManifestBackfillPasses`, `PackageManifestBackfillScopeRebuilds`, `PackageManifestBackfillPageDuration`, `PackageManifestBackfillScopeLockWait` | `eshu_dp_package_manifest_backfill_passes_total` (bounded `outcome`: contended, failed, incomplete, ready); `eshu_dp_package_manifest_backfill_scope_rebuilds_total` (bounded `phase`: initial, dirty_repair; `outcome`: cleared, left_dirty, skipped, disappeared, lock_timeout, failed); `eshu_dp_package_manifest_backfill_page_duration_seconds` (bounded `outcome`: committed, lock_timeout, failed) and `eshu_dp_package_manifest_backfill_scope_lock_wait_seconds`, one observation per scope-rebuild transaction (#7663) |
| `SecurityAlertKeyBackfillPasses`, `SecurityAlertKeyBackfillDuration`, `SecurityAlertKeyBackfillReady`, `SecurityAlertKeyBackfillOrphans`, `SecurityAlertKeyBackfillLastSuccess` | `eshu_dp_security_alert_key_backfill_{passes_total,duration_seconds,ready,orphans,last_success_unixtime}` (bounded `outcome`: contended, failed, incomplete, ready) for the #12012 bounded resumable security-alert reconciliation key backfill runner |
| `RelationshipReferenceKeyBackfillPasses`, `RelationshipReferenceKeyBackfillDuration`, `RelationshipReferenceKeyBackfillReady`, `RelationshipReferenceKeyBackfillOrphans`, `RelationshipReferenceKeyBackfillLastSuccess` | `eshu_dp_relationship_reference_key_backfill_{passes_total,duration_seconds,ready,orphans,last_success_unixtime}` (bounded `outcome`: contended, failed, incomplete, ready, revoked) for the #12019 four-pass resumable relationship_reference_candidate_keys backfill runner |
| `FactRecordsDomainFamilyBackfillPasses`, `FactRecordsDomainFamilyBackfillDuration`, `FactRecordsDomainFamilyBackfillReady`, `FactRecordsDomainFamilyBackfillRowsUpdated`, `FactRecordsDomainFamilyBackfillLastSuccess` | `eshu_dp_fact_records_domain_family_backfill_passes_total` (`outcome`: contended, failed, incomplete, ready), `eshu_dp_fact_records_domain_family_backfill_duration_seconds`, `eshu_dp_fact_records_domain_family_backfill_ready`, `eshu_dp_fact_records_domain_family_backfill_rows_updated_total`, `eshu_dp_fact_records_domain_family_backfill_last_success_unixtime` (#11944 Stage 2B PR2b) |
| `GenerationRetentionPruned` | `eshu_dp_generation_retention_generations_pruned_total` |
| `GenerationRetentionRowsPruned` | `eshu_dp_generation_retention_rows_pruned_total` |
| `GenerationRetentionFailures` | `eshu_dp_generation_retention_failures_total` |
| `GenerationRetentionSkipped` | `eshu_dp_generation_retention_skipped_total` |
| `SearchIndexPartitionReindexRuns` | `eshu_dp_search_index_partition_reindex_total` (#11944 Stage 2; labels: `partition` = `p00`-`p63`, closed `outcome` = `reindexed`, `failed`, `skipped_lock_held`, `skipped_advisory_busy`, `skipped_stale_stats`, `skipped_max_index_bytes`) |
| `SearchIndexPartitionReindexBytesReclaimed` | `eshu_dp_search_index_partition_reindex_bytes_reclaimed_total` (#11944 Stage 2; label: `partition` = `p00`-`p63`) |
| `SearchIndexPartitionReindexDuration` | `eshu_dp_search_index_partition_reindex_duration_seconds` (#11944 Stage 2; labels: `partition` = `p00`-`p63`, closed `outcome`) |
| `RetentionContainerImageSupportUnreferencedSets`, `RetentionContainerImageSupportRowsSwept`, `RetentionContainerImageSupportSetsSkipped`, `RetentionContainerImageSupportCapped` | `eshu_dp_retention_container_image_support_{unreferenced_sets,rows_swept_total,sets_skipped_total,capped_total}` (#12152 container-image support-set GC; span `generation_retention.container_image_support_sweep`) |
| `GenerationLivenessRecovered` | `eshu_dp_generation_liveness_recovered_total` |
| `GenerationLivenessSuperseded` | `eshu_dp_generation_liveness_superseded_total` |
| `GenerationLivenessFailures` | `eshu_dp_generation_liveness_failures_total` |
| `DocumentationEntityMentions` | `eshu_dp_documentation_entity_mentions_extracted_total` |
| `ReconciliationDriftRetractions` | `eshu_dp_reconciliation_drift_retractions_total` |
| `DocumentationClaimCandidates` | `eshu_dp_documentation_claim_candidates_extracted_total` |
| `DocumentationClaimsSuppressed` | `eshu_dp_documentation_claim_candidates_suppressed_total` |
| `DocumentationDriftFindings` | `eshu_dp_documentation_drift_findings_total` |
| `CodeFingerprintEntities` | `eshu_dp_code_fingerprint_entities_total` (labels: bounded `language`, `outcome` — `fingerprinted`, `skipped`; bounded `reason` — `below_floor`, `has_error`, `no_body`) |
| `CodeFingerprintDuration` | `eshu_dp_code_fingerprint_duration_seconds` (labels: bounded `language`) |
| `SharedEdgeWriteGroups` | `eshu_dp_shared_edge_write_groups_total` (labels: bounded `domain`, `execution_mode` — `group`, `artifact-sequential`) |
| `SharedEdgeTargetMiss` | `eshu_dp_shared_edge_target_miss_total` (labels: bounded `domain`; one count per deferred batch) |
| `SharedEdgeRunsOnRetractOmissions` | `eshu_dp_shared_edge_runs_on_retract_omissions_total` (labels: bounded `domain`, `reason`) |
| `SharedEdgeUnroutableRows` | `eshu_dp_shared_edge_unroutable_rows_total` (labels: bounded `domain`, `reason`; one count per rejected row) |
| `RationaleRetractProbeOutcomes` | `eshu_dp_rationale_retract_probe_outcomes_total` (labels: bounded `outcome` — `skipped`, `deleted`, `unsupported`, `probe_error`; bounded `scope` — `whole_scope`, `delta_by_file_path`) |
| `CodeCallEdgeBatches` | `eshu_dp_code_call_edge_batches_total` |
| `CodeCallEdgeSubmittedRows` | `eshu_dp_code_call_edge_submitted_rows_total` (labels: bounded `domain`) |
| `CodeCallEdgeMatchedRows` | `eshu_dp_code_call_edge_matched_rows_total` (labels: bounded `domain`) |
| `Neo4jBatchesExecuted` | `eshu_dp_neo4j_batches_executed_total` |
| `Neo4jDeadlockRetries` | `eshu_dp_neo4j_deadlock_retries_total` (labels: bounded `write_phase`, `reason`) |
| `ReposSnapshotted` | `eshu_dp_repos_snapshotted_total` |
| `FilesParsed` | `eshu_dp_files_parsed_total` |
| `SCIPSnapshotAttempts` | `eshu_dp_scip_snapshot_attempts_total` |
| `DiscoveryDirsSkipped` | `eshu_dp_discovery_dirs_skipped_total` |
| `DiscoveryFilesSkipped` | `eshu_dp_discovery_files_skipped_total` |
| `LargeRepoClassifications` | `eshu_dp_large_repo_classifications_total` |
| `EvidenceFactsDiscovered` | `eshu_dp_evidence_facts_discovered_total` |
| `WorkflowClaimFactsEmitted` | `eshu_dp_workflow_claim_facts_emitted_total` (labels: `collector_kind`, `source_system`) |
| `ProducerGrantDecisions` | `eshu_dp_component_producer_grant_decisions_total` (labels: `decision`, `stage`, `reason`, `fact_kind`; record through `ProducerGrantDecisionRecorder`; log keys `producer_grant.*` and span event `component.producer_grant.decision` are in `contract/producer_grant.go`; producer id is never a label) |
| `ComponentExtension*` (six instruments) | `eshu_dp_component_extension_{results_total,status_records_total,reported_facts_total,reported_warnings_total,source_latency_seconds,retry_after_seconds}` (#8908; labels: `collector_kind`, `state`, `status_class`, `failure_class`; record through `ComponentExtensionStatusRecorder`, which folds every label to a bounded set; log keys `extension_status.*` in `contract/component_extension.go`) |
| `AWSCarryForwardSlices`, `AWSCarryForwardFacts`, `AWSCarryForwardAge` | `eshu_dp_aws_carry_forward_slices_total`, `eshu_dp_aws_carry_forward_facts_total`, `eshu_dp_aws_carry_forward_age_seconds` (#12471, #12540; labels: `failure_class`, `outcome` with `expired` for slices and posture rows past the carry bound; the age histogram observes `carried` and `expired` slices and posture cuts only, buckets `AWSCarryForwardAgeBuckets` from 1h to 30d; registered in `instruments_component_extension.go`; record through `awscarry.RecordSliceOutcome` and `awscarry.RecordSliceAge`; span `collector.aws_carry_forward` in `contract/component_extension.go`; never a scope, account, or service label) |
| `OCRRecognitions`, `OCRExtractions`, `OCRRedactedRegions` | `eshu_dp_ocr_recognitions_total` (labels: `outcome`), `eshu_dp_ocr_extractions_total` (labels: `status`), `eshu_dp_ocr_redacted_regions_total` (#9728; recorded by `collector/document/ocr/tesseract`; spans `ocr.extract` and `ocr.recognize` in `contract/ocr.go`) |
| `DeferredBackfillEvidence` | `eshu_dp_deferred_backfill_evidence_total` |
| `DeferredBackfillBatchesCompleted` | `eshu_dp_deferred_backfill_batches_completed_total` |
| `DeferredBackfillPartitionsSkipped` | `eshu_dp_deferred_backfill_partitions_skipped_total` (labels: `reason`) |
| `DeferredBackfillPartitionsLoaded` | `eshu_dp_deferred_backfill_partitions_loaded_total` (labels: `reason`) |
| `DeploymentMappingReopened` | `eshu_dp_deployment_mapping_reopened_total` |
| `IaCReachabilityRows` | `eshu_dp_iac_reachability_rows_total` |
| `TerraformStateSnapshotsObserved` | `eshu_dp_tfstate_snapshots_observed_total` |
| `TerraformStateResourcesEmitted` | `eshu_dp_tfstate_resources_emitted_total` |
| `TerraformStateOutputsEmitted` | `eshu_dp_tfstate_outputs_emitted_total` |
| `TerraformStateModulesEmitted` | `eshu_dp_tfstate_modules_emitted_total` |
| `TerraformStateWarningsEmitted` | `eshu_dp_tfstate_warnings_emitted_total` |
| `TerraformStateRedactionsApplied` | `eshu_dp_tfstate_redactions_applied_total` |
| `TerraformStateS3ConditionalGetNotModified` | `eshu_dp_tfstate_s3_conditional_get_not_modified_total` |
| `OCIRegistryAPICalls` | `eshu_dp_oci_registry_api_calls_total` |
| `OCIRegistryTagsObserved` | `eshu_dp_oci_registry_tags_observed_total` |
| `OCIRegistryManifestsObserved` | `eshu_dp_oci_registry_manifests_observed_total` |
| `OCIRegistryReferrersObserved` | `eshu_dp_oci_registry_referrers_observed_total` |
| `PackageRegistryRequests` | `eshu_dp_package_registry_requests_total` |
| `PackageRegistryFactsEmitted` | `eshu_dp_package_registry_facts_emitted_total` |
| `PackageRegistryRateLimited` | `eshu_dp_package_registry_rate_limited_total` |
| `PackageRegistryParseFailures` | `eshu_dp_package_registry_parse_failures_total` |
| `VulnerabilityIntelligenceObservations` | `eshu_dp_vulnerability_intelligence_observations_total` |
| `VulnerabilityIntelligenceFactsEmitted` | `eshu_dp_vulnerability_intelligence_facts_emitted_total` |
| `VulnerabilityIntelligenceRateLimited` | `eshu_dp_vulnerability_intelligence_rate_limited_total` |
| `VulnerabilityIntelligenceAffectedEntriesSkipped` | `eshu_dp_vulnerability_intelligence_affected_entries_skipped_total` |
| `VulnerabilityIntelligenceRecordsSkipped` | `eshu_dp_vulnerability_intelligence_records_skipped_total` |
| `VulnerabilityIntelligenceIdentityEdgesEmitted` | `eshu_dp_vulnerability_intelligence_identity_edges_emitted_total` |
| `NVDTimeAnomalies` | `eshu_dp_vulnerability_nvd_time_anomalies_total` |
| `NVDWindowClaims` | `eshu_dp_vulnerability_nvd_window_claims_total` |
| `NVDWindowCursorAdvances` | `eshu_dp_vulnerability_nvd_window_cursor_advance_total` |
| `NVDFeedGuardTrips` | `eshu_dp_vulnerability_nvd_feed_guard_trips_total` |
| `NVDFeedDeadlineShort` | `eshu_dp_vulnerability_nvd_feed_deadline_short_total` |
| `NVDFeedSHA256Mismatch` | `eshu_dp_vulnerability_nvd_feed_sha256_mismatch_total` |
| `NVDFeedMetaUnavailable` | `eshu_dp_vulnerability_nvd_feed_meta_unavailable_total` |
| `SecurityAlertProviderRequests` | `eshu_dp_security_alert_provider_requests_total` |
| `SecurityAlertFactsEmitted` | `eshu_dp_security_alert_facts_emitted_total` |
| `SecurityAlertRateLimited` | `eshu_dp_security_alert_rate_limited_total` |
| `SecurityAlertTruncatedReads`, `SecurityAlertOrgFanoutRepositories` | `eshu_dp_security_alert_truncated_reads_total`, `eshu_dp_security_alert_org_fanout_repositories_total` (#8805; see `docs/public/reference/telemetry/security-alert-org-fanout.md`) |
| `CICDRunProviderRequests` | `eshu_dp_ci_cd_run_provider_requests_total` |
| `CICDRunWebhookHandoffs`, `CICDRunWebhookReaps`, `CICDRunPollFallback` | `eshu_dp_ci_cd_run_webhook_handoffs_total`, `eshu_dp_ci_cd_run_webhook_reaps_total`, `eshu_dp_ci_cd_run_poll_fallback_total` |
| `CICDRunFactsEmitted` | `eshu_dp_ci_cd_run_facts_emitted_total` |
| `CICDRunRateLimited` | `eshu_dp_ci_cd_run_rate_limited_total` |
| `CICDRunPartialGenerations` | `eshu_dp_ci_cd_run_partial_generations_total` |
| `PagerDutyProviderRequests` | `eshu_dp_pagerduty_provider_requests_total` |
| `PagerDutyFactsEmitted` | `eshu_dp_pagerduty_facts_emitted_total` |
| `PagerDutyRateLimited` | `eshu_dp_pagerduty_rate_limited_total` |
| `PagerDutyConfigResourcesObserved` | `eshu_dp_pagerduty_config_resources_observed_total` |
| `PagerDutyConfigDriftCandidates` | `eshu_dp_pagerduty_config_drift_candidates_total` |
| `PagerDutyConfigPartialFailures` | `eshu_dp_pagerduty_config_partial_failures_total` |
| `PagerDutyConfigRedactions` | `eshu_dp_pagerduty_config_redactions_total` |
| `JiraProviderRequests` | `eshu_dp_jira_provider_requests_total` |
| `JiraFactsEmitted` | `eshu_dp_jira_facts_emitted_total` |
| `JiraRateLimited` | `eshu_dp_jira_rate_limited_total` |
| `GrafanaProviderRequests` | `eshu_dp_grafana_provider_requests_total` |
| `GrafanaFactsEmitted` | `eshu_dp_grafana_facts_emitted_total` |
| `GrafanaRateLimited` | `eshu_dp_grafana_rate_limited_total` |
| `GrafanaRetries` | `eshu_dp_grafana_retries_total` |
| `GrafanaRedactions` | `eshu_dp_grafana_redactions_total` |
| `PrometheusMimirProviderRequests` | `eshu_dp_prometheus_mimir_provider_requests_total` |
| `PrometheusMimirFactsEmitted` | `eshu_dp_prometheus_mimir_facts_emitted_total` |
| `PrometheusMimirRateLimited` | `eshu_dp_prometheus_mimir_rate_limited_total` |
| `PrometheusMimirRetries` | `eshu_dp_prometheus_mimir_retries_total` |
| `PrometheusMimirRedactions` | `eshu_dp_prometheus_mimir_redactions_total` |
| `PrometheusMimirStale` | `eshu_dp_prometheus_mimir_stale_total` |
| `LokiProviderRequests` | `eshu_dp_loki_provider_requests_total` |
| `LokiFactsEmitted` | `eshu_dp_loki_facts_emitted_total` |
| `LokiRateLimited` | `eshu_dp_loki_rate_limited_total` |
| `LokiRetries` | `eshu_dp_loki_retries_total` |
| `LokiRedactions` | `eshu_dp_loki_redactions_total` |
| `LokiHighCardinalityRejected` | `eshu_dp_loki_high_cardinality_rejected_total` |
| `LokiStale` | `eshu_dp_loki_stale_total` |
| `TempoProviderRequests` | `eshu_dp_tempo_provider_requests_total` |
| `TempoFactsEmitted` | `eshu_dp_tempo_facts_emitted_total` |
| `TempoRateLimited` | `eshu_dp_tempo_rate_limited_total` |
| `TempoRetries` | `eshu_dp_tempo_retries_total` |
| `TempoRedactions` | `eshu_dp_tempo_redactions_total` |
| `TempoHighCardinalityRejected` | `eshu_dp_tempo_high_cardinality_rejected_total` |
| `TempoStale` | `eshu_dp_tempo_stale_total` |
| `ScannerWorkerClaims` | `eshu_dp_scanner_worker_claims_total` |
| `ScannerWorkerRetries` | `eshu_dp_scanner_worker_retries_total` |
| `ScannerWorkerDeadLetters` | `eshu_dp_scanner_worker_dead_letters_total` |
| `ScannerWorkerFactsEmitted` | `eshu_dp_scanner_worker_facts_emitted_total` |
| `PackageSourceCorrelations` | `eshu_dp_package_source_correlations_total` |
| `PackageConsumptionRepoEdges` | `eshu_dp_package_consumption_repo_edges_total` (labels: bounded `domain`, `outcome`) |
| `CodeImportRepoEdges` | `eshu_dp_code_import_repo_edges_total` (labels: bounded `domain`, `outcome`) |
| `ContainerImageIdentityDecisions` | `eshu_dp_container_image_identity_decisions_total` |
| `ContainerImageIdentityRetirements` | `eshu_dp_container_image_identity_retirements_total` (labels: bounded `domain`, `outcome`; outcomes `retirement_attempted`, `legacy_deleted`, `held_<reason>`) |
| `CICDRunCorrelations` | `eshu_dp_ci_cd_run_correlations_total` |
| `ServiceCatalogCorrelations` | `eshu_dp_service_catalog_correlations_total` |
| `ServiceCatalogCorrelationGuardrails` | `eshu_dp_service_catalog_correlation_guardrails_total` (labels: bounded `domain`, `guardrail`) |
| `SearchDecayPolicyApplications` | `eshu_dp_search_decay_policy_applications_total` (labels: bounded `policy_id`, `evidence_class`, `outcome`) |
| `SecretsIAMReducerTrustChains` | `eshu_dp_secrets_iam_reducer_trust_chains_total` (labels: bounded `result`, `confidence`) |
| `SecretsIAMPostureObservations` | `eshu_dp_secrets_iam_posture_observations_total` (labels: bounded `risk_type`, `severity`) |
| `SBOMAttestationAttachments` | `eshu_dp_sbom_attestation_attachments_total` |
| `SupplyChainImpactFindings` | `eshu_dp_supply_chain_impact_findings_total` |
| `SupplyChainImpactFindingsRetracted` | `eshu_dp_supply_chain_impact_findings_retracted_total` (superseded finding rows tombstoned by a replace-set pass, #6831; label: `domain`); with `SupplyChainImpactFanOut`, `eshu_dp_supply_chain_impact_fanout_total` (one-hop holder fan-out after a supply_chain_impact write, #9695; labels: `domain`, `outcome` in reopened/replay_flagged/pending_noop/prefiltered_pending/stamp_widened/enqueued/dead_letter_reopened/dead_letter_skipped/no_active_generation/shadow_would_skip/crash_recovery/deferred/read_error/read_timeout/reopen_error/state_error, `cause` in epss/kev/advisory/suppression/package_evidence/mixed/other (the committing generation's evidence family, #9878); the read outcomes (`read_error`, `read_timeout`) also carry `site` in holders/holder_prefilter/in_flight/manifest_generation/package/repository, naming the read that failed (#10564); `prefiltered_pending` counts holders the #10972 queued-holder prefilter dropped before the cap because their queued pass covers the change, and `stamp_widened` counts queued or flagged holders whose stamp the reopen widened with the change; the dead-letter outcomes (`dead_letter_reopened`, `dead_letter_skipped`) also carry `failure_class`, the dead letter's prior class (#11147); span `supply_chain_impact.fanout`) |
| `SupplyChainImpactRekeyTotal`, `SupplyChainImpactSuppressionCarriedViaMember`, `SupplyChainImpactSuppressionOrphanedBySplit` | `eshu_dp_supply_chain_impact_rekey_total` (one point per supply_chain_impact pass whose writer commit changed a group's identity, #10408; labels: `domain`, `outcome` in merge/split/member_only/retire_only; a pass that re-derives identical groups counts nothing unless it dropped suppression coverage, which reports split), `eshu_dp_supply_chain_impact_suppression_carried_via_member_total` (suppression coverage the wave carried through a member anchor, same labels), `eshu_dp_supply_chain_impact_suppression_orphaned_by_split_total` (loaded suppressions a touched id names that no new finding cites anymore, same labels; a nonzero rate is the operator's re-issue list). Emitted from the pass dispatcher in supplychain core's `rekey_signals.go`; per-pass magnitudes ride the result sub-signals `rekey_groups_touched`, `rekey_findings_rekeyed`, `rekey_rows_tombstoned` |
| `SupplyChainImpactWinnersResweepDuration`, `SupplyChainImpactWinnersRows`, `SupplyChainImpactWinnersResweepSkipped`, `SupplyChainImpactWinnersWatermarkAge` | `eshu_dp_supply_chain_impact_winners_resweep_duration_seconds`, `eshu_dp_supply_chain_impact_winners_rows_total` (label: `action` in inserted/updated/deleted/unchanged), `eshu_dp_supply_chain_impact_winners_resweep_skipped_total`, `eshu_dp_supply_chain_impact_winners_watermark_age_seconds` (observable, aged at scrape time) (winners read-model resweep, #9774; span `supply_chain_impact.winners_resweep`) |
| `SupplyChainImpactStaleCopyRepairs` | `eshu_dp_supply_chain_impact_stale_copy_repairs_total` (retraction-state flips a pass wrote against its stored baseline, the originating scope's own first-derivation flip included, #10765; it does not measure how many stale copies remain; label `transition` in active_to_retracted/retracted_to_active, the `SupplyChainImpactStaleCopyTransition*` constants; "active" is any state but advisory_retracted; emitted by the supply-chain impact handler after the writer commit via `RecordSupplyChainImpactStaleCopyRepairs`) |
| `SupplyChainImpactWinnersKeysPerSweep`, `SupplyChainImpactWinnersIdentifiersConsumed`, `SupplyChainImpactWinnersCaptureRows`, `SupplyChainImpactWinnersBackstopRepairs`, `SupplyChainImpactWinnersAuditSkipped`, `SupplyChainImpactWinnersAuditRangeDuration`, `SupplyChainImpactWinnersDirtyLogDepth`, `SupplyChainImpactWinnersDirtyLogOldestAge`, `SupplyChainImpactWinnersTickPhaseDuration` | `eshu_dp_supply_chain_impact_winners_keys_per_sweep`, `..._identifiers_consumed_total`, `..._capture_rows_total` (label: `source` in fact_upsert/fact_retract/activation/operator/scanner/audit), `..._backstop_repairs_total`, `..._audit_skipped_total` (audits that could not take the resweep lock, #9957), `..._audit_range_duration_seconds` (label: `outcome`; one staged audit sweep range, #11131; the sweep counters and gauges register over `StagedAuditTelemetry` in `instruments_supply_chain_impact_winners_audit_sweep.go`), `..._dirty_log_depth`, `..._dirty_log_oldest_age_seconds`, `..._tick_phase_duration_seconds` (label: `phase` in claim/collapse/consume/build_idents/build_active_facts/apply/sweep_start/stamp/commit; one sample per phase a keyed tick ran, recorded through `RecordSupplyChainImpactWinnersTickPhase` even when the phase fails, paired with `SupplyChainImpactWinnersTickPhaseEvent` (`supply_chain_impact.winners_tick_phase`) span events carrying `phase`, `duration_seconds`, `outcome` in `ok`/`error`, and classified `error_class`, #9975) (keyed winners resweep and audit, #9805; `RecordSupplyChainImpactWinnersCapture` counts fact_upsert/fact_retract in the impact writer once its transaction commits (a rollback adds nothing) and activation/operator/scanner version-sums in the maintainer when it consumes the trigger-written rows (#10827: one consumed row counts every mark its dirty_version collapsed); the duration histogram gains the closed `path` label full/keyed/audit) |
| `SupplyChainImpactWinnersScopePairs`, `SupplyChainImpactWinnersShardScopePairsDeferred`, `SupplyChainImpactWinnersScopeRowsExpanded`, `SupplyChainImpactWinnersDirtyLogScopeMarks`, `SupplyChainImpactWinnersFullSweepPrefolds` | `eshu_dp_supply_chain_impact_winners_scope_pairs_total` (label: `outcome` in expanded/empty/deferred; shard-0 sampled under `K=16` for 1x logical scope-pair conservation), `..._shard_scope_pairs_deferred_total` (zero labels; recorded across all shards `0..K-1` under `K=16` so off-shard-0 deferrals are never silent, #11964), `..._scope_rows_expanded_total`, `..._dirty_log_scope_marks` (observable), `..._full_sweep_prefold_steps_total` (the keyed tick's budgeted scope expansion and the sweep-start prefold, #11836; `instruments_supply_chain_impact_winners_scope_budget.go`) |
| `SupplyChainImpactAssetDirtyTriggersEnqueued`, `SupplyChainImpactAssetDirtyTriggersCompleted`, `SupplyChainImpactAssetDirtyTriggersBacklogDepth`, `SupplyChainImpactCatalogIndexSyncDuration`, `SupplyChainImpactCatalogIndexSyncRows`, `SupplyChainImpactAssetInvalidationTargets`, `SupplyChainImpactEvaluationMode`, `SupplyChainImpactAssetIndexBackfillComplete` | `eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total` (`outcome` = `inserted` \| `coalesced` \| `error`), `eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total` (`outcome` = `completed` \| `requeued` \| `lease_lost` \| `error`), `eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth` (gauge), `eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds` (`target` = `vuln_catalog` \| `asset_keys`), `eshu_dp_supply_chain_impact_catalog_index_sync_rows_total` (`target`, `outcome` = `written` \| `deleted` \| `error`), `eshu_dp_supply_chain_impact_asset_invalidation_targets_total` (`source` = `package_index` \| `cpe_index` \| `winners_cve_owner` \| `total`), `eshu_dp_supply_chain_impact_evaluation_mode_total` (`mode` = `legacy` \| `asset_owned` \| `vuln_intel_cutover` \| `vuln_intel_cutover_refused`), and `eshu_dp_supply_chain_impact_asset_index_backfill_complete` (gauge; #11943 Stage 1/2A/2B-1; `instruments_supply_chain_impact_asset_dirty_triggers.go`) |
| `AdvisoryGroupProjectionWatermarkSweepHolds` | `eshu_dp_advisory_group_projection_watermark_sweep_holds_total` (labels: `domain`, `hold_state` = `active_sweep` \| `stalled_sweep` \| `post_sweep_drain`; #12030) |
| `SupplyChainSuppressionDecisions` | `eshu_dp_supply_chain_suppression_decisions_total` (per-finding VEX/operator-policy suppression outcomes, labels: `domain`, `outcome` in active/not_affected/accepted_risk/false_positive/ignored/expired/provider_dismissed/scope_mismatch/advisory_retracted) |
| `SupplyChainRemediationDecisions` | `eshu_dp_supply_chain_remediation_decisions_total` (per-finding advisory-only safe-upgrade decisions, labels: `domain`, `outcome` in exact/partial/unknown, `reason` in direct_upgrade_allowed/direct_range_blocked/transitive_parent_upgrade_required/no_patched_version/multiple_patched_branches/package_manager_unsupported/manifest_range_missing/manifest_range_malformed/installed_version_missing/installed_version_malformed); also `SupplyChainSeverityDecisions` / `eshu_dp_supply_chain_severity_decisions_total` (per-finding severity provenance, #9693, labels: `domain`, `outcome` in source_reported/derived_from_vector/label_only/none) |
| `ConfluenceHTTPRequests` | `eshu_dp_confluence_http_requests_total` |
| `ConfluencePermissionDeniedPages` | `eshu_dp_confluence_permission_denied_pages_total` |
| `ConfluenceDocumentsObserved` | `eshu_dp_confluence_documents_observed_total` |
| `ConfluenceSectionsEmitted` | `eshu_dp_confluence_sections_emitted_total` |
| `ConfluenceLinksEmitted` | `eshu_dp_confluence_links_emitted_total` |
| `ConfluenceSyncFailures` | `eshu_dp_confluence_sync_failures_total` |
| `AWSAPICalls` | `eshu_dp_aws_api_calls_total` |
| `AWSThrottles` | `eshu_dp_aws_throttle_total` |
| `AWSAssumeRoleFailed` | `eshu_dp_aws_assumerole_failed_total` |
| `AWSBudgetExhausted` | `eshu_dp_aws_budget_exhausted_total` |
| `AWSCheckpointEvents` | `eshu_dp_aws_pagination_checkpoint_events_total` |
| `AWSResourcesEmitted` | `eshu_dp_aws_resources_emitted_total` |
| `AWSRelationshipsEmitted` | `eshu_dp_aws_relationships_emitted_total` |
| `AWSTagObservationsEmitted` | `eshu_dp_aws_tag_observations_emitted_total` |
| `AWSFreshnessEvents` | `eshu_dp_aws_freshness_events_total` |
| `AWSOrgAccessSkipped` | `eshu_dp_aws_org_access_skipped_total` |
| `CrossRepoEvidenceLoaded` | `eshu_dp_cross_repo_evidence_loaded_total` |
| `CrossRepoEdgesResolved` | `eshu_dp_cross_repo_edges_resolved_total` |
| `CrossRepoActivationFenced` | `eshu_dp_cross_repo_activation_fenced_total` |
| `FluxCrossRepoURLResolution` | `eshu_dp_flux_cross_repo_url_resolution_total` |
| `CrossplanePackageResolution` | `eshu_dp_crossplane_package_resolution_total` |
| `CorrelationRuleMatches` | `eshu_dp_correlation_rule_matches_total` |
| `CorrelationDriftDetected` | `eshu_dp_correlation_drift_detected_total` |
| `CorrelationDriftIntentsEnqueued` | `eshu_dp_correlation_drift_intents_enqueued_total` |
| `ConfigStateDriftRuntimeTriggerFailures` | `eshu_dp_config_state_drift_runtime_trigger_failures_total` |
| `ConfigStateDriftRepoReopenOutcomes` | `eshu_dp_config_state_drift_repo_reopen_outcomes_total` |
| `CorrelationOrphanDetected` | `eshu_dp_correlation_orphan_detected_total` |
| `CorrelationUnmanagedDetected` | `eshu_dp_correlation_unmanaged_detected_total` |
| `AWSRelationshipEdges` | `eshu_dp_aws_relationship_edges_total` |
| `AWSCloudImageEdges` | `eshu_dp_aws_cloud_image_edges_total` (labels: `resolution_mode`; counts AWS `CloudResource`->`ContainerImage` edges materialized per generation, issue #5450) |
| `CloudResourceOwnershipLinks` | `eshu_dp_cloud_resource_ownership_links_total` (labels: `resource_type`, `outcome`, `resolution_mode`; counts derived `DERIVED_OWNED_BY` ownership outcomes per generation, issue #12462) |
| `TerraformStateCloudEdges` | `eshu_dp_tfstate_cloud_edges_total` (labels: `outcome` = `materialized` \| `unmanaged` \| `ambiguous` \| `skipped`; counts Terraform state to CloudResource `APPLIED_AS` edge outcomes per generation, #12219) |
| `TerraformStateCrossStackEdges` | `eshu_dp_tfstate_cross_stack_edges_total` (labels: `edge_type`, `outcome` = `materialized` \| `ambiguous` \| `unresolved` \| `skipped`; counts Phase 2 cross-stack edges per generation, #12307) |
| `TerraformStateTagCorrelations` | `eshu_dp_tfstate_tag_correlations_total` (labels: `outcome` = `matched_unambiguous` \| `ambiguous_refused` \| `skipped` \| `truncated`; counts Phase 2 per-cloud-intent-scope 1:1 normalized tag-join decisions and `CrossStackStore` candidate/observation `MaxRows` truncations, #12307) |
| `TerraformRemoteStateResolution` | `eshu_dp_terraform_remote_state_resolution_total` (labels: `direction` = `forward` \| `reverse`, `outcome` = `linked` \| `ambiguous` \| `unresolved`; counts `terraform_remote_state` read resolutions to an owning repository by direction and outcome in each deferred backfill pass, #12701) |
| `RelationshipGenerationRetractions` | `eshu_dp_relationship_generation_retractions_total` (label: `kind` = `remote_state_evidence_deleted` \| `remote_state_retract_skipped_stale_index` \| `resolved_pruned` \| `candidates_pruned` \| `intents_pruned` \| `retract_reopened`; counts rows and items a same-generation relationship rerun took back, #12724) |
| `DNSRecordMaterializationRecords` | `eshu_dp_dns_record_materialization_records_total` (labels: `provider`, `outcome` = `materialized` \| `fingerprinted` \| `skipped_invalid`; #12224) |
| `DNSRecordMaterializationEdges` | `eshu_dp_dns_record_materialization_edges_total` (labels: `provider`, `outcome` = `in_zone` \| `routes_to` \| `zone_unresolved` \| `target_unresolved` \| `target_ambiguous`; #12224) |
| `KubernetesLiveObjectRows` | `eshu_dp_kubernetes_live_objects_rows_total` (labels: `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined`; #12230) |
| `SupplyChainReadModelRows` | `eshu_dp_supply_chain_read_model_rows_total` (labels: `table` = `sbom_components_current` \| `security_scanning_alerts_current` \| `cicd_runs_current` \| `cicd_deployments_current`, `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined` \| `superseded`; #12257) |
| `CurrentStateReadModelRows` | `eshu_dp_current_state_read_model_rows_total` (labels: `table` = `work_items_current` \| `vault_inventory_current` \| `gcp_iam_bindings_current`, `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined` \| `superseded` \| `skipped` \| `principal_filtered`; #12262) |
| `SupplyChainGraphWrites` | `eshu_dp_supply_chain_graph_writes_total` (labels: `family` = `sbom_attestation_graph` \| `cicd_graph` \| `security_alert_graph`, `outcome` = `edges_desired` \| `ambiguous_skipped` \| `undecodable_skipped` \| `unresolved_skipped` \| `nodes_created` \| `nodes_deleted` \| `edges_created` \| `edges_deleted` \| `fence_rejected` \| `failed`; #12258, #12769) |
| `GraphBridgeWrites` / `ServiceStorySectionWithheld` | `eshu_dp_graph_bridge_writes_total` (labels: `family` = `work_item_graph` \| `incident_work_item_tracking` \| `documentation_document_graph` \| `incident_security_finding`, `outcome` = the `SupplyChainGraphWrites` outcome set plus `exact` \| `derived` \| `unlinked`; #12263, #12857, `RecordGraphBridgeWrites`); `eshu_dp_service_story_section_withheld_total` (labels: `family` = `cloud_resources` \| `vault_access_paths`, `reason` = `uncorrelated_cloud_resources_withheld_for_scoped_token` \| `vault_access_paths_require_unscoped_or_scope_grant`; #12264, `RecordServiceStorySectionWithheld`) |
| `ObservabilityAssetRows` | `eshu_dp_observability_assets_rows_total` (labels: `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined`; #12235) |
| `PagerDutyEntityRows` | `eshu_dp_pagerduty_entities_rows_total` (labels: `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined`; #12235) |
| `IncidentsCurrentRows` | `eshu_dp_incidents_current_rows_total` (labels: `outcome` = `projected` \| `stale_skipped` \| `deleted` \| `pruned` \| `quarantined`; #12235) |
| `ReadModelZeroRefresh` | `eshu_dp_read_model_zero_refresh_total` (labels: `lane` = `observability_assets` \| `pagerduty`, `outcome` = `emitted` \| `skipped_no_prior_rows` \| `refreshed` \| `superseded`; #12436); record through `RecordReadModelZeroRefresh` |
| `KubernetesTopologyWrites` | `eshu_dp_kubernetes_topology_writes_total` (labels: `write_kind` = `node` \| `edge`, `graph_label`; #12231) |
| `KubernetesTopologyRefsSkipped` | `eshu_dp_kubernetes_topology_refs_skipped_total` (labels: `skip_reason`; #12231) |
| `CloudflareMatchedOrigins` | `eshu_dp_cloudflare_matched_origins_total` (labels: `provider`, `resolution_mode` = `hostname_exact` \| `ip_unique`; #12303) |
| `CloudflareUnresolvedOriginTargets` | `eshu_dp_cloudflare_unresolved_origin_targets_total` (labels: `reason` = `no_matching_origin` \| `ambiguous_origin_match` \| `target_redacted` \| `origin_evidence_truncated`; #12303) |
| `CloudflareOriginBypassFindings` | `eshu_dp_cloudflare_origin_bypass_findings_total` (labels: `outcome` = `protected` \| `bypass_risk` \| `unknown`, `reason`; #12303) |
| `CrossScopeOwnershipContendedRows` | `eshu_dp_cross_scope_ownership_contended_rows_total` |
| `LockOnlyGateLockedRows` | `eshu_dp_lock_only_gate_locked_rows_total` (labels: `family`; #5101 graphowner LockOnlyGate rows written per chunk under the advisory-lock critical section) |
| `LockOnlyGateLockWaitDuration` | `eshu_dp_lock_only_gate_lock_wait_seconds` (labels: `family`; #5101 full lock-wait distribution, not only the slow-wait log's >=100ms tail) |
| `GCPRelationshipEdges` | `eshu_dp_gcp_relationship_edges_total` |
| `GCPMaterializationFacts` | `eshu_dp_gcp_materialization_facts_total` |
| `GCPMaterializationGraphWrites` | `eshu_dp_gcp_materialization_graph_writes_total` |
| `IAMCanAssumeEdges` | `eshu_dp_iam_can_assume_edges_total` |
| `IAMCanPerformEdges` | `eshu_dp_iam_can_perform_edges_total` |
| `IAMCanPerformSkipped` | `eshu_dp_iam_can_perform_skipped_total` |
| `IAMCanPerformConditioned` | `eshu_dp_iam_can_perform_conditioned_total` |
| `IAMCanPerformCrossScopeTargets` | `eshu_dp_iam_can_perform_cross_scope_targets_total` |
| `S3LogsToEdges` | `eshu_dp_s3_logs_to_edges_total` |
| `S3LogsToSkipped` | `eshu_dp_s3_logs_to_skipped_total` |
| `EC2UsesProfileEdges` | `eshu_dp_ec2_uses_profile_edges_total` |
| `EC2UsesProfileSkipped` | `eshu_dp_ec2_uses_profile_skipped_total` |
| `IAMInstanceProfileRoleEdges` | `eshu_dp_iam_instance_profile_role_edges_total` |
| `IAMInstanceProfileRoleSkipped` | `eshu_dp_iam_instance_profile_role_skipped_total` |
| `EC2InternetExposureDecisions` | `eshu_dp_ec2_internet_exposure_decisions_total` |
| `EC2InternetExposureSkipped` | `eshu_dp_ec2_internet_exposure_skipped_total` |
| `S3InternetExposureDecisions` | `eshu_dp_s3_internet_exposure_decisions_total` |
| `S3InternetExposureSkipped` | `eshu_dp_s3_internet_exposure_skipped_total` |
| `DriftUnresolvedModuleCalls`, `DriftSchemaUnknownComposite` | `eshu_dp_drift_unresolved_module_calls_total`; `eshu_dp_drift_schema_unknown_composite_total` |
| `WebhookRequests`, `WebhookTriggerDecisions` | `eshu_dp_webhook_requests_total`; `eshu_dp_webhook_trigger_decisions_total` |
| `WebhookStoreOperations`, `WebhookTriggerClaimReaps`, `WebhookTriggerStaleClaims`, `WebhookTriggerIgnoredDecisions`, `WebhookTriggerClaimWait`, `CollectorSweepYields` | `eshu_dp_webhook_store_operations_total`; `eshu_dp_webhook_trigger_claim_reaps_total` (label: `outcome` = `requeued` \| `exhausted` \| `ignored_decision`) and `eshu_dp_webhook_trigger_stale_claims` (#7661 claim lease); `eshu_dp_webhook_trigger_ignored_decisions_total` (#7795 non-accepted terminal; counts rows actually terminated, not attempts); `eshu_dp_webhook_trigger_claim_wait_seconds` (no labels; accepted rows only, claimed_at − received_at at claim time) and `eshu_dp_collector_sweep_yields_total` (no labels) (#8123 sweep yield) |
| `QueryScopeGrantInlineCapped` | `eshu_dp_query_scope_grant_inline_capped_total` |
| `QueryScopedGrantDenied` | `eshu_dp_query_scoped_grant_denied_total` (labels: `operation`, `reason` = `grant_denied` \| `backend_anchor_mismatch`; #6786 R2-4 Go-side scoped-grant decision seams in entity/handler.go, entity/workload_context.go, entity/workload_lookup.go, deployment/workload_selection.go; `grant_denied` counts once per request, only when no lookup admitted a workload) |
| `EntityContextResolution` | `eshu_dp_entity_context_resolution_total` (label: `resolved_by` = `anchor` \| `fallback` \| `content` \| `none`; #7212; emitted by `GET /api/v0/entities/{entity_id}/context` in `go/internal/query/entity/context_resolution.go`; an errored request is not counted) |
| `LanguageQueryMetadataRows` | `eshu_dp_language_query_metadata_rows_total` (labels: `metadata_path` = `anchored` \| `page_read`, `outcome` = `enriched` \| `missing`; #7247; emitted by `POST /api/v0/code/language-query` content-metadata enrichment in `go/internal/query/language/metadata_anchored.go`) |
| `QueryImpactScopedPathsWithheld`, `QueryImpactOwnershipCheckDuration` | `eshu_dp_query_impact_scoped_paths_withheld_total` (labels: `route`, `reason` = `ungranted_node` \| `unchecked_over_cap` \| `withheld_sink_class` \| `anchor_ungranted`) and `eshu_dp_query_impact_ownership_check_duration_seconds` (labels: `route`, `node_label`, `outcome`; one ownership statement chunk); #5167 impact/ownership |
| `SupplyChainImpactReadRoute`, `SupplyChainImpactReadDuration` | `eshu_dp_supply_chain_impact_read_route_total` and `eshu_dp_supply_chain_impact_read_duration_seconds` (label: `route` = `winners` \| `winners_supplement` \| `supports_grant` \| `supports_image` \| `supports_finding_id` \| `supports_selector` \| `legacy`; #10880 PR-B2a, PR-C1 f; emitted in `go/internal/query/supply/chain/impact/read_route_telemetry.go` once per statement a list, count, inventory or grouped-inventory call runs (after the route function and before the supports readiness probe) and once per statement an explain runs (after its readiness check, so a refused explain counts nothing); the active span carries the route as `eshu.supply_chain.impact.read_route`) |
| `SupplyChainImpactSupportsRows`, `SupplyChainImpactSupportsBackfillSteps`, `SupplyChainImpactSupportsDirtyScopes`, `SupplyChainImpactSupportsBackfillLastSuccess`, `SupplyChainImpactSupportsBackfillReady`, `SupplyChainImpactSupportsVerifySlices` | `eshu_dp_supply_chain_impact_supports_rows_total` (labels: `action`, `source`), `eshu_dp_supply_chain_impact_supports_backfill_steps_total` (label: `outcome`), `eshu_dp_supply_chain_impact_supports_dirty_scopes`, `eshu_dp_supply_chain_impact_supports_backfill_last_success_timestamp_seconds`, `eshu_dp_supply_chain_impact_supports_backfill_ready`, and `eshu_dp_supply_chain_impact_supports_backfill_verify_slices_total` (label: `outcome` = `advance` \| `orphan` \| `gap` \| `last` \| `failed`); #10880; registered in `instruments_supply_chain_impact_supports.go`, emitted by the reducer supports backfill loop; histograms in `histograms.md` |
| `SupplyChainImpactFactWriteStopArmed` | `eshu_dp_supply_chain_impact_fact_write_stop_armed` (gauge, no labels): 1 while the finding-fact reject trigger reads enabled, 0 while it is disabled or missing, read from `pg_trigger` at reducer start and every 30 seconds; the supports-only impact writer defers while it reads 0 (#10880) |
| `SupplyChainImpactFactWriteRejected` | `eshu_dp_supply_chain_impact_fact_write_rejected_total` (no labels): impact-finding fact writes the PR-C reject trigger refused (SQLSTATE 55000), counted once per refused statement by the reducer's impact transaction; 0 until the trigger exists (#10880) |
| `SupplyChainImpactStableKeyFillSteps`, `SupplyChainImpactStableKeyFillRows`, `SupplyChainImpactStableKeyFillPauses`, `SupplyChainImpactStableKeyFillComplete` | `eshu_dp_supply_chain_impact_stable_key_fill_steps_total` (`outcome`), `..._rows_total` (`outcome` = `filled` \| `skipped`), `..._pauses_total` (`reason` = `replay_lag` \| `free_disk` \| `disk_unreadable` \| `index_build` \| `probe_error`) and `eshu_dp_supply_chain_impact_stable_key_fill_complete` (gauge): the stable_fact_key fill's progress, pauses and completion (#10880 PR-C1k; emitted in `go/cmd/reducer/supply_chain_impact_stable_key_fill.go`) |
| `SupplyChainImpactKeyPresenceFillSteps`, `SupplyChainImpactKeyPresenceFillRows`, `SupplyChainImpactKeyPresenceFillPauses`, `SupplyChainImpactKeyPresenceFillComplete` | `eshu_dp_supply_chain_impact_key_presence_fill_steps_total` (`outcome`), `..._rows_total` (`outcome` = `filled` \| `skipped`), `..._pauses_total` (`reason` = `replay_lag` \| `free_disk` \| `disk_unreadable` \| `index_build` \| `probe_error`) and `eshu_dp_supply_chain_impact_key_presence_fill_complete` (gauge): the key_presence fill's progress, pauses and completion (#9975, #11626; emitted in `go/cmd/reducer/supply_chain_impact_key_presence_fill.go`) |
| `SupplyChainImpactOwnerScopeFillSteps`, `SupplyChainImpactOwnerScopeFillRows`, `SupplyChainImpactOwnerScopeFillPauses`, `SupplyChainImpactOwnerScopeFillComplete` | `eshu_dp_supply_chain_impact_owner_scope_fill_steps_total` (`outcome`), `..._rows_total` (`outcome` = `filled` \| `skipped`), `..._pauses_total` (`reason` = `replay_lag` \| `free_disk` \| `disk_unreadable` \| `index_build` \| `probe_error`) and `eshu_dp_supply_chain_impact_owner_scope_fill_complete` (gauge): the owner_scope_id online backfill's progress, pauses and completion (#11943 Stage 2A; emitted in `go/cmd/reducer/supply_chain_impact_owner_scope_fill.go`) |
| `SupplyChainImpactWinnersSupportsNotReady` | `eshu_dp_supply_chain_impact_winners_supports_not_ready_total` (label: `path` = `full` \| `keyed` \| `audit`): winners maintainer and audit ticks refused because the supports table is not ready; the first ready tick after such a period runs one full, counted on `full_resweeps_total{reason="supports_ready"}` (#10880 PR-C1, R2) |
| `SupplyChainImpactStoredKeyMissing` | `eshu_dp_supply_chain_impact_stored_key_missing_total` (no labels): stored findings the impact writer read with no stable key on the support or its fact twin, counted at commit (#10880 PR-C1 b) |
| `SupplyChainImpactStoredKeyFallback` | `eshu_dp_supply_chain_impact_stored_key_fallback_total` (no labels): stored findings the impact writer read through the `fact_records` fallback because the support key was NULL, counted at commit; the meter for accepted cold pre-350 reads (#11415) |
| `SupplyChainImpactGoEvidenceRecheckAborts` | `eshu_dp_supply_chain_impact_go_evidence_recheck_aborts_total{reason}`: impact passes aborted at the end of their write transaction (their writes roll back) because their loaded Go evidence went stale (`generation_changed`) or the shared go-evidence lock timed out (`lock_timeout`); each retries without spending an attempt (#11327) |
| `GoFenceAdvisoryLockTimeouts` | `eshu_dp_go_fence_advisory_lock_timeouts_total` (no labels): Go-modules fence attempts that hit the lock timeout waiting for the exclusive go-evidence lock; nothing detached (#11327) |
| `GoFenceAdvisoryLockWait` | `eshu_dp_go_fence_advisory_lock_wait_seconds` (no labels): the fence's wait for the exclusive go-evidence lock, granted or timed out (#11327) |
| `SupplyChainImpactWriteTxDuration` | `eshu_dp_supply_chain_impact_write_tx_duration_seconds{outcome}`: wall time of one impact write transaction by outcome (`committed`, `rolled_back`, `recheck_aborted`), buckets to 300 s (#11327) |
| `SupplyChainImpactWriteTxStatementDuration` | `eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds{statement,outcome}`: wall time of one statement group inside one impact write transaction, by closed statement (`conflict_lock`, `suppression_diff`, `affected_product_diff`, `admission`, `stored_read`, `fact_insert`, `supports_upsert`, `winners_capture`, `retract`, `supports_delete`, `recovery_read`, `pass_state`, `go_evidence_close`, `commit`) and outcome (`committed`, `rolled_back`); the `fact_insert` sample aggregates the whole chunked upsert to one observation per pass, buckets 0.5 ms to 300 s (#11430) |
| `SupplyChainImpactGoEvidenceLockWait` | `eshu_dp_supply_chain_impact_go_evidence_lock_wait_seconds` (no labels): a pass's time in its closing statements after the first shared go-evidence lock: the locks and the owed marker (#11327) |
| `QuerySecurityAlertEmptyAnswers` | `eshu_dp_query_security_alert_empty_answers_total` (labels: `coverage_state` = `complete` \| `target_incomplete` \| `not_configured`, `reason` = `none` or a closed `coverage.reasons` token; #8803; emitted once per classified empty security-alert reconciliation answer in `go/internal/query/supply/chain/security_alert_coverage_truth.go`) |
| `ContentFileUpserts`, `ContentFileUpsertBodyBytes`, `ContentFileUpsertUnclassifiedRows`, `ContentFileUpsertUnclassifiedBodyBytes` | `eshu_dp_content_file_upserts_total` (labels: `outcome` = `inserted` \| `unchanged_skipped` \| `metadata_only` \| `content_changed`, `snapshot` = `full` \| `delta`, `batch_class` = `small` \| `large`); `eshu_dp_content_file_upsert_body_bytes_total` (same labels); `eshu_dp_content_file_upsert_unclassified_rows_total` and `_unclassified_body_bytes_total` (labels: `reason` = `sampled_out` \| `classify_failed`, `snapshot`, `batch_class`); #8950; emitted per batch by `ContentWriter` after the `content_files` upsert; registered in `instruments_content_store_policy.go` |
| `InfraInventoryReads`, `InfraInventoryDerives` | `eshu_dp_infra_inventory_reads_total`; `eshu_dp_infra_inventory_derives_total` |
| `ReducerOwnGateWake` | `eshu_dp_reducer_own_gate_wake_total` (labels: `site` = `activation` \| `fail`, `outcome` = `reopened` \| `noop` \| `error`; #7597; emitted once per wake statement by `go/internal/storage/postgres` `activateWithConsumerWake` and `wakeAfterProducerTerminalDeadLetter`) |
| `ReducerWaitingParkDeadlockRetries` | `eshu_dp_reducer_waiting_park_deadlock_retries_total` (labels: `phase` = `park_transaction` \| `recheck`, `failure_class` = `deadlock`; #12617; emitted once per retried 40P01 abort by `go/internal/storage/postgres` `retryWithAtomicPark`, bounded by the shared claim-conflict attempt bound) |
| `ReducerWaitingReconcileSkipped` | `eshu_dp_reducer_waiting_reconcile_skipped_total` (labels: `failure_class`, `reason` = `wait_row_unavailable` \| `queue_row_parked`; #12621; emitted by the waiting audit when it keeps a wait row instead of reconciling it) |
| `FactIDScopeConflicts` | `eshu_dp_fact_id_scope_conflicts_total` (labels: `reason` = `scope` \| `generation`, `writer` = `ingestion` \| `reducer_single` \| `reducer_batch` \| `reducer_versioned`; #11203; one increment per conflicting fact in the batch the streaming fact save refused on, when a `fact_id` is held by another scope or generation; emitted by `go/internal/storage/postgres` `recordFactIDOwnerConflict` (ingestion) and `go/internal/reducer` `recordReducerFactIDOwnerConflict` (reducer, #11213); the refusal also records `RefreshSkipReasonFactIDOwnerConflict` on the generation outcomes counter) |
| `ReducerStaleSweptRows`, `ReducerStaleSweepPasses`, `ReducerStaleSweepDuration` | `eshu_dp_reducer_stale_generation_swept_rows_total`; `eshu_dp_reducer_stale_generation_sweep_passes_total` and `eshu_dp_reducer_stale_generation_sweep_duration_seconds` (labels: `outcome` = `ok` \| `failed`; #10863; emitted per sweep cycle by `go/internal/storage/postgres` `ReducerStaleGenerationSweeper`) |
| `SupplyChainImpactFanOutReadDuration` | `eshu_dp_supply_chain_impact_fanout_read_duration_seconds` (labels: `domain`; `kind` = `holders` \| `holders_hot` \| `holders_cold` \| `holders_key_range` \| `mass_probe` \| `holders_key_range_read` \| `holder_prefilter` (#10972, hot/cold lanes #11520); `outcome` = `ok` \| `read_timeout` \| `read_error`; #10643; one sample per holder fan-out read statement, registered by `registerFanOutReadDurationInstruments` in `instruments_fanout_read_duration.go`) |
| `SupplyChainImpactPassOutcomeTotal` | `eshu_dp_supply_chain_impact_pass_outcome_total` (labels: `domain`; `mode` = `full` \| `scoped` \| `scoped_fallback_sentinel` \| `scoped_fallback_out_of_stamp`; `pass_reason` = `scoped` \| `no_stamp` \| `sentinel` \| `no_seed` \| `out_of_stamp` \| `engaged_protection`; `repend_cause` = `first` \| `retry` \| `drain` \| `fanout_rerun` \| `other_repend` \| `unknown`; `changed` = `changed` \| `unchanged`; `change_class` = `none` \| `unknown`; #10972; one point per findings pass after its writer commit, registered by `registerSupplyChainImpactPassOutcomeInstruments` in `instruments_supply_chain_impact_pass_outcome.go`) |
| `SupplyChainImpactFanOutSiteDuration` | `eshu_dp_supply_chain_impact_fanout_site_duration_seconds` (labels: `domain`; `fanout_site` = `in_flight_early` \| `inflight_read` \| `holder_reads` \| `holder_prefilter` \| `reopen_loop` \| `state_update`; #10972; one sample per site a holder fan-out pass entered, valued at its total time there; `in_flight_early` is measured before the writer, outside the fan-out span, and is not reported when the fan-out takes the nothing-to-fan-out branch, so the six sites do not sum to the fan-out span duration; registered by `registerSupplyChainImpactFanOutSiteInstruments` in `instruments_supply_chain_impact_fanout_site.go`) |
| `InfraInventoryBackfillRuns` | `eshu_dp_infra_inventory_backfill_runs_total` |
| `InfraInventoryReconcile` | `eshu_dp_infra_inventory_reconcile_total` |
| `InfraInventoryReconcileDuration` | `eshu_dp_infra_inventory_reconcile_duration_seconds` |
| `InfraInventoryDirtyRepos` | `eshu_dp_infra_inventory_dirty_repos` |
| `InfraInventoryDirtyOldestAge` | `eshu_dp_infra_inventory_dirty_oldest_age_seconds` |
| `AdminReplayLedgerOutcomes` | `eshu_dp_admin_replay_ledger_outcomes_total` (labels: `operation` = `replay` \| `reopen` \| `recover_generations` \| `acknowledge` \| `backfill` \| `dead_letter` \| `skip` \| `reindex`, `outcome` = `claimed` \| `duplicate` \| `in_progress` \| `key_reuse`; #11779; emitted via `RecordAdminReplayLedgerOutcome` across all eight `admin_replay_requests`-backed mutation routes in `go/internal/query/admin` and `go/internal/query/admin/acknowledgement`) |
| `CanonicalTerraformTracksStateSkipped` | `eshu_dp_canonical_terraform_tracks_state_skipped_total` (label: `reason` = `resolver_not_wired` \| `blank_backend_uid` \| `no_owner` \| `ambiguous_owner` \| `blank_backend_identity` \| `transient_failure` \| `unresolved_ownership`; #12220; emitted per batch by `CanonicalNodeWriter.recordTerraformStateTracksStateSkips` in `go/internal/storage/cypher/tfstate_state_match_edge.go` only when at least one `TerraformStateResource` row did not emit a `TRACKS_STATE` edge) |
| `RelationshipIncrementalTriggerDuration`, `RelationshipBackstopDrift`, `RelationshipBackstopShardDuration` | `eshu_dp_relationship_incremental_trigger_duration_seconds` (`trigger_kind`, `outcome`), `eshu_dp_relationship_backstop_drift_total` (`reason` = `missing_phase` \| `reopen_owed` \| `memo_stale` \| `argocd_stale` \| `correlation_changed`), and `eshu_dp_relationship_backstop_shard_duration_seconds` (`outcome` = `success` \| `contended` \| `lease_lost` \| `error`); #11942 Stage 2B; registered in `instruments_relationship_maintenance.go`; histograms in `histograms.md` |
| `DeploymentConfigQueryErrors`, `DeploymentConfigQueryDuration` | `eshu_dp_deployment_config_query_errors_total`, `eshu_dp_deployment_config_query_duration_seconds` (`outcome` = `ok` \| `error`; #12308; emitted once per `POST /api/v0/deployment-config/query` Postgres read by `query/deploy/config.Handler`) |
| Package-local (`go/internal/query/repository/deployed/infra/telemetry.go`) | `eshu_dp_query_repo_deployed_infrastructure_duration_seconds` (closed `outcome`: `ok` \| `invalid_request` \| `not_found` \| `unsupported_capability` \| `backend_unavailable` \| `query_error`) and `eshu_dp_query_repo_deployed_infrastructure_errors_total` (closed `reason`); #12222; span `SpanQueryRepositoryDeployedInfrastructure` (`query.repository_deployed_infrastructure`) |
| Package-local (`go/internal/query/repository/working/telemetry.go`) | `eshu_dp_query_repo_working_context_duration_seconds` (closed `outcome`: `ok` \| `invalid_request` \| `not_found` \| `unsupported_capability` \| `backend_unavailable` \| `query_error` \| `budget_exceeded`) and `eshu_dp_query_repo_working_context_errors_total` (closed `reason`); #12645; span `SpanQueryRepositoryWorkingContext` (`query.repository_working_context`) |
| Package-local (`go/internal/query/security/telemetry.go`) | `eshu_dp_query_toxic_combinations_duration_seconds` / `eshu_dp_query_security_findings_duration_seconds` / `eshu_dp_query_security_findings_summary_duration_seconds` / `eshu_dp_query_security_findings_coverage_duration_seconds` / `eshu_dp_query_security_cve_correlation_duration_seconds` / `eshu_dp_query_security_posture_duration_seconds` / `eshu_dp_query_security_remediation_top_actions_duration_seconds` / `eshu_dp_query_security_remediation_resources_duration_seconds` / `eshu_dp_query_security_groups_duration_seconds` / `eshu_dp_query_security_edge_cloudflare_duration_seconds` (closed `outcome`: `ok` \| `empty_grant` \| `invalid_request` \| `unsupported_capability` \| `backend_unavailable` \| `query_error`) and matching `*_errors_total` counters (closed `reason`); #12306, #12405, #12417, #12418, #12856, plus `eshu_dp_query_security_posture_leg_outcomes_total` (closed `leg` and `outcome`: `ok` \| `timeout` \| `canceled` \| `error` \| `not_configured`; #12852); spans `SpanQueryToxicCombinations` (`query.toxic_combinations`), `SpanQuerySecurityFindings` (`query.security_findings`), `SpanQuerySecurityFindingsSummary` (`query.security_findings_summary`), `SpanQuerySecurityFindingsCoverage` (`query.security_findings_coverage`), `SpanQuerySecurityCVECorrelation` (`query.security_cve_correlation`), `SpanQuerySecurityPosture` (`query.security_posture`), `SpanQuerySecurityRemediationTopActions` (`query.security_remediation_top_actions`), `SpanQuerySecurityRemediationResources` (`query.security_remediation_resources`), `SpanQuerySecurityGroups` (`query.security_groups`), `SpanQuerySecurityEdgeCloudflare` (`query.security_edge_cloudflare`) |
| Package-local (`go/internal/query/security/{compute/posture,progress,trusted/advisor}/telemetry.go`) | `eshu_dp_query_security_compute_posture_duration_seconds` / `eshu_dp_query_security_compute_posture_summary_duration_seconds` / `eshu_dp_query_security_remediation_progress_duration_seconds` / `eshu_dp_query_security_trusted_advisor_summary_duration_seconds` / `eshu_dp_query_security_trusted_advisor_checks_duration_seconds` / `eshu_dp_query_security_trusted_advisor_resources_duration_seconds` and matching `*_errors_total` counters (closed `outcome` / `reason`); #12458; spans `SpanQuerySecurityComputePostureList`, `SpanQuerySecurityComputePostureSummary`, `SpanQuerySecurityRemediationProgress`, `SpanQuerySecurityTrustedAdvisorSummary`, `SpanQuerySecurityTrustedAdvisorChecks`, `SpanQuerySecurityTrustedAdvisorResources`, and `SpanQuerySSMHostInventorySummary` |
| Package-local (`go/internal/query/impact/host/telemetry.go`) | `eshu_dp_query_host_blast_radius_duration_seconds` (closed `outcome`: `ok` \| `not_found` \| `empty_grant` \| `invalid_request` \| `unsupported_capability` \| `backend_unavailable` \| `query_error`) and `eshu_dp_query_host_blast_radius_errors_total` (closed `reason`); #12306; span `SpanQueryHostBlastRadius` (`query.host_blast_radius`) |

`DriftUnresolvedModuleCalls` uses
`MetricDimensionDriftUnresolvedModuleReason` with the bounded reasons
`external_registry`, `external_git`, `external_archive`, `cross_repo_local`,
`cycle_detected`, `depth_exceeded`, and `module_renamed`. The first six
classify module calls the drift loader cannot resolve locally; `module_renamed`
classifies prior-config projection where the same callee path has different
module prefixes across generations.

#### Histograms

The histogram inventory (fields, metric names, bucket ranges, and the
`Neo4jQueryDuration` and `WorkflowClaim*` notes) lives in
[histograms.md](histograms.md).

#### Observable gauges

| Field | Metric name | Dimensions |
| --- | --- | --- |
| `QueueDepth` | `eshu_dp_queue_depth` | `queue`, `status` |
| `QueueOldestAge` | `eshu_dp_queue_oldest_age_seconds` | `queue` |
| `SourceQueueDepth` | `eshu_dp_queue_source_depth` | `queue`, `source_system`, `status` |
| `SourceQueueOldestAge` | `eshu_dp_queue_source_oldest_age_seconds` | `queue`, `source_system` |
| `WorkerPoolActive` | `eshu_dp_worker_pool_active` | `pool` |
| `ReducerBatchWorkerExecutionAge` | `eshu_dp_reducer_batch_worker_execution_age_seconds` | `queue`, `worker`, `domain` (busy workers only; absent means idle) |
| `SharedAcceptanceRows` | `eshu_dp_shared_acceptance_rows` | none |
| `GraphOrphanNodes` | `eshu_dp_graph_orphan_nodes` | `node_label` |
| `ActiveGenerationsByAge` | `eshu_dp_active_generations` | `age_bucket` |
| `NVDCursorLagSeconds` | `eshu_dp_vulnerability_nvd_cursor_lag_seconds` | `source`, `transport` |
| `NVDFeedAgeSeconds` | `eshu_dp_vulnerability_nvd_feed_age_seconds` | `source` |
| (via `RecordGOMEMLIMIT`) | `eshu_dp_gomemlimit_bytes` | none |

### Span name constants

Defined in root `contract.go` plus the per-family files under `contract/`,
`contract/observability/`, and `contract/thirdparty/` described in
"Package layout" above. Use `telemetry.SpanXxx` rather than string literals;
new query routes such as hardcoded-secret investigation register their span
name in the owning family file, then add a `registerXxx` step (or extend an
existing one) in `registration.go`/`registration_steps.go` before handlers
use it. The full frozen, ordered list is accessible at runtime via
`SpanNames()` and is not duplicated here; each family file's doc comment says what it covers.

`SpanQueryVulnerabilitySuppressionMutation` uses
`SpanAttrVulnerabilitySuppressionMutationOutcome`
(`eshu.mutation.outcome`) with the closed values `created`, `unchanged`,
`rejected`, and `store_error`. The dimension is intentionally low-cardinality;
suppression ids, authors, anchors, and reasons must not be attached.

Work-item evidence query spans use bounded `SpanAttrWorkItemEvidence*` integer and boolean attributes for query count, result count, stale evidence, permission-hidden evidence, rejected unsafe payloads, unsupported link types, missing evidence, and page truncation.

Jira fetch spans use bounded integer attributes for page counts, emitted object counts, redactions, partial failures, rate limits, and stale windows.

Dependency spans: `SpanPostgresExec`, `SpanPostgresQuery`, `SpanNeo4jExecute`.

`SpanQuerySemanticEvidence` covers the opt-in semantic documentation
observation and code-hint list routes. The underlying Postgres read still emits
`SpanPostgresQuery` with `db.operation=list_semantic_evidence`, so operators can
separate semantic provenance inspection from deterministic documentation, code,
and graph-truth reads without adding a metric label.

### Log keys and phase constants

Core log keys (frozen in `contract.go`): `LogKeyScopeID`, `LogKeyScopeKind`,
`LogKeySourceSystem`, `LogKeyGenerationID`, `LogKeyCollectorKind`,
`LogKeyDomain`, `LogKeyPartitionKey`, `LogKeyRequestID`, `LogKeyFailureClass`,
`LogKeyRefreshSkipped`, `LogKeyPipelinePhase`, `LogKeyAcceptanceScopeID`,
`LogKeyAcceptanceUnitID`, `LogKeyAcceptanceSourceRunID`,
`LogKeyAcceptanceGenerationID`, `LogKeyAcceptanceStaleCount`,
`LogKeyResourceFingerprint`, `LogKeyResourceIdentityKind`, and
`LogKeyResourceType`.

File-group diagnostic keys (frozen in `logging.go`): `LogKeyFileGroupCallID`,
`LogKeyFileGroupAttempt`, `LogKeyFileGroupStatementIndex`,
`LogKeyFileGroupStatementCount`, `LogKeyFileGroupTemplateID`,
`LogKeyFileGroupRowCount`, `LogKeyFileGroupRunDuration`,
`LogKeyFileGroupConsumeDuration`, `LogKeyFileGroupOutcome`,
`LogKeyFileGroupAttempts`, `LogKeyFileGroupDuration`, and
`LogKeyFileGroupPostCallbackDuration`.

Semantic-extraction log keys (`LogKeySemanticExtractionStatus`,
`...SourceClass`, `...ProviderKind`, `...ProviderProfileClass`,
`...BudgetState`, `...BudgetReason`) are declared in
`contract/semantic_extraction.go` and appended by `registerSemanticExtraction`
in `registration_steps.go`. `LogKeys()` returns all three groups.

Drift-specific log keys (`contract.go`): `LogKeyDriftPriorConfigDepth`, `LogKeyDriftPriorConfigAddresses`, `LogKeyDriftStateOnlyAddresses`, and `LogKeyDriftAddressesPromoted` carry the prior-config walk summary emitted by `PostgresDriftEvidenceLoader`. `LogKeyDriftMultiElementPrefix`, `LogKeyDriftMultiElementCount`, and `LogKeyDriftMultiElementSource` flag the first-wins truncation policy applied to multi-element repeated nested blocks — emitted at debug level from `flattenStateAttributes` (`internal/storage/postgres/tfstate/drift_evidence_state_row.go:90`) and `walkBlockAttributes` (`internal/parser/hcl/terraform_resource_attributes.go:132`).

Pipeline phase constants (`logging.go`): `PhaseDiscovery`, `PhaseParsing`, `PhaseEmission`, `PhaseProjection`, `PhaseReduction`, `PhaseShared`, `PhaseQuery`, `PhaseServe`. Terraform catalog signals (`#12225`): `eshu_dp_terraform_catalog_declarations_projected_total`, `eshu_dp_terraform_catalog_query_duration_seconds`, and spans `query.terraform.providers` / `query.terraform.modules`. Ecosystem dependency graph signals (`#12675`): `eshu_dp_ecosystem_dependency_graph_duration_seconds` (`scope`, `outcome`) and `eshu_dp_ecosystem_dependency_graph_errors_total` (`scope`). Claim lease-loss & extension abort signals (`#12854`): `eshu_dp_workflow_claim_lease_lost_total` (`collector_kind`, `source_system`, `outcome`) and `eshu_dp_extension_execution_aborts_total` (`collector_kind`, `reason`). Maintenance-gate pauses (`#12922`): `eshu_dp_reducer_maintenance_gate_pauses_total` (`loop`, `reason` = `concurrency_limit` | `index_build` | `replay_lag` | `probe_error`) via `RecordMaintenanceGatePause`, which drops empty or unknown loops and reasons.

See [operational helpers and invariants](operations.md) for logger setup, attribute helpers, and runtime gotchas.
