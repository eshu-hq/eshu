// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

var orderedBootstrapDefinitionNamesLatest = []string{
	// Migration 291 (#9975) adds the five-expression partial index the
	// keyed winners resweep probe matches per dirty identifier.
	"fact_records_supply_chain_impact_winners_keyed_idx",
	// Migration 292 (#10512) adds the generation index backing the
	// retention row-count arm and intents DELETE.
	"shared_projection_intents_generation_idx",
	// Migration 293 (#10544) drops the triple-only package-lookup index
	// whose rows=1 cost tie kept the planner off the 291 keyed index.
	"drop_fact_records_supply_chain_impact_package_lookup_idx",
	// Migration 294 (#10525) adds the generation index backing the
	// retention work-items count arm and pre-delete lock. 293 went to
	// #10544, which rolled first, so this lane takes 294.
	"fact_work_items_generation_idx",
	// Migration 295 (#10566) seeds the synthetic advisory-groups
	// scope/generation anchor the coalesced projection rows re-home to.
	"advisory_groups_synthetic_scope",
	// Migration 296 (#10601 reopened) adds the resweep-maintained
	// collector-instance identity column on collector_evidence_summary.
	"collector_evidence_summary_instance_id",
	// Migration 297 (#10728) adds the per-run, per-year NVD baseline
	// resume checkpoints, separate from the window cursors.
	"vulnerability_nvd_baseline_checkpoints",
	// Migration 298 (#10768) adds the durable per-run NVD baseline trip
	// latch, so an open trip survives a coordinator restart.
	"vulnerability_nvd_baseline_trip_latches",
	// Migration 299 (#10767) adds the drain tally the NVD baseline trip
	// sampler reads inflow from, since the dirty log is drained on read.
	"supply_chain_impact_winners_dirty_tally",
	// Migration 300 (#10791) adds the open-items updated index the run-age
	// bound expiry candidate walk reads newest first; 299 went to #10767,
	// which rolled first.
	"workflow_items_open_updated_idx",
	// Migration 301 (#10809, #10810) adds the baseline resume CVE ID, the
	// seed generation stamp, and the chunk identity columns to the baseline
	// checkpoints. 300 is #10791's open work-items index.
	"vulnerability_nvd_baseline_resume_position",
	// Migration 302 (#10814) adds the pace streak to the NVD baseline trip
	// latch. 301 is #10809/#10810's resume position.
	"vulnerability_nvd_baseline_trip_latch_streak",
	// Migration 303 (#10827 R2) adds the dirty_version column the writer
	// upserts bump.
	"supply_chain_impact_winners_dirty_version",
	// Migration 304 (#10827 R2) collapses the append-only backlog to the
	// earliest mark per key.
	"supply_chain_impact_winners_dirty_dedup",
	// Migrations 305-306 (#10827 R2) add the partial unique indexes the
	// writer upserts target: the fact five-tuple and the scope pair.
	"supply_chain_impact_winners_dirty_log_fact_key_uniq",
	"supply_chain_impact_winners_dirty_log_scope_key_uniq",
	// Migrations 307-308 (#10827 R2) replace the 272 and 272a capture
	// trigger functions with key-ordered upserts. They land after the
	// indexes their ON CONFLICT clauses need.
	"supply_chain_impact_winners_dirty_capture_upsert",
	"supply_chain_impact_winners_scanner_capture_upsert",
	// Migration 309 (#10837 direction C) adds the shared staging queue the
	// capture owners plain-INSERT into: the table, its ordering sequence,
	// and its non-unique seq index. No unique index rides the hot path.
	"supply_chain_impact_winners_dirty_staging",
	// Migrations 310-311 (#10837 direction C) retarget the 272 and 272a
	// capture trigger functions to plain staging INSERTs, so no writer
	// touches the versioned log's conflict arbiter anymore.
	"supply_chain_impact_winners_staging_capture",
	"supply_chain_impact_winners_scanner_staging_capture",
	// Migration 312 (#10828) adds the per-year NVD baseline plan row the
	// admission transaction writes for each inserted baseline chunk. 311 is
	// #10837 direction C's scanner staging capture.
	"vulnerability_nvd_baseline_plans",
	// Migration 313 (#10874) sets per-leaf autovacuum reloptions on the
	// search-index terms leaves and documents table: catalog-only SET, no
	// rewrite, replay is a no-op.
	"search_index_terms_autovacuum_reloptions",
	// Migration 314 (#10947) adds the durable COALESCE-once first-shortfall
	// anchor for the code-call CALLS shortfall park bound.
	"shared_projection_intents_first_shortfall_at",
	// Migration 315 (#10875) adds the version-1 family/marker columns on
	// relationship_reference_candidate_keys plus the
	// security_alert_reconciliation_keys sidecar and its backfill marker.
	// 314 is #10947's shared-projection first-shortfall anchor.
	"relationship_lookup_keys",
	// Migration 316 (#10876) adds the reducer waiting set-aside: one row
	// per parked item keyed by waits-for kind+key, plain table plus two
	// indexes, no queue-table change. 315 is #10875's relationship
	// lookup keys.
	"reducer_waiting_items",
	// Migration 317 (#10878) adds the changed-evidence gate table for the
	// aws_cloud_runtime_drift reopen: one row per succeeded work item
	// carrying the ARN snapshot and fingerprint, mirroring #8283's 193.
	"aws_drift_reopen_fingerprints",
	// Migration 318 (#10878) adds the same gate for
	// container_image_identity: one row per succeeded work item carrying
	// the fleet identity epoch.
	"container_identity_reopen_epochs",
	// Migration 319 (#11021) adds the scope probe the 2e purge sweep needs
	// for parked waits of retired scopes.
	"reducer_waiting_items_scope_idx",
	// Migration 320 (#10878 follow-up) adds the audit clock to the drift
	// reopen fingerprints: last_audit_at per succeeded work item, NULL
	// meaning never audited and therefore due.
	"aws_drift_reopen_fingerprints_audit_clock",
	// Migration 321 (#10877) adds the workload and service-catalog reopen
	// fingerprint tables for the per-item read-set waits with late-arrival
	// restart. Renumbered 314→317→319→320 across base moves, then 320 to
	// 321 onto the base carrying 320_aws_drift_audit_clock.
	"corpus_narrow_fingerprints",
	// Migration 322 (#10879 phase 1) adds the reducer lease sidecar:
	// the fencing-triple mirror with fillfactor 70 and the per-stage
	// conflict unique. Main columns stay authoritative; no read switch.
	// 317/318 are taken by #11018, 319 by #11021, 320 by the #10878
	// audit-clock follow-up, 321 by #10877 (all merged), so this lane
	// takes 322/323.
	"fact_work_item_leases",
	// Migration 323 (#10879 phase 1) is the idempotent live-lease
	// backfill, split from 322 per #7961.
	"fact_work_item_leases_backfill",
	// Migration 324 (#10879 follow-up) reconciles backfill-raced mirror
	// rows with a locking anti-join; DML-only per #7961.
	"fact_work_item_leases_reconcile",
	// Migration 325 (#10671) adds the projector admission-wait counter
	// on fact_work_items so admission-timeout failures retry against
	// their own finite budget instead of the shared projection budget.
	"projector_admission_wait_attempts",
	// Migration 326 (#11081) deletes leftover reducer lease rows under the
	// claim-time liveness definition; DML-only per #7961.
	"fact_work_item_leases_11081_cleanup",
	// Migration 327 (#11082) adds the drive-from-fact partial index for
	// the code-import ownership load.
	"fact_records_package_ownership_active_idx",
	// Migration 328 (#11078) adds the GHSA-proxy bucket column to the
	// winners dirty tally so the NVD/GHSA inflow split stops reading
	// NOT_CHECKED.
	"supply_chain_impact_winners_dirty_tally_ghsa",
	// Migration 329 (#11117) adds the nullable winners contract version and
	// hash to the winners watermark row (renumbered from 328: #11078 owns 328).
	"supply_chain_impact_winners_contract",
	// Migration 330 (#11129) adds the captured_at btree on the winners
	// staging queue for the exact residual minimum.
	"supply_chain_impact_winners_dirty_staging_captured_at_idx",
	// Migration 331 (#10880 slice 1) adds the winner payload and
	// source_confidence to the canonical winners read model
	// (renumbered 325 to 331 at rebase: main owns 325-330).
	"supply_chain_impact_winners_payload",
	// Migration 332 (#10880 slice 1 follow-up) backfills the 331
	// columns for pre-existing winner rows, split per #7961
	// (renumbered 326 to 332 at rebase: main owns 325-330).
	"supply_chain_impact_winners_payload_backfill",
	// Migration 333 (#10882) adds the projector source-paced wait counter
	// so a per-source backpressure release refunds both attempt budgets
	// and never spends the admission budget (331 and 332 belong to the
	// winners payload migrations).
	"projector_source_paced_waits",
	// Migration 334 (#11182) adds the projector replay baseline on
	// fact_work_items and its two audit columns on fact_replay_events
	// (numbered 334: 333 is held by the #10882 lane).
	"fact_work_items_replay_attempt_baseline",
	// Migration 335 (#11131) adds the staged winners audit sweep's cursor
	// table (renumbered 331 to 335 at rebase: main owns 331-332 and 334;
	// 333 held by an unpushed lane).
	"supply_chain_impact_winners_audit_sweep",
	// Migrations 336-337 (#10643 PR 2) add the frozen foreign-member token
	// function and its concurrent GIN index for the key-range holder read
	// (numbered 336/337, the next free numbers after main's 333-335).
	"eshu_sci_foreign_member_tokens_v4",
	"fact_records_sci_foreign_member_tokens_v4_idx",
	// Migration 338 (#10880 PR-B1) adds the per-support table behind the
	// grant-scoped impact reads (333 to 337 are main's).
	"supply_chain_impact_finding_supports",
	// Migrations 339-342 (#11197) add the four holder-read indexes on the
	// per-support table, one concurrent build per file.
	"supply_chain_impact_finding_supports_cve_idx",
	"supply_chain_impact_finding_supports_advisory_idx",
	"supply_chain_impact_finding_supports_members_idx",
	"supply_chain_impact_finding_supports_tokens_idx",
	// Migrations 343-344 (#10880 PR-B2a) add the two partial indexes behind the
	// unscoped existence-filter reads of that table.
	"supply_chain_impact_finding_supports_precise_key_ordered_idx",
	"supply_chain_impact_finding_supports_image_ref_idx",
	// Migration 345 (#10880 PR-B2c) adds the partial package_id btree on the
	// supports table (339 to 342 are PR-B2b's, 343 and 344 PR-B2a's).
	"supply_chain_impact_supports_package_idx",
	// Migration 346 (#10880 PR-B2c) adds the partial (repository_id, fact_id) btree
	// on the supports table.
	"supply_chain_impact_supports_repository_fact_idx",
	// Migration 347 (#11376) adds the folded-ecosystem partial index
	// serving the package-keyed holder read's ecosystem arm, built
	// CONCURRENTLY like migrations 156 and 211.
	"fact_records_vuln_pkg_eco_scope_gen_active_idx",
	// Migration 348 (#10880 decision 6) adds the resumable verification cursor
	// to the supports backfill marker.
	"supply_chain_impact_finding_supports_backfill_verify_cursor",
	// Migration 349 (#11376) adds the single-expression extended
	// statistics object on the same folded ecosystem expression holding
	// the eco arm on its partial index (CREATE STATISTICS plus ANALYZE),
	// like migrations 283 and 290.
	"fact_records_vuln_pkg_eco_stats",
	// Migration 350 (#10880 PR-C1 a) adds the nullable stable_fact_key column to
	// the supports table (an ALTER, no new relation: this names its migration file).
	"supply_chain_impact_finding_supports_stable_fact_key",
	// Migration 351 (#10880 PR-C1 c) adds the retracted finding keys table the
	// recovery reads take over from tombstoned fact rows.
	"supply_chain_impact_retracted_finding_keys",
	// Migrations 352 and 353 (#10880 PR-C1 e) replace the winners dirty-capture
	// functions that read finding facts with supports-reading ones.
	"supply_chain_impact_winners_supports_scope_capture",
	"supply_chain_impact_winners_supports_scanner_capture",
	// Migration 354 (#10880 PR-C1 index set g) adds the keyed probe btree on
	// the supports table.
	"supply_chain_impact_supports_keyed_probe_idx",
	// Migration 355 (#10880 PR-C1) redefines the scope-delete capture over
	// finding facts and supports so a pre-backfill retirement still stages.
	"supply_chain_impact_winners_scope_capture_facts_and_supports",
	// Migration 356 (#10972) adds the stored-side identifier index for the
	// staged-audit single-scan range, built CONCURRENTLY.
	"supply_chain_impact_winners_canonical_ident_idx",
	// Migration 357 (#11031) adds the durable set-once first-seen stamp
	// table backing per-source publish-to-finding lag measurement.
	"supply_chain_impact_finding_first_seen",
	// Migration 358 (#10880 PR-C2 k) installs the reject trigger on fact_records for
	// the finding kind (a function and a trigger, no new relation).
	"supply_chain_impact_finding_fact_write_stop",
	// Migration 359 (#11466) adds the durable set-once-per-value
	// enrichment first-carry stamp table backing per-source
	// enrichment-arrival-to-rescore measurement.
	"supply_chain_impact_winners_enrichment_first_carry",
	// Migration 360 (#7584) adds the partial trigram GIN serving the
	// targeted anchor-scoped relationship fact load's lower(payload::text)
	// LIKE ANY predicate, built CONCURRENTLY.
	"fact_records_anchor_payload_trgm_idx",
	// Migration 361 (#11613) adds the holder freshness watermark columns
	// to the scope pass state (token, generation, evidence-complete), all
	// nullable with no default or backfill, so the reopen can compare the
	// origin token against the last proven pass instead of wall times.
	"supply_chain_impact_scope_pass_state_watermark",
	// Migration 362 (#9975 round 6) adds the key_presence bitmask column on
	// the supports table the triple-guarded keyed probe reads, NOT NULL
	// DEFAULT 0 (fail-closed until the key-presence fill completes).
	"supply_chain_impact_supports_key_presence",
	// Migration 363 (#9975 round 6) adds the covering btree for the
	// triple-guarded keyed probe on the plain supports columns, built
	// CONCURRENTLY (migration 354 stays for the pre-marker fallback probe).
	"supply_chain_impact_supports_keyed_triple_guard_idx",
	// Migration 364 (#11615) adds the nullable last_requeue_reason label on
	// the shared fact_work_items row, written inside every existing guarded
	// requeue UPDATE.
	"fact_work_items_last_requeue_reason",
	// Migration 365 (#11615) converges the 093 cross-scope ACK trigger to
	// stamp cross_scope_replay on the conversion it performs.
	"cross_scope_ack_trigger_requeue_reason",
	// Migration 366 (#11120 lane A) adds the covering winner btree for the
	// TOP-1-per-key keyed probe: the identifier prefix plus the complete
	// ranking order as key columns, built CONCURRENTLY (migrations 354 and
	// 363 stay for the pre-marker fallback and the chunked-full path).
	"supply_chain_impact_supports_covering_winner_idx",
	// Migration 367 (#11715) adds the typed extension_hosted and scan
	// interval projection of collector_instances.configuration and the
	// generated projection_current freshness flag.
	"collector_instances_projection",
	// Migration 368 (#11715) replaces reconcile_public_advisories_v1 in place
	// so it stores the Go-derived projection on public-advisory-owned rows.
	"scanner_public_advisory_projection",
	// Migration 369 (#11728) adds deferred_maintenance_reopen_owed, the
	// durable owed set of the bounded maintenance reopen wave.
	"deferred_maintenance_reopen_owed",
	// Migration 370 (#11370) adds the plain canonical-key btree the
	// identity-first explain's two canonical-key arms descend through, built
	// CONCURRENTLY.
	"supply_chain_impact_finding_supports_canonical_key_idx",
	// Migration 371 (#11119) adds the singleton persisted cursor of the
	// bounded full winners resweep (start, short batches, final stamp) and
	// the scope-mark set its start records.
	"supply_chain_impact_winners_full_sweep",
	// Migration 372 (#11800) scopes the SECURITY INVOKER public advisory
	// completion guard with a WHEN clause, so a non-completion status update
	// never enters it and needs no read on the registrations table.
	"scanner_public_advisory_completion_guard_when",
	// Migration 374 (#11743) adds the partial expression index on
	// sbom.component CPE 2.3 (part:vendor:product) keys for NVD-to-SBOM
	// arrival-order convergence (373 is held by #11492; gaps are tolerated).
	"fact_records_sbom_component_cpe_product_idx",
	// Migration 375 (#11492) adds the precomputed advisory catalog rollup read
	// model, package token index, reverse scope index, state row, append-only
	// dirty-scope queue, and capture triggers.
	"advisory_catalog_rollup",
	// Migrations 376-377 (#11492) add the canonical advisory_key and GHSA
	// advisory_norm partial expression indexes on fact_records serving
	// incremental rollup recomputation (RecomputeKeysQuery and
	// ExpandNormsFromActiveFactsSQL), each built CONCURRENTLY.
	"fact_records_vuln_advisory_key_active_idx",
	"fact_records_vuln_ghsa_norm_active_idx",
	// Migration 378 (#11512) adds the partial claimable-source btree on
	// fact_work_items backing source-backpressure consults, built CONCURRENTLY.
	"fact_work_items_reducer_claimable_source_idx",
	// Migration 379 (#11905, Refs #11867, #11120) retires the redundant 363
	// triple-guard index concurrently in favor of 366's covering_winner_idx.
	"drop_supply_chain_impact_supports_keyed_triple_guard_idx",
	// Migrations 380-381 (#10643) add the covering (cve_id/advisory_id,
	// scope_id, generation_id) partial btrees backing the WITH RECURSIVE
	// loose index scan holder reads, each built CONCURRENTLY.
	"supply_chain_impact_finding_supports_cve_scope_gen_idx",
	"supply_chain_impact_finding_supports_advisory_scope_gen_idx",
	// Migration 382 (#11920) adds semantic hash and targeted cross-scope
	// completion columns (metadata-only ADD COLUMN with fail-open defaults).
	"cross_scope_completion_semantic_targeting",
	// Migrations 383-390 (#11940) add 16-shard winners maintenance: the
	// deterministic 5-tuple hash function, shard_id columns, scanner capture
	// update, per-shard staging/dirty_log indexes, and the guarded scope-key
	// unique index redefinition.
	"supply_chain_impact_winners_sharding",
	"supply_chain_impact_winners_scanner_sharding_capture",
	"supply_chain_impact_winners_dirty_staging_shard_seq_idx",
	"supply_chain_impact_winners_dirty_staging_shard_captured_at_idx",
	"supply_chain_impact_winners_dirty_staging_scope_seq_idx",
	"supply_chain_impact_winners_dirty_log_shard_captured_seq_idx",
	"supply_chain_impact_winners_dirty_log_scope_shard_uniq_drop",
	"supply_chain_impact_winners_dirty_log_scope_shard_uniq",
	// Migrations 391-399 (#11937) retire nine verified zero-scan fact_records
	// indexes concurrently.
	"drop_fact_records_active_container_image_refs_idx",
	"drop_fact_records_supply_chain_impact_lookup_idx",
	"drop_fact_records_supply_chain_impact_status_lookup_idx",
	"drop_fact_records_supply_chain_impact_priority_lookup_idx",
	"drop_fact_records_supply_chain_impact_repository_lookup_idx",
	"drop_fact_records_supply_chain_impact_finding_id_idx",
	"drop_fact_records_supply_chain_impact_advisory_lookup_idx",
	"drop_fact_records_supply_chain_impact_group_members_idx",
	"drop_fact_records_sci_foreign_member_tokens_v4_idx",
	// Migrations 400-401 (#11937 Part 2) replace the changed_since orphan
	// anti-join poll with an AFTER DELETE statement trigger on ingestion_scopes
	// and a one-shot cleanup of pre-existing orphans.
	"changed_since_scope_delete_cleanup",
	"changed_since_orphan_cleanup",
	// Migrations 402-403 (#11937) add the per-generation retention row count
	// cache table and its scope_generations AFTER DELETE cleanup trigger.
	"generation_retention_row_count_cache",
	"generation_retention_row_count_cache_cleanup_trigger",
	// Migration 404 (#11938) adds nullable committed_lsn pg_lsn to
	// scope_generations for LSN-fenced standby read routing.
	"scope_generations_committed_lsn",
	// Migration 405 (#12011) adds the kind-partial covering index on
	// (scope_id, generation_id, fact_kind, fact_id) for repository_scope,
	// preventing force_generic_plan from flipping onto the unpartial
	// scope_generation_keyset index over monorepo file/code rows.
	"fact_records_supply_chain_impact_repo_scope_probe_idx",
	// Migration 406 (#12010) disables fastupdate on
	// fact_records_anchor_payload_trgm_idx so pending-list TOAST storms cannot
	// accumulate on trigram lookups.
	"fact_records_anchor_payload_trgm_fastupdate_off",
	// Migration 407 (#11942) adds argocd_manifest_scope_index and its
	// (generation_id, scope_id) cascade index for O(1) ArgoCD partition probes.
	"argocd_manifest_scope_index",
	// Migrations 408-414 (#11943 Stage 1) add catalog-only owner_scope_id
	// columns on supports and winners, the coalesced asset dirty-trigger table,
	// and concurrent partial owner_scope_id and legacy-scope indexes.
	"supply_chain_impact_finding_supports_owner_scope_col",
	"supply_chain_impact_canonical_winners_owner_scope_col",
	"supply_chain_impact_asset_dirty_triggers",
	"supply_chain_impact_finding_supports_owner_scope_idx",
	"supply_chain_impact_finding_supports_legacy_scope_idx",
	"supply_chain_impact_canonical_winners_owner_scope_idx",
	"supply_chain_impact_canonical_winners_legacy_scope_idx",
	// Migrations 415-416 (#11941) add materialized domain_readiness_gates,
	// its graph_projection_phase_state triggers, and its idempotent backfill.
	"domain_readiness_gates",
	"domain_readiness_gates_backfill",
	// Migration 417 (#12029) adds the partial index on fact_records
	// (scope_id, observed_at DESC, fact_id DESC) WHERE fact_kind =
	// 'terraform_state_warning' for the recent-warnings status query.
	"fact_records_terraform_state_warning_idx",
	// Migration 418 (#12031) adds the covering partial index on (scope_id,
	// generation_id, observed_at) for the identity epoch probe.
	"fact_records_identity_epoch_scope_gen_idx",
	// Migrations 419-420 (#11943 Stage 2A) add claim lease columns and the
	// concurrent claim index on supply_chain_impact_asset_dirty_triggers.
	"supply_chain_impact_asset_dirty_triggers_claim",
	"supply_chain_impact_asset_dirty_triggers_claim_idx",
	// Migrations 421-423 (#12019) add the relationship_reference_candidate_keys
	// backfill marker table, the concurrent partial pre-v2 pagination index, and
	// the concurrent partial v2 unconditional-markers covering index.
	"relationship_reference_candidate_keys_backfill_markers",
	"relationship_reference_candidate_keys_v0_idx",
	"relationship_reference_candidate_keys_unconditional_markers_idx",
	// Migration 424 (#12151) rewrites container_image_identity_current_support_facts_for
	// to anchor each v3 selector arm to existing container_image_identity_supports
	// indexes with early LIMIT stop and short-circuit legacy_candidates when no
	// active legacy rows exist.
	"container_image_identity_current_support_facts_index_anchored",
	// Migration 425 (#12152) adds the concurrent partial index on
	// container_image_identity_scope_state (last_set_id, scope_id) WHERE
	// last_set_id IS NOT NULL for unreferenced support-set GC anti-joins.
	"container_image_identity_scope_state_last_set_idx",
	// Migration 426 (#12104) widens advisory_catalog_rollup dirty-scope capture
	// functions to key on advisory fact kinds and existing rollup membership in
	// addition to scope_kind = 'vulnerability_intelligence'.
	"advisory_catalog_rollup_fact_kind_capture",
	// Migration 427 (#12160) adds the concurrent partial btree on
	// supply_chain_impact_finding_supports (subject_digest) WHERE
	// subject_digest <> '' backing the digest-keyed hidden-by-grant probe.
	"supply_chain_impact_finding_supports_subject_digest_idx",
	// Migration 428 (#12160) adds the concurrent partial btree on fact_records
	// (BTRIM(payload->>'cluster_id'), BTRIM(payload->>'namespace'), observed_at
	// DESC, fact_id DESC) for active kubernetes_live.namespace lookups.
	"fact_records_kubernetes_live_namespace_lookup_idx",
	// Migrations 429-433 (#11943 Stage 2B-1) add normalized catalog and asset
	// key index tables, resumable backfill state, concurrent partial winners
	// (cve_id, owner_scope_id) invalidation index, and concurrent partial
	// backfill/cutover-readiness indexes on dirty triggers and active reducer work.
	"vuln_catalog_index_tables",
	"asset_key_index_tables",
	"supply_chain_impact_winners_cve_owner_idx",
	"supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx",
	"fact_work_items_supply_chain_stage2b1_backfill_active_idx",
	// Migration 434 (#12217) adds config_state_drift_repo_reopen_fingerprints
	// referencing ingestion_scopes(scope_id) ON DELETE CASCADE.
	"config_state_drift_repo_reopen_fingerprints",
	// Migrations 435-440 (#11937 Part 1B) retire six verified zero-scan
	// non-unique fact_records indexes concurrently.
	"drop_fact_records_active_package_dependency_entity_idx",
	"drop_fact_records_work_item_external_link_url_idx",
	"drop_fact_records_container_image_identity_service_anchor_idx",
	"drop_fact_records_container_image_identity_source_repository_anchor_idx",
	"drop_fact_records_container_image_identity_workload_anchor_idx",
	"drop_fact_records_container_image_identity_repository_idx",
	// Migration 441 (#12219) adds the concurrent partial expression index
	// fact_records_terraform_state_resource_multicloud_identity_idx for GCP/Azure
	// active managed Terraform state lookups.
	"fact_records_terraform_state_resource_multicloud_identity_idx",
	// Migrations 442-445 (#12221) add the concurrent partial ECS tfstate
	// service-name index, immutable aws_resource target-key extractor function,
	// concurrent partial GIN index for cross-scope sibling target lookups, and
	// concurrent partial AWS sibling scope (account_id, region) index.
	"fact_records_terraform_state_ecs_service_name_idx",
	"eshu_aws_resource_target_keys_v1",
	"fact_records_aws_resource_target_keys_v1_idx",
	"ingestion_scopes_aws_account_region_idx",
	// Migration 446 (#12268) adds the concurrent partial index backing
	// latest_vulnerability_planner_runs in supply-chain readiness queries.
	"workflow_runs_vuln_intel_latest_idx",
	// Migration 447 (#12223) adds the concurrent partial trigram GIN index
	// graph_node_owner_cloud_resource_search_trgm_idx for cloud resource `q`
	// substring filtering.
	"cloud_resource_owner_search_trgm_idx",
	// Migration 448 (#12224) adds dns_records_current and its read/retract
	// indexes; migrations 449-450 widen the completion consumer partial index
	// to dns_record_materialization and drop v2 concurrently.
	"dns_records_current",
	"fact_work_items_cross_scope_source_v3_idx",
	"drop_fact_work_items_cross_scope_source_v2_idx",
	// Migration 451 (#12313) adds the concurrent composite B-tree index
	// supply_chain_impact_winners_repo_severity_priority_idx on
	// supply_chain_impact_canonical_winners.
	"supply_chain_impact_winners_repo_severity_priority_idx",
	// Migration 452 (#12225) adds terraform_provider_declarations and
	// terraform_module_declarations referencing ingestion_scopes(scope_id)
	// ON DELETE CASCADE with generation-leading indexes for explicit
	// PruneSupersededGenerations pruning.
	"terraform_catalog_declarations",
	// Migration 453 (#12308) adds the concurrent partial B-tree index
	// content_entities_config_kind_partial_idx for deployment config queries.
	"content_entities_config_kind_partial_idx",
	// Migrations 454-457 (#12307) add the immutable tfstate anchor-key extractor
	// function, its concurrent partial GIN index, the concurrent partial
	// managed-resource type B-tree index, and the concurrent partial
	// tag-observation keyset B-tree index backing CrossStackStore lookups.
	"eshu_tfstate_resource_anchor_keys_v1",
	"fact_records_tfstate_resource_anchor_keys_v1_idx",
	"fact_records_terraform_state_managed_type_idx",
	"fact_records_tfstate_tag_observation_keyset_idx",
	// Migrations 458-459 (#12310) add concurrent partial btrees on fact_records
	// for active SSM host application name/prefix and instance_id lookups.
	"fact_records_aws_ssm_host_app_name_lookup_idx",
	"fact_records_aws_ssm_host_instance_lookup_idx",
	// Migration 460 (#12222, PRRT_kwDOSU-uHM7AximS) adds the concurrent
	// composite keyset index dns_records_current_scope_keyset_idx on
	// dns_records_current (scope_id, normalized_record_name, record_type,
	// hosted_zone_id, record_uid).
	"dns_records_current_scope_keyset_idx",
	// Migration 461 (#12310 round 2) adds the instance-leading partial
	// expression index fact_records_ssm_host_instance_idx for the
	// cross-scope SSM host instance read.
	"fact_records_ssm_host_instance_idx",
	// Migration 462 (#12303) widens dns_records_current.provider CHECK to allow
	// 'cloudflare'.
	"dns_records_current_cloudflare_provider",
	// Migrations 463-465 (#12303) widen the completion consumer lookup index
	// to include cloudflare_resource_materialization, drop v3 concurrently, and
	// admit gcp_resource_materialization + cloudflare_resource_materialization as
	// cross-scope completion producers.
	"fact_work_items_cross_scope_source_v4_idx",
	"drop_fact_work_items_cross_scope_source_v3_idx",
	"cloudflare_cross_scope_completion_producers",
	// Migration 466 (#12230) adds the kubernetes_live_objects_current live
	// Kubernetes object read model and its browse, scope, and GIN indexes.
	"kubernetes_live_objects_current",
	// Migrations 467-468 (#12420) exclude AWS Secrets Manager and KMS ARN
	// references from eshu_secret_line_findings (bumping policy_version to 467)
	// and add the repository_content_coverage_summaries per-repository rollup.
	"content_file_secret_lines_arn_exclusion",
	"repository_content_coverage_summaries",
}
