// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

var orderedBootstrapDefinitionNamesEarly = []string{
	"ingestion_scopes",
	"scope_generations",
	"fact_records",
	"service_catalog_fact_record_indexes",
	"fact_record_sbom_attestation_indexes",
	"eshu_search_index",
	"eshu_search_vector_metadata",
	"eshu_search_vector_values",
	"content_store",
	"fact_work_items",
	"fact_work_item_audit",
	"semantic_extraction_jobs",
	"collector_generation_dead_letters",
	"governance_audit_events",
	"tenant_workspace_grants",
	"generation_retention_events",
	"scoped_api_tokens",
	"identity_subjects",
	"browser_sessions",
	"identity_oidc_login",
	"projection_decisions",
	"admission_decisions",
	"shared_projection_intents",
	"runtime_ingester_control",
	"relationship_tables",
	"shared_projection_acceptance",
	"graph_projection_phase_state",
	"graph_projection_phase_repair_queue",
	"workflow_control_plane",
	"workflow_coordinator_state",
	"deferred_maintenance_barriers",
	"iac_reachability",
	"webhook_refresh_triggers",
	"aws_pagination_checkpoints",
	"aws_scan_status",
	"aws_freshness_triggers",
	"graph_schema_applications",
	"vulnerability_source_states",
	"incident_freshness_triggers",
	"graph_endpoint_presence",
	"service_materialization_generations",
	"service_evidence_snapshots",
	"code_reachability",
	"function_summaries",
	"function_sources",
	"function_graph_ids",
	"admin_replay_requests",
	"value_flow_fixpoint_components",
	"supply_chain_impact_canonical_winners",
	"supply_chain_impact_winners_materialization",
	"content_entities_repo_entity_idx",
	"collector_evidence_summary",
	"eshu_search_index_terms_doc_idx",
	"drop_eshu_search_index_terms_lookup_idx",
	"drop_eshu_search_index_terms_doc_idx",
	"gcp_freshness_triggers",
	"partition_eshu_search_index_terms",
	"search_vector_build_materialization",
	"aws_gcp_freshness_claim_lease",
	"deferred_backfill_partition_memo",
	"dead_letter_poison_idx",
	"code_interproc_projected_edge",
	"code_taint_evidence_projected_node",
	"code_value_flow_backfill_state",
	"projected_source_edge",
	"drop_graph_projection_phase_state_lookup_idx",
	"drop_fact_records_stable_key_idx",
	"provider_config_sealed_secret",
	"identity_bootstrap_credential",
	"identity_sign_in_policy",
	"identity_local_credentials_must_change_password",
	"eshu_search_document_projection_state",
	"eshu_search_vector_scope_state",
	"graph_node_owner",
	"content_substring_index_state",
	"relationship_reference_candidate_keys",
	"relationship_family_candidate_index",
	"reducer_input_invalid_facts",
	"identity_token_metadata_display_label",
	"content_entity_name_trgm_index",
	"identity_github_login",
	"code_root_verdicts",
	"create_documentation_findings_read_idx",
	"create_documentation_findings_filter_idx",
	"iac_active_inventory_index",
	"drop_relationship_family_candidate_index_legacy",
	"cloud_resource_owner_page_index",
	"cloud_resource_owner_provider_page_index",
	"cloud_resource_owner_region_page_index",
	"cloud_resource_owner_account_page_index",
	"graph_node_owner_backfill_state",
	// Both indexes ship under migration prefix 075 (a duplicate-number merge
	// artifact from two independently-landed PRs). BootstrapDefinitions() sorts
	// by migration filename, so "075_fact_records_active_container_image_slsa_idx"
	// (f) deterministically precedes "075_kubernetes_live_pod_template_object_index"
	// (k). This mirror list must follow that same filename order.
	"fact_records_active_container_image_slsa_idx",
	"kubernetes_live_pod_template_object_index",
	// migration 076 (#5476 crossplane SATISFIED_BY cross-scope redrive state);
	// sorts after the 075_* pair by filename.
	"crossplane_satisfied_by_redrive_state",
	// migration 077 (#5490 K8sResource impact-trace candidate scan partial
	// covering index). It is the only 077 left: #6543 removed the identity
	// epoch pair that used to bracket it (a 076 DROP and a 077 CREATE of the
	// same index name, which rebuilt the index on every bootstrap) in favour of
	// migrations 105/106 below.
	"content_entities_k8s_select_partial_index",
	// migration 078 (#5429 CI/CD run cross-cycle watermark gap detection).
	"cicd_run_watermarks",
	// migrations 079/080 (#5747 current-runtime workload filtering).
	"supply_chain_runtime_filter_workload_index",
	"supply_chain_runtime_filter_entity_keys_index",
	// migration 081 (#5810 cross-scope CI bridge for DERIVED_FROM base-image
	// lineage): a dedicated partial index mirroring 075's SLSA precedent
	// rather than widening the drift-locked identity-epoch index.
	"fact_records_active_container_image_ci_idx",
	// migration 082 (#5810 P1 follow-up): the owner-scoped repository_id
	// lookup index that lets ListActiveContainerImageCIFacts push the
	// calling intent's owning repository into Postgres instead of loading
	// every active CI fact platform-wide and filtering in Go.
	"fact_records_active_container_image_ci_run_repository_idx",
	// migration 083 (#5465 operator suppression expiry read parity).
	"supply_chain_suppression_expiry",
	// migration 084 (#5465 bounded public finding-ID explanation lookup).
	"supply_chain_impact_finding_id_index",
	// migration 085 (#5465 failed suppression lineage retry lookup).
	"vulnerability_suppression_lineage_index",
	// migration 086 (#5469 indexed current runtime-image evidence lookup).
	"cloud_resource_owner_runtime_digest_index",
	// migration 087 (#5848 begin-before-mutate insert-admission watermark for
	// the aws_cloud_runtime_drift reducer writer). Numbered 087, not 086: #5469
	// landed on origin/main after this branch forked and claimed 086 for
	// cloud_resource_owner_runtime_digest_index above. This branch is rebased
	// onto that commit, so both numbers are live in the same tree.
	"aws_cloud_runtime_drift_write_admission",
	// migration 087 (#5854 ordered cross-scope OCI warning safety load).
	"fact_records_active_oci_warning_idx",
	// migration 088 (#5854 old-binary compatibility fence after identity-key cutover).
	"container_image_identity_cutover_guard",
	// migration 088 (#5848/#5837 round-3 review): fact_work_items.reopened_at,
	// a per-cycle readiness-defer anchor that ReopenSucceeded/ReplayDomain reset
	// alongside attempt_count, so a maintenance-triggered reopen gets a fresh
	// grace window instead of inheriting an already-elapsed one anchored on the
	// immutable created_at.
	"reducer_work_item_reopened_at",
	// migration 089 (#5875 P1, round-5 review): a Postgres sequence replacing
	// the host-wall-clock-derived aws_cloud_runtime_drift fencing token, so
	// cross-reducer-replica clock skew can no longer invert the admission
	// CAS's evidence-recency ordering.
	"aws_cloud_runtime_drift_fencing_token_sequence",
	// migration 090 (#5875 P2, round-6 review): the partial index migration
	// 089's own seed query needs, split into its own file because
	// CREATE INDEX CONCURRENTLY cannot share a multi-statement bootstrap file
	// with 089's CREATE SEQUENCE / seeding DO block (ApplyBootstrap sends each
	// file as one statement string; Postgres implicitly transaction-wraps a
	// multi-statement string, and CONCURRENTLY cannot run inside one).
	"fact_records_aws_cloud_runtime_drift_fencing_token_idx",
	// migration 091 (#5593 bounded index for the reducer's config-state-drift
	// catch-up sweep's recurring active state_snapshot scope scan). It was
	// numbered 091 rather than the then-next-available 087 because this branch
	// had already claimed 087-090; with both merged, the range is contiguous.
	"ingestion_scopes_active_state_snapshot_index",
	// migration 092 (#5740 anchor-free digest-v3 identity support store).
	"container_image_identity_support_store",
	"container_image_identity_support_current_view",
	"container_image_identity_current_facts_function",
	"container_image_identity_current_support_facts_function",
	// migration 093 (#5740 durable producer-completion fanout queue).
	"cross_scope_completion_queue",
	// migration 095 (#5740 quiet-upgrade producer replay seed).
	"cross_scope_completion_upgrade_seed",
	// migration 096 (#5827 one-time provenance edge identity rebuild seed).
	"provenance_edge_identity_upgrade_seed",
	// migration 097 (#5704 deterministic digest-v3 identity-strength fold).
	"container_image_identity_strength_precedence",
	// migration 098 (#5984 durable record of intents no edge write could route).
	"shared_projection_unroutable_intents",
	// migration 099 (#6154 keyset index so paging a generation seeks, not rescans).
	"fact_records_keyset_index",
	// migration 101 (#5167 four-column key so a walk step seeks the ACTIVE
	// consumer row instead of scanning every retained generation of a group).
	// There is no migration 100: it created the two-column index 101
	// supersedes, and untracked existing databases replay the directory once.
	// A create the next file drops would rebuild that index during that replay.
	// The create is gone; 102's drop alone converges the installs
	// that already built it.
	"code_reachability_entity_repository_scope_generation_idx",
	// migration 102 (#5167) drops that two-column index: its key is a strict
	// prefix of 101's, so keeping it only costs reducer write amplification.
	"drop_code_reachability_entity_repository_idx",
	// migration 103 (#6527) carries the cross-repo consumer-evidence page's
	// ORDER BY, so that read is answered in index order instead of ranking a
	// producer entity's whole consumer fan-in first. Its last two key columns
	// are a tiebreak, so rows equal on the ranking have one order in every plan.
	"code_reachability_entity_confidence_rank_idx",
	// migration 104 (#6540) backs the language entity page read's existence
	// gate: the uncorrelated EXISTS subquery seeks (language, entity_type)
	// instead of walking the whole path index on a zero-match filter.
	"content_entities_language_type_idx",
	// migration 105 (#6543) is the container-image identity epoch/load partial
	// index under a NEW name, carrying the predicate #5460 widened it to. It
	// replaces migrations 069 and 077, which created the same index NAME with
	// two different predicates around migration 076's drop of it, so every
	// bootstrap dropped the index and rebuilt it concurrently over fact_records.
	"fact_records_identity_epoch_idx_v2",
	// migration 106 (#6543) drops the legacy name that 105 supersedes. Nothing
	// creates that name any more, so the drop converges an install from an
	// earlier release once and is a no-op on every boot after it.
	"drop_fact_records_identity_epoch_idx_legacy",
	// migration 107 (#6540) carries the language/entity-type equality AND the
	// ORDER BY of the language content read, so a filter matching no rows is a
	// btree descent instead of an ordered walk of content_entities_path_idx to
	// the end. Migration 104's (language, entity_type) key is a strict PREFIX of
	// this one and is NOT taken by the planner under that ORDER BY ... LIMIT,
	// which is why both indexes exist rather than one superseding the other.
	"content_entities_language_type_path_idx",
	// migration 108 (#6738) gives active-generation liveness and recovery a
	// direct lookup of unfinished shared intents on a growing backlog.
	"shared_projection_generation_pending_index",
	"infra_resource_entities",
	// migration 110 (#6785) is the (scope_id, domain) readiness-wait ledger for
	// the commit-first CAN_PERFORM and USES waits.
	"reducer_readiness_waits",
	// migration 111 (#6835) carries the code-divergence fingerprint side
	// tables: one row per fingerprinted function plus one row per LSH band
	// for the #6837 band self-join. Numbered 111 because main merged the
	// #6785 readiness-waits migration as 110 first.
	"code_function_fingerprint",
	// migration 112 (#6785) admits the four value-flow refresh producer
	// domains to the completion CHECK and fallback trigger on installs that
	// already applied 093; guarded to converge once.
	"value_flow_refresh_producer_domains",
	// migration 113 (#6785) rebuilds the fanout consumer-intent lookup under
	// a NEW name with the predicate widened to code_value_flow_refresh. A
	// same-name drop+create would rebuild this index on every bootstrap
	// (no applied-migration ledger); 094's create is gone from the tree.
	"fact_work_items_cross_scope_source_v2_idx",
	// migration 114 (#6785) drops the legacy name 113 supersedes.
	"drop_fact_work_items_cross_scope_source_idx_legacy",
	// migration 115 (#6785) seeds the value-flow refresh singleton anchor:
	// scope eshu:global with one perpetually-active generation plus the
	// code_value_flow_refresh item, all ON CONFLICT DO NOTHING.
	"value_flow_refresh_global_seed",
	// migration 116 (#6785) publishes the vacuous canonical-nodes phase for
	// the eshu:global anchor: without it the global scope (no git facts,
	// never any) holds the canonical-code quiescence lane forever and the
	// golden drain never reaches terminal.
	"value_flow_refresh_global_canonical_phase",
	// migration 117 (#6837) adds the shingle-set column the reducer verifies
	// exact Jaccard over: sorted unique FNV-64a identities, NULL for
	// exact-only tiers and pre-#6837 rows. No index: reads go by entity_id.
	// Numbered 117 because main merged the #6785 value-flow refresh
	// migrations as 112-116 first.
	"code_function_fingerprint_shingles",
	// migration 118 (#6887) serves the generation-diff retract's global
	// live-check as a point lookup: a partial expression index on the
	// admission uid within the reducer_cloud_resource_identity /
	// non-tombstone slice. Numbered 118 because main merged the #6837
	// shingles migration as 117 first.
	"cloud_resource_retract_liveness_index",
	"cloud_resource_retract_liveness_stats",
}

var orderedBootstrapDefinitionNamesCurrent = []string{
	// Migrations 467-470 (#12419) add concurrent partial B-tree indexes for
	// cloud resource management_origin listing and raw_identity/ARN bridging.
	"graph_node_owner_cloud_resource_raw_identity_idx",
	"fact_records_cloud_resource_identity_origin_raw_idx",
	"fact_records_cloud_resource_identity_raw_idx",
	"graph_node_owner_cloud_resource_managed_origin_idx",
	// Migration 471 (#12232) adds the environment browse, node instance type,
	// per-cluster freshness, and name trigram read indexes.
	"kubernetes_live_objects_current_read_idx",
	// Migrations 472-473 (#12420) exclude AWS Secrets Manager and KMS ARN
	// references from eshu_secret_line_findings (bumping policy_version to 472)
	// and add the repository_content_coverage_summaries per-repository rollup.
	"content_file_secret_lines_arn_exclusion",
	"repository_content_coverage_summaries",
	// Migration 474 (#12235) adds observability_assets_current,
	// pagerduty_entities_current, and incidents_current read models.
	"observability_pagerduty_read_models",
	// Migration 475 (#12415) idempotently backfills repository_content_coverage_summaries
	// from pre-existing content_files and content_entities rows.
	"backfill_repository_content_coverage_summaries",
	// Migrations 476-477 (#12445) add the runtime-context exception partial
	// index and the active EPSS scan anchor for the supply-chain impact read.
	"fact_records_runtime_context_exception_idx",
	"fact_records_vulnerability_epss_active_scan_idx",
	// Migrations 478-479 (#12415) materialize the legacy fact_records arm of
	// container_image_identity_current_supports and add the covering partial
	// rollup index on supply_chain_impact_canonical_winners.
	"container_image_identity_current_supports_legacy_materialized",
	"supply_chain_impact_winners_rollup_cover_idx",
	// Migrations 480-481 (#12237) concurrently add fleet browse read indexes on incidents_current.
	"incidents_current_fleet_created_browse_idx",
	"incidents_current_provider_status_created_idx",
	// Migration 482 (#12454) adds cloud_vulnerability_posture_current,
	// cloud_vulnerability_snapshots, cloud_vulnerability_findings,
	// cloud_trusted_advisor_checks_current,
	// cloud_trusted_advisor_resources_current, and
	// cloud_account_metadata_current read models.
	"cloud_vulnerability_posture_read_models",
	// Migrations 483-484 (#12462) widen the cross-scope completion consumer
	// lookup index to include cloud_resource_ownership_correlation and drop v4
	// concurrently.
	"fact_work_items_cross_scope_source_v5_idx",
	"drop_fact_work_items_cross_scope_source_v4_idx",
	// Migrations 485-487 (#12444) add the build-time five-leg
	// cloud_resource_origin_inputs satellite and its concurrent match and
	// managed-origin indexes for fact-free management_origin reads.
	"cloud_resource_origin_inputs",
	"cloud_resource_origin_inputs_match_idx",
	"cloud_resource_origin_inputs_managed_idx",
	// Migration 488 (#12470) adds the not_before deferral column to aws_freshness_triggers.
	"aws_freshness_triggers_not_before",
	// Migrations 489-491 (#12533) add reference_tokens TEXT[] and sole-statement
	// concurrent pre-v3 btree + v3 GIN indexes on relationship_reference_candidate_keys.
	"relationship_reference_candidate_keys_reference_tokens",
	"relationship_reference_candidate_keys_pre_v3_idx",
	"relationship_reference_candidate_keys_tokens_gin_idx",
	// Migrations 492-494 (#12489) add the cloud resource list enrichment
	// drift-key indexes and the whole-table key expression statistics.
	"fact_records_multi_cloud_drift_uid_idx",
	"fact_records_aws_cloud_drift_arn_idx",
	"fact_records_cloud_resource_enrichment_key_stats",
	// Migration 495 (#12614) adds the secrets/IAM trust-chain expansion
	// partial index.
	"fact_records_secrets_iam_trust_chain_idx",
	// Migration 496 (#12701) adds the terraform_remote_state reader partial
	// index.
	"fact_records_terraform_remote_state_readers_idx",
	// Migration 497 (#12257) adds the sbom_components_current,
	// security_scanning_alerts_current, cicd_runs_current, and
	// cicd_deployments_current read models.
	"supply_chain_read_models",
	// Migration 498 (#12259) adds browse keyset indexes on the migration 497
	// scanning-alert and CI/CD run/deployment read models.
	"supply_chain_read_models_browse_indexes",
	// Migration 499 (#12774) adds nullable display_label and brand_preset
	// columns to identity_provider_configs.
	"identity_provider_configs_branding",
	// Migrations 500-500b (#12776) add the permanent setup_completed_at seal on
	// identity_bootstrap_credentials (DDL only) and idempotently backfill
	// pre-existing consumed rows (DML only per #7961).
	"identity_bootstrap_setup_completed_at",
	"identity_bootstrap_setup_completed_at_backfill",
	// Migration 501 (#12262) adds the work_items_current and
	// vault_inventory_current read models.
	"goal5_work_items_and_vault_inventory_current",
	// Migration 502 (#12262) adds the gcp_iam_bindings_current read model.
	"goal5_gcp_iam_bindings_current",
	// Migration 503 (#12263) adds the work_items_current external_links
	// containment index for the TRACKED_BY incident bridge.
	"work_items_current_external_links_gin",
	// Migrations 504-505 (#12264) add concurrent fleet-browse ordering and
	// components GIN indexes on work_items_current.
	"work_items_current_updated_browse_idx",
	"work_items_current_components_gin_idx",
	// Migration 506 (#11944 Stage 2B PR1) adds immutable fact_domain_family(TEXT),
	// nullable fact_records.domain_family, and NOT VALID CHECK constraint.
	"fact_records_domain_family_additive",
	// Migration 507 (#12857) adds the incident_finding_keys side table for
	// incident-to-cloud-security-finding correlation.
	"incident_finding_keys",
	// Migration 508 (#11944 Stage 2B PR2b) adds durable marker and DB-cursor
	// progress tables for online fact_records.domain_family backfill.
	"fact_records_domain_family_backfill_markers",
	// Migration 509 (#12858) adds aws_cloudtrail_activity_summary to fact_domain_family(TEXT).
	"fact_domain_family_cloudtrail_activity_summary",
	// Migration 510 (#11941 Wave 16A PR3) adds the partial concurrent index
	// over live NVD baseline reducer rows in fact_work_items.
	"fact_work_items_nvd_baseline_live_idx",
	// Migration 511 (#11944 Stage 2B PR3a) adds the composite unique index
	// over fact_records (domain_family, fact_id), built CONCURRENTLY.
	"fact_records_domain_family_fact_id_uniq",
	// Migration 512 (#11944 Stage 2B PR3a) validates
	// fact_records_domain_family_matches_kind_chk (SHARE UPDATE EXCLUSIVE).
	"fact_records_domain_family_matches_kind_validate",
	// Migration 513 (#11944 Stage 2B Pre-PR4) replaces 088's two
	// transition-table statement triggers on fact_records with one
	// partition-compatible FOR EACH ROW WHEN trigger (metadata-only).
	"fact_records_container_image_identity_row_guard",
	// Migration 514 (#11944 Stage 2B P0 hotfix) drops 511's composite
	// unique index over fact_records (domain_family, fact_id),
	// CONCURRENTLY, restoring fact_records_pkey as the sole unique arbiter.
	"drop_fact_records_domain_family_fact_id_uniq",
	// Migration 515 (#11944 Stage 2B PR3) adds the named NOT NULL
	// constraint fact_records_domain_family_not_null NOT VALID
	// (metadata-only; new NULL writes fail closed with 23502).
	"fact_records_domain_family_not_null_not_valid",
	// Migration 516 (#11944 Stage 2B PR3) validates
	// fact_records_domain_family_not_null in a separate committed
	// transaction (SHARE UPDATE EXCLUSIVE only).
	"fact_records_domain_family_not_null_validate",
	// Migration 517 (#11944 Stage 2B PR4a part 2) stages the shadow
	// LIST-partition parent with exactly the 8 fixed leaves (no DEFAULT),
	// the backfill markers/progress/delta side tables, and the SECURITY
	// DEFINER delta-capture function; pure DDL, no-op post-cutover.
	"fact_records_partition_shadow",
	// Migration 517b (#11944 Stage 2B PR4a part 2) attaches the guarded
	// CREATE TRIGGER firing 517's capture function (split the way 516
	// split from 515 for the lock-shape gate); pure DDL, no-op
	// post-cutover.
	"fact_records_partition_delta_trigger",
	// Migrations 519-521 add the singleton
	// collector_evidence_summary_materialization watermark table, set
	// collector_evidence_summary fillfactor = 70, and concurrently drop
	// the redundant prefix index collector_evidence_summary_scope_gen_idx.
	"collector_evidence_summary_materialization",
	"collector_evidence_summary_fillfactor",
	"drop_collector_evidence_summary_scope_gen_idx",
	// Migration 522 (#12926) adds dependency statistics on the
	// shared_projection_intents run key and ANALYZEs the table.
	"shared_projection_intents_acceptance_stats",
	// Migration 523 (#12925) adds the singleton full-resweep watermark table
	// collector_evidence_summary_full_materialization.
	"collector_evidence_summary_full_materialization",
	// Migration 523b (#12940) replaces the five fact_records row trigger
	// functions that reject or dirty-mark a pure NULL -> non-NULL
	// domain_family backfill UPDATE; function replacement only, ordered
	// before the never-deferred 524 so a mid-backfill bootstrap applies it.
	"fact_records_stop_write_triggers_allow_domain_family_backfill",
	// Migration 524 (#11944 Stage 2B PR4b) is the atomic LIST-partition
	// cutover promoting 517's shadow to live fact_records; pure DDL,
	// no-op post-cutover.
	"fact_records_partition_cutover",
	// Migrations 525-526 (#12975) add the source-only partial trigram GIN
	// indexes for unscoped content search, each one sole concurrent build.
	"content_files_source_content_lower_trgm_idx",
	"content_entities_source_non_lockfile_trgm_idx",
	// Migrations 527-528 (#12976) add partial GIN and trigram indexes on
	// graph_node_owner.winning_row->'attributes' for CloudResource attribute
	// and prefix filtering, each one sole concurrent build.
	"graph_node_owner_cloud_resource_attrs_gin_idx",
	"graph_node_owner_cloud_resource_attrs_trgm_idx",
	// Migration 529 (#12918 PR 3, Stage 5 of #11935) drops the retired
	// fact_work_item_leases table and obsolete rolling-upgrade triggers and
	// functions (088, 096 x3).
	"drop_fact_work_item_leases_and_obsolete_triggers",
	// Migration 530 (#12920) recreates
	// container_image_identity_current_supports with the
	// domain_family = 'reducer_derived' pruning predicate in its legacy
	// arm (478 text plus one predicate, security_invoker preserved).
	"container_image_identity_current_supports_domain_family",
	// Migration 531 (#12920, post-soak) drops the #11944 cutover
	// scaffolding (delta side tables, capture function, shadow and
	// rollback objects, staging schemas) behind a fail-closed
	// partitioned guard; pure DDL, idempotent.
	"drop_fact_records_partition_cutover_scaffolding",
	// Migrations 532a-532k (#12920 Stage 5 of #11935) concurrently retire the
	// 6 write-stopped supply_chain_impact / container_image_identity indexes,
	// the 2 unblocked kubernetes_live indexes, and the post-524 split
	// anchor_payload_trgm_idx leaves (plus defensive unsplit name).
	"drop_fact_records_supply_chain_impact_active_scan_idx",
	"drop_fact_records_supply_chain_impact_winners_keyed_idx",
	"drop_fact_records_container_image_identity_digest_idx",
	"drop_fact_records_container_image_identity_ref_idx",
	"drop_fact_records_container_image_identity_outcome_idx",
	"drop_fact_records_container_image_identity_legacy_cleanup_idx",
	"drop_fact_records_kubernetes_live_pod_template_object_idx",
	"drop_fact_records_kubernetes_live_namespace_lookup_idx",
	"drop_fact_records_anchor_payload_trgm_idx_code",
	"drop_fact_records_anchor_payload_trgm_idx_cloud_infra",
	"drop_fact_records_anchor_payload_trgm_idx",
	// Migration 533 (#12822) adds the STORED generated envelope_present
	// column so the login role needs no SELECT (sealed_credential).
	"identity_bootstrap_envelope_present",
	// Migration 534 (#12785) adds security_scanning_alert_coverage_current.
	"security_scanning_alert_coverage_current",
	// Migration 535 (#12248) adds config_state_drift_repo_reopen_pending,
	// the durable pending-marker table for failed KindRepository config_state_drift
	// reopen triggers.
	"config_state_drift_repo_reopen_pending",
	// Migration 536 (#12770) adds scope_retirements tombstones for standalone
	// non-repository collector scopes.
	"scope_retirements",
	// Migrations 537-539 (#12366) add the typed known_exploited column,
	// build covering_winner_v2_idx for the KEV-first TOP-1 probe, and drop
	// migration 366's v1 covering index net-zero.
	"supply_chain_impact_supports_known_exploited",
	"supply_chain_impact_supports_covering_winner_v2_idx",
	"drop_supply_chain_impact_supports_covering_winner_idx",
	"infra_resource_entities_fence_unbackfilled_repos",
	// Migration 541 (#11184) replaces enforce_cross_scope_required_replay()
	// so the 365 cross-scope ACK trigger resets replay_attempt_baseline
	// alongside attempt_count.
	"cross_scope_ack_trigger_reset_replay_baseline",
	// Migration 542 (#13065) extends fact_domain_family(TEXT) with
	// security_alert.scanning_coverage -> supply_chain.
	"fact_domain_family_security_alert_scanning_coverage",
	// Migration 543 (#11159) adds the leading dead_letter arm so a flagged
	// unsafe dead letter keeps cross_scope_replay_required.
	"cross_scope_ack_trigger_preserve_dead_letter",
	// Migration 544 (#9071) adds the concurrent partial index on
	// ingestion_scopes ((payload->>'instance_id'), scope_id) for active
	// security-alert scope retirement reads.
	"ingestion_scopes_security_alert_active_idx",
	// Migration 545 (#12921 Wave 4) drops the retired
	// supply_chain_impact_winners_audit_sweep and
	// supply_chain_impact_finding_supports_dirty tables, the two 338
	// fact_records dirty triggers, and their mark-dirty function.
	"drop_retired_supply_chain_impact_audit_and_supports_dirty",
	// Migration 546 (#10825) adds the concurrent partial covering index
	// relationship_generations_active_generation_idx on
	// relationship_generations (generation_id, scope) WHERE status = 'active'
	// for active-generation resolved_relationships joins.
	"relationship_generations_active_idx",
	// Migrations 547-548 (#11941) add the concurrent partial
	// active-queue indexes on fact_work_items for active_reducer_work
	// and live_fence_keys.
	"fact_work_items_reducer_active_claim_idx",
	"fact_work_items_reducer_live_fence_idx",
	// Migration 549 (#11941) adds the concurrent covering
	// (active_generation_id) INCLUDE (scope_id) partial index on
	// ingestion_scopes for the stale gate's active-scope read.
	"ingestion_scopes_active_gen_scope_cover_idx",
	// Migration 550 (#11941) concurrently drops the superseded
	// fact_work_items_reducer_conflict_claim_idx from 005.
	"drop_fact_work_items_reducer_conflict_claim_idx",
	// Migration 551 (#10829) adds the single-writer operator pause/resume
	// controls table for NVD baseline runs.
	"vulnerability_nvd_baseline_controls",
	// Migration 552 (#10822 S1) adds the repository retirement runner claim
	// columns (fenced_at, lease_epoch, takeover_at, plan_hash).
	"repository_retirement_runner_claim",
	// Migration 553 (#13189) adds nullable stamp-time enrichment anchor columns
	// to supply_chain_impact_winners_enrichment_first_carry.
	"supply_chain_impact_winners_enrichment_first_carry_anchor",
	// Migrations 554a/554b (#13294, split per #7961) add
	// scanner_image_target_attempts.run_id and the split claim-plane (ADR-0001)
	// scanner authority/epoch/attempt entrypoints.
	"scanner_attempt_run_id",
	"scanner_workflow_v1_authority",
	// Migrations 555a/555b (#13319, split per #7961) add
	// scanner_image_target_attempts.scan_generation_id and split claim-plane
	// (ADR-0001) producer start/publish v2 and worker
	// authorize_scanner_attempt_v2 / record_scanner_scan_result_v1 entrypoints.
	"scanner_attempt_scan_generation_id",
	"scanner_worker_producer_v2",
	// Migration 556 adds collector_scope_cursors, the generic CAS-fenced
	// per-scope cursor table for non-Git satellite collectors.
	"collector_scope_cursors",
	// Migration 557 adds crossplane_composition_targets, the per-scope
	// CrossplaneComposition target-key side table for cross-scope XRD redrive.
	"crossplane_composition_targets",
	// Migration 558 (#13488) adds kubernetes_live_object_ownership_current,
	// the reducer-derived owning-repository side table for live Kubernetes
	// objects.
	"kubernetes_live_object_ownership_current",
	// Migration 559 drops the four retired webhook trigger tables
	// (aws/gcp/incident freshness + cicd actions deliveries) after the
	// ingester-hosted intake replaced the retired webhook-intake drain.
	"drop_retired_webhook_trigger_tables",
}

var orderedBootstrapDefinitionNames = append(
	append(
		append(orderedBootstrapDefinitionNamesEarly, orderedBootstrapDefinitionNamesLate...),
		orderedBootstrapDefinitionNamesLatest...,
	),
	orderedBootstrapDefinitionNamesCurrent...,
)
