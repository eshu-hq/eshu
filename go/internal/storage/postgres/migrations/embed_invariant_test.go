// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strconv"
	"strings"
	"testing"
)

// goldenBootstrapDefinitionsDigest pins BootstrapDefinitions(). It is sha256
// over "Name|Path|sha256(SQL)\n" per definition, in BootstrapDefinitions()
// order. The migration tracker keys applied migrations by path + variant +
// checksum_sha256 (schema_bootstrap_lock.go), so any drift here means an
// existing deployment's bootstrap would try to re-apply or diverge on
// already-applied migrations. A change to this constant must be justified by
// an intentional migration edit, never by a refactor alone.
//
// #7002: this value was last updated to 093_cross_scope_completion_queue.sql
// being restored to its originally shipped bytes (checksum
// c95cae2762bd4d0d42da4720eb0ad5545d2d032914bded15a65ab01acb92ce42). #6785
// and #6923 had edited that file in place instead of shipping a new guarded
// migration, which is exactly the mistake this golden digest exists to catch
// -- see README.md and checksum_alias.go. #7007 then added
// 121_fact_records_content_entity_dependency_variable_repo_idx.sql; #7126 added
// 122_fact_records_documentation_source_only_idx.sql and
// 123_fact_records_story_support_kinds_idx.sql and
// 124_fact_records_documentation_semantic_target_refs_idx.sql, #6679 added
// 125_shared_projection_acceptance_generation_key.sql, and #6475 added
// 126-129 (the service materialization lineage scope column, its backfill,
// and the rescoped active-service index); #7115 added
// 130_projector_scope_claim_fences.sql; #7237 added
// 131_fact_records_semantic_code_hint_order_idx.sql and
// 132_content_entities_repo_path_start_idx.sql; #7242 added
// 133_repository_entry_points_index.sql; #7033 added the path GIN and
// lifecycle validator as migrations 134-135; #7127 added
// 136_changed_since_link_ledger.sql; #7248 added
// 137_content_files_repo_path_pattern_idx.sql; #7125 adds
// 138_content_file_secret_lines.sql; #7088 adds package-consumption identity
// and readiness indexes in migrations 139-144; #7242 adds
// 145_fact_records_workload_names_scope_idx.sql; #7279 adds the retention key
// indexes as 146_fact_records_content_entity_key_idx.sql and
// 147_fact_records_file_key_idx.sql; #7319 adds
// 148_scope_generations_delta_baseline_commit_sha.sql; #7389 adds
// 149_scope_generations_projection_write_started_at.sql and
// 150_scope_generations_fillfactor.sql; #7254 adds
// 151_code_fingerprint_band_entity_idx.sql; #7138 adds
// 152_fact_records_story_support_link_repo_idx.sql; #7154 adds
// 153_fact_records_os_package_purl_prefix_idx.sql; #7142 adds
// 154_supply_chain_impact_write_admission.sql; #7464 adds
// 155_fact_records_story_support_issue_idx.sql; #7419 adds
// 156_graph_projection_phase_state_generation_idx.sql; #7088 adds
// 159_fact_records_content_entity_dependency_legacy_gap_repo_idx.sql; #7584 adds
// 160_activation_obligations.sql; #7009 adds 161_status_summary_snapshots.sql;
// #7620 adds 162_repository_reindex_requests.sql; #7635 adds
// 163_producer_activation_obligations.sql; #7729 adds
// 164_content_entities_repo_language_type_idx.sql; #7166 adds
// 165_phase_state_quiescence_gate_stats.sql; #7625 adds
// 166_repository_selection_observations.sql; #7799 adds
// 167_unroutable_intents_generation_idx.sql; #7777 adds
// 168_webhook_refresh_triggers_claim_fencing.sql; #7760 adds
// 169_content_files_generation_id.sql; #7126 adds
// 170_config_artifact_read_model.sql; #7728 adds
// 171_drop_content_files_language_repo_idx.sql,
// 172_content_files_language_covering_idx.sql, and
// 173_content_files_language_covering_idx_vacuum.sql; #7735 adds
// 174_content_entities_repo_language_type_path_idx.sql; #7727 adds
// 175_eshu_search_index_documents_bm25_posting_idx.sql; #7975 adds
// 176_content_files_content_lower.sql and
// 177_content_files_content_lower_trgm_index.sql; #7765 adds
// 178_repository_selection_observations_gitlab_group.sql; #7929 adds
// 179_shared_projection_intents_acceptance_completed_idx.sql; #7666 adds
// 180_fact_records_terraform_state_resource_arn_idx.sql; #7663 adds
// 181_fact_records_package_manifest_consumption_backfill_idx.sql; #7420 adds
// 182_package_manifest_consumption_keys_partition_idx.sql and
// 183_package_registry_identity_keys_partition_idx.sql; #7926 adds
// 184_workflow_claims_failure_classification.sql and
// 185_workflow_work_items_failure_classification.sql; #8155 adds
// 186_content_files_version_fence.sql and
// 187_config_artifact_content_versions_seed.sql; #7420 adds
// 188_relationship_reference_candidate_keys_drop_fact_fk.sql,
// 189_package_manifest_consumption_keys_drop_fact_fk.sql and
// 190_package_registry_identity_keys_drop_fact_fk.sql; #7427 adds
// 191_eshu_search_index_terms_drop_generation_fk.sql; #8283 adds
// 193_deployable_unit_reopen_fingerprints.sql (numbered 193 while open PRs held
// 191-192; sequence gaps are tolerated); #7098 slice D-read adds
// 194_fact_records_changed_since_live_keys_idx.sql and
// 195_fact_records_changed_since_tombstone_keys_idx.sql, and slice B adds
// 196_fact_records_documentation_collected_target_refs_idx.sql (numbered 196
// while the slice-D PR holds 194-195; gaps are tolerated); #8316 adds
// 198_deployable_unit_gap_admitted_anchor_idx.sql (numbered 198: main landed
// its own 194/195/196/197 while this branch held 194, then 196, then 197;
// sequence gaps are tolerated); #8454 adds
// 199_repository_selection_observation_classification.sql; #7840 adds
// 200_repository_selectors.sql; #8469 adds
// 201_workflow_work_items_claim_class_columns.sql (DDL only),
// 202_workflow_work_items_fair_claim_idx.sql,
// 203_workflow_work_items_claim_order_idx_drop.sql and
// 204_workflow_work_items_claim_class_backfill.sql (the split 201's DML
// half: no file holds a table lock through bulk DML, #7961; the lane's own
// step-1 200_workflow_work_items_claim_order_idx.sql create is gone under
// the 101/102 shape, so the lane holds no 200 of its own; main's 200 is
// #7840's repository_selectors above; gaps are tolerated); #8469 revises
// unshipped 204 in-lane with the empty-class sink pass (owner P2: blank
// class segments sink to 4 instead of floating at the 201 default 0);
// #8470 adds 205_workflow_claim_pacing.sql (claim-pacing latch table, DDL
// only: latch rows appear through runtime upserts, no backfill).
// #8471 adds 206_component_quota_windows.sql (renumbered from 205: base took
// 205 for claim pacing; DDL only, usage rows created lazily by the grant
// upsert, so no backfill half exists).
// #7766 adds 207_repository_retirements.sql (retirement tombstone marker
// table plus its open-row, runnable, scope, and idempotency indexes).
// #8659 adds 208_repository_retirement_graph_capture.sql (graph_repo_root
// plus graph_scope_ids capture columns for the 2c graph retraction) and
// 209_partition_lease_claimed_at.sql (claim epoch for the 2b' barrier).
// #8780 adds 210_scope_generations_delta_union_base_commit_sha.sql (the
// union-base commit a cumulative delta was diffed from; catalog-only column).
// #8803 adds 211_workflow_work_items_failed_terminal_instance_idx.sql (the
// partial failed_terminal index for the collector terminal-failure read).
// #8835 adds the five unshipped supply runtime fallback indexes as 212–216.
// #8880 adds 217-229, the supply-chain impact active-evidence anchors
// (one CREATE INDEX CONCURRENTLY per file).
// #8943 adds 230_security_alert_target_read_states.sql (the collector-owned
// org read state and its unread-repository child rows; DDL only).
// #8830 adds 231_collector_terminal_failure_acknowledgements.sql (operator
// acknowledgement rows for the collector terminal-failure read; DDL only, rows
// are written by the admin acknowledge route, so no backfill half exists).
// #8946 adds 232_security_alert_fanout_cursor.sql (three nullable text columns
// on that read-state row; DDL only, no backfill).
// #8840 adds 233_workflow_work_items_security_alert_scope_updated_idx.sql (the
// partial latest-work-item-per-scope index for the security-alert collection
// read; the full-index 230 draft was renumbered off main's 230-232,
// and the comment figures re-aligned with the measurements).
// #8833 adds 234_content_file_secret_lines_policy_version.sql (one ALTER TABLE
// on the one-row state table) and 235_content_file_secret_lines_marker_policy.sql
// (the detector's marker arm and extras, plus a conditional one-row state
// UPDATE; ruling-3).
// #9146 adds 236_cicd_actions_deliveries.sql: fenced delivery claim groups.
// #8950 adds 237_content_files_fillfactor.sql (the rollout writer's HOT
// headroom: ALTER TABLE content_files SET fillfactor 50, catalog-only,
// single statement).
// #9379 adds 238_incident_freshness_claim_lease.sql (the incident freshness
// claim_expires_at lease, claim_fencing_token fencing column, and
// stale-claim reap index; DDL half) and
// 239_incident_freshness_claim_lease_backfill.sql (the claimed-row backfill;
// DML half, #7961 split). #9307 adds 242_ecs_runtime_service_arn_index.sql
// and 244_ecs_runtime_task_scope_index.sql as separate concurrent ECS
// service/task read index migrations so populated fact writers can proceed
// (numbered 242/244: main owns 240/241 for #9474 and 243 for #9227; sequence
// gaps are tolerated).
// #9227 adds 243_vulnerability_source_state_packages.sql: the package keys a
// derived vulnerability source target queried, joined by readiness.
// #9474 adds 240_fact_records_vulnerability_active_package_lookup_v2_idx.sql
// and 241_fact_records_vulnerability_active_purl_lookup_v2_idx.sql: the
// five-kind package_id/purl partial indexes for the split advisory-evidence
// package legs (one CREATE INDEX CONCURRENTLY per file); re-pinned after the
// bundled-statement guard fix reworded a comment naming CONCURRENTLY
// (no semantic change to either migration).
// #9320 adds 245_shared_projection_intent_reopened_at.sql (catalog-only
// nullable reopen marker for reopen-aware shared-projection backlog age)
// and 246_shared_projection_intents_domain_pending_age_idx.sql (the partial
// covering index that keeps that backlog aggregate an Index Only Scan; one
// CREATE INDEX CONCURRENTLY). It follows 244 (#9307), the highest number
// on main; gaps are tolerated, shared sequence numbers are not.
// #9568 adds 247_fact_records_manifest_dependency_folded_entity_index.sql
// (the partial expression index that serves the folded entity_name prefilter
// for registry-cased manifest rows; one CREATE INDEX CONCURRENTLY).
// #9299 adds 240a-265 (242a/243a/244a/245a/246a/247a for the slots main took):
// the scanner running-image targets block. The 240-247 slots were already
// taken by main, so the lane keeps the letter-suffixed sequence precedent
// (skipped by the unique-sequence guard, ordered by path sort); SQL content
// is byte-identical to the lane's pre-rebase files.
// #9805 adds 272_supply_chain_impact_winners_dirty_log.sql (the winners dirty
// log and the pointer and delete triggers on ingestion_scopes) and the
// public-only 272a_scanner_winners_dirty_capture.sql (the capture triggers on
// the two scanner tables).
// #9299 splits 241a's authority-epoch backfill into 241b (the five
// INSERT ... SELECT seeds; DML half, #7961 split).
// #9776 adds 271_owned_target_slot_progress.sql (DDL only: the persisted
// least-recently-planned slot progress table and its oldest-slot index). 270 is
// held by another lane's unmerged migration, so this lane took the next number.
// #9376 adds 270_generation_commit_fences.sql (DDL only: the claim-plane
// commit fence table), which sorts and applies before 271.
// #9859 adds 274_fact_records_os_package_source_purl_prefix_idx.sql (the
// expression index serving the narrowed read's UNION source arm: the
// version-stripped purl prefix with its last segment replaced by
// source_package; one CREATE INDEX CONCURRENTLY).
// #9971 adds 275_vulnerability_nvd_window_cursor.sql (DDL only: the
// per-instance NVD rolling cursor advanced in the generation commit
// transaction).
// #8875 round 2 S1 adds
// 276_fact_records_terraform_backends_outer_leg_idx.sql (the partial
// index serving the canonical terraform-backends reader's outer leg;
// one CREATE INDEX CONCURRENTLY).
// #9879 adds 277_vulnerability_target_refresh_progress.sql (DDL only: the
// per-target refresh progress table the coordinator paces configured
// targets from).
// #9777 step 2 adds 278_owned_target_replan.sql (DDL only: the
// change-driven replan queue and its commit watermark).
// #9975 adds 279_fact_records_autovacuum_reloptions.sql (catalog-only ALTER
// that sets the fact_records autovacuum and insert scale factors; one
// statement). 276 is #8875's terraform-backends outer-leg index, which landed
// on main first, and 278 is #9777 step 2's owned-target replan queue, so this
// lane took 279. Gaps are tolerated.
// #10005 adds 280_fact_records_crossplane_xrd_entity_idx.sql (the partial
// index serving the Crossplane SATISFIED_BY XRD read and its derived
// delta-base read; one CREATE INDEX CONCURRENTLY). Main's #9975 took 279 on
// rebase, so this lane takes 280, the next free slot; the autovacuum file
// still applies first.
// #10135 adds 281_fact_records_os_package_fleet_release_idx.sql and
// 282_fact_records_os_package_fleet_release_source_idx.sql (the two partial
// expression indexes serving the readiness fleet probe's binary-name and
// source_package arms; one CREATE INDEX CONCURRENTLY each).
// #10050 adds 283_fact_records_vulnerability_cve_id_stats.sql (the
// single-expression extended-statistics object on (payload->>'cve_id')
// holding the CVE key probes on their partial index; CREATE STATISTICS plus
// ANALYZE, no index).
// #10389 adds 284_supply_chain_impact_scope_pass_state.sql (the durable
// per-scope supply-chain impact pass state behind the day-stuck-partial
// status degraded reason; one CREATE TABLE, no index).
// #10389 adds 285_supply_chain_impact_scope_pass_state_contract.sql (the
// reviewed pass-state contract as object comments; catalog-only).
// #10037 adds 286_vulnerability_ghsa_window_cursors.sql (the per-stream
// GHSA rolling-window cursor table; 284 went to #10389's scope-pass-state
// file and 285 to its contract comments, so this lane takes the next free
// slot).
// #10411 adds 287_supply_chain_impact_winners_group_key.sql (the expression
// index serving the advisory-group qualifying-winners read's coalesced
// group-key predicate; one CREATE INDEX, no table).
// #10408 adds 288_fact_records_supply_chain_impact_advisory_lookup_idx.sql
// (the advisory arm of the holder fan-out lookup),
// 289_fact_records_supply_chain_impact_group_members_idx.sql (the
// member-set arm), and 290_fact_records_supply_chain_impact_advisory_id_stats.sql
// (extended statistics holding the advisory arm on its index). #9975 adds
// 291_fact_records_supply_chain_impact_winners_keyed_idx.sql (the keyed
// winners resweep probe index: package triple plus coalesced c0/advisory).
// #10512 adds 292_shared_projection_intents_generation_idx.sql (the
// generation index backing the retention row-count arm and intents
// DELETE; one CREATE INDEX CONCURRENTLY). 291 went to #9975's winners
// keyed index, which finished first, so this lane takes 292. #10544 adds
// 293_drop_fact_records_supply_chain_impact_package_lookup_idx.sql (one
// DROP INDEX CONCURRENTLY retiring the triple-only index whose rows=1 cost
// tie kept the planner off the 291 keyed index).
// #10525 adds 294_fact_work_items_generation_idx.sql (the generation
// index backing the retention work-items count arm and pre-delete lock;
// one CREATE INDEX CONCURRENTLY). 293 went to #10544's package-lookup
// retirement, which rolled first, so this lane takes 294. #10566 adds
// 295_advisory_groups_synthetic_scope.sql (the synthetic advisory-groups
// scope seed for coalesced advisory-group projection rows); #10601
// (reopened) adds 296_collector_evidence_summary_instance_id.sql (the
// resweep-maintained collector-instance identity column); #10728 adds
// 297_vulnerability_nvd_baseline_checkpoints.sql (the per-run, per-year
// NVD baseline resume checkpoints); #10768 adds
// 298_vulnerability_nvd_baseline_trip_latches.sql (the durable per-run
// NVD baseline trip latch); #10767 adds
// 299_supply_chain_impact_winners_dirty_tally.sql (the drained NVD-proxy
// dirty-row tally the baseline trip sampler reads as hourly inflow);
// #10791 adds 300_workflow_items_open_updated_idx.sql (the open-items
// updated index serving the run-age bound expiry candidate walk).
// #10809/#10810 add 301_vulnerability_nvd_baseline_resume_position.sql (the
// baseline resume CVE ID, seed generation stamp, and chunk identity columns;
// 300 is #10791's open work-items index). #10814 adds
// 302_vulnerability_nvd_baseline_trip_latch_streak.sql (the pace streak
// column on the baseline trip latch; 301 is #10809/#10810's).
// #10827 adds 303_supply_chain_impact_winners_dirty_version.sql (the
// dirty_version column), 304_supply_chain_impact_winners_dirty_dedup.sql
// (the earliest-mark-per-key dedup of the append-only backlog),
// 305_supply_chain_impact_winners_dirty_log_fact_key_uniq.sql and
// 306_supply_chain_impact_winners_dirty_log_scope_key_uniq.sql (the partial
// unique indexes the writer upserts target, one single-statement CONCURRENTLY
// build each), 307_supply_chain_impact_winners_dirty_capture_upsert.sql
// (the 272 capture triggers as key-ordered upserts) and
// 308_supply_chain_impact_winners_scanner_capture_upsert.sql (the 272a
// scanner capture triggers as key-ordered upserts, public-only).
// #10837 direction C adds 309_supply_chain_impact_winners_dirty_staging.sql
// (the shared staging queue: sequence plus non-unique seq index, no unique
// index on the hot path),
// 310_supply_chain_impact_winners_staging_capture.sql (the 272 capture
// triggers as plain staging INSERTs) and
// 311_supply_chain_impact_winners_scanner_staging_capture.sql (the 272a
// scanner capture triggers as plain staging INSERTs, public-only). #10828
// adds 312_vulnerability_nvd_baseline_plans.sql (the per-year plan row the
// admission transaction writes for each inserted baseline chunk; one CREATE
// TABLE, no index). #10874 adds
// 313_search_index_terms_autovacuum_reloptions.sql (the per-leaf
// autovacuum reloptions for the search index terms leaves plus the
// documents table; one catalog-only DO block, no rewrite).
// #10947 adds 314_shared_projection_intents_first_shortfall_at.sql (the
// durable COALESCE-once first-shortfall anchor for the code-call CALLS
// shortfall park bound). #10875 adds 315_relationship_lookup_keys.sql
// (the version-1 family/marker columns on
// relationship_reference_candidate_keys plus the
// security_alert_reconciliation_keys sidecar and its backfill marker).
// #10876 adds 316_reducer_waiting_items.sql (the reducer waiting set-aside:
// one row per parked item keyed by waits_for kind+key, plain table plus two
// indexes, no queue-table change). #10877 adds
// 321_corpus_narrow_fingerprints.sql (the workload and service-catalog
// reopen fingerprint tables for the per-item read-set waits with
// late-arrival restart; renumbered 314 to 317 onto the
// #10874/#10947/#10875/#10876 base, then 317 to 319 onto the base
// carrying #10878's 317/318). #10878 adds
// 317_aws_drift_reopen_fingerprints.sql (the changed-evidence gate for the
// aws_cloud_runtime_drift reopen: one row per succeeded work item carrying
// the ARN snapshot and fingerprint, mirroring #8283's 193) and
// 318_container_identity_reopen_epochs.sql (the same gate for
// container_image_identity: one row per succeeded work item carrying the
// fleet identity epoch).
// #11021 adds 319_reducer_waiting_items_scope_idx.sql (the scope probe
// the 2e purge sweep needs for parked waits of retired scopes).
// #10879 phase 1 adds 322_fact_work_item_leases.sql (the lease sidecar:
// fencing-triple mirror with fillfactor 70 and the per-stage conflict
// unique; main columns stay authoritative) and
// 323_fact_work_item_leases_backfill.sql (the idempotent live-lease
// backfill, split per #7961; renumbered 317/318 to 322/323: #11018
// owns 317/318, #11021 owns 319, the #10878 follow-up owns 320,
// #10877 owns 321).
// 324_fact_work_item_leases_reconcile.sql (#10879 follow-up) reconciles
// backfill-raced mirror rows with a locking anti-join on the pinned
// orphan predicate; DML-only per #7961.
// 325_projector_admission_wait_attempts.sql (#10671) adds the projector
// admission-wait counter on fact_work_items: NOT NULL DEFAULT 0,
// metadata-only, no backfill.
// 326_fact_work_item_leases_11081_cleanup.sql (#11081) deletes leftover
// lease rows under the claim-time liveness definition; DML-only per #7961
// (renumbered 325 to 326 at rebase: #10671 owns 325).
// #11082 adds 327_fact_records_package_ownership_active_idx.sql (the
// drive-from-fact partial index for the code-import ownership load).
// 328_supply_chain_impact_winners_dirty_tally_ghsa.sql (#11078) adds the
// GHSA-proxy bucket column to the winners dirty tally so the NVD/GHSA
// inflow split stops reading NOT_CHECKED (renumbered 325 to 328 at
// rebase: #10671 owns 325).
// #11117 adds 329_supply_chain_impact_winners_contract.sql (the nullable
// winners contract version and hash on the watermark row; metadata-only, no
// backfill; renumbered 328 to 329 at rebase: #11078 owns 328).
// 330_supply_chain_impact_winners_dirty_staging_captured_at_idx.sql (#11129)
// adds the captured_at btree on the winners staging queue so the residual
// minimum reads an index endpoint.
// 331_supply_chain_impact_winners_payload.sql (#10880 slice 1) adds the
// winner payload and source_confidence to the canonical winners table
// (renumbered 325 to 331 at rebase: main owns 325-330).
// 332_supply_chain_impact_winners_payload_backfill.sql (#10880 slice 1
// follow-up) backfills those columns for pre-existing winner rows
// (renumbered 326 to 332 at rebase: main owns 325-330).
// Digest recomputed red-first after the 331/332 rebase (count 358:
// main's 329-330 plus the branch pair).
// 333_projector_source_paced_waits.sql (#10882) adds the projector
// source-paced wait counter (metadata-only fast default); 334 (#11182) and 335
// (#11131) are main's. Count 361 is main's 360 plus 333; the digest is
// recomputed on the merged tree by this test's own derivation.
// 336_eshu_sci_foreign_member_tokens_v4.sql and
// 337_fact_records_sci_foreign_member_tokens_v4_idx.sql (#10643 PR 2) add
// the frozen foreign-member token function and its concurrent GIN index
// (numbered 336/337, the next free numbers after main's 333-335). Count 363
// is main's 361 plus the pair; the digest is this test's own derivation on
// the rebased tree, derived again red-first when 336 gained the 1,024-byte
// token bound before release (review F1, arbiter ruling 10643m; count
// unchanged).
// 338_supply_chain_impact_finding_supports.sql (#10880 PR-B1) adds the per-support
// table, its dirty-scope fence and backfill marker; 333 to 337 are main's. Count 364
// is main's 363 plus 338. The digest is this test's own derivation on the merged
// tree, regenerated whenever 338 changes (338 is unshipped, so its checksum and
// this digest move in place).
// 339 to 342 (#11197, #10880 PR-B2b) add the four holder-read indexes on the
// per-support table, one concurrent build per file.
// 343_supply_chain_impact_finding_supports_precise_key_ordered_idx.sql and
// 344_supply_chain_impact_finding_supports_image_ref_idx.sql (#10880 PR-B2a) add the
// two partial indexes behind the unscoped existence-filter reads. Count 370 is
// 364 plus the four of 339 to 342 plus the pair; the digest is this test's own
// derivation on the merged tree.
// 348_supply_chain_impact_finding_supports_backfill_verify_cursor.sql (#10880
// decision 6) adds the verification cursor columns to the backfill marker
// (345 to 347 are reserved for PR-B2c); count 371 is 370 plus 348, and the digest
// is this test's own derivation.
// 345_supply_chain_impact_supports_package_idx.sql (#10880 PR-B2c) adds the partial
// package_id btree on the supports table, built CONCURRENTLY.
// 346_supply_chain_impact_supports_repository_fact_idx.sql (#10880 PR-B2c) adds the
// partial (repository_id, fact_id) btree, built CONCURRENTLY. Count 373 is 371 plus
// 345 and 346; the digest is this test's own derivation on the merged tree.
// 347_fact_records_vuln_pkg_eco_scope_gen_active_idx.sql and
// 349_fact_records_vuln_pkg_eco_stats.sql (#11376) add the folded-ecosystem
// partial index and its extended statistics object for the package-keyed
// holder read (numbered 347/349, 348 held by main's verify cursor). Count 375
// is main's 373 plus the pair; the digest is this test's own derivation on
// the merged tree.
// 350 to 354 (#10880 PR-C1) add the supports stable key, the retracted-keys table,
// the supports-reading capture functions and the keyed probe index. Count 380 is
// 375 plus those five; the digest is this test's own derivation, re-derived when
// the header comments of 352 and 354 were corrected before the release.
// 355 (#10880 PR-C1) redefines the scope-delete capture over facts and supports
// so a scope retired before its facts are backfilled still stages its keys.
// Count 381 is 380 plus that one.
// 356_supply_chain_impact_winners_canonical_ident_idx.sql (#10972) adds the
// stored-side identifier index for the staged-audit single-scan range.
// Count 382 is 381 plus 356; the digest is this test's own derivation on
// the merged tree.
// 357_supply_chain_impact_finding_first_seen.sql (#11031) adds the durable
// set-once first-seen stamp table. Count 383 is 382 plus 357.
// 358_supply_chain_impact_finding_fact_write_stop.sql (#10880 PR-C2 k) adds the
// reject trigger on fact_records for the finding kind (renumbered from 349:
// main took 357 for the first-seen stamp).
// 359_supply_chain_impact_winners_enrichment_first_carry.sql (#11466) adds
// the durable set-once-per-value enrichment first-carry stamp table.
// Count 385 is main's 384 plus 358; the digest is this test's own derivation
// on the merged tree.
// 360_fact_records_anchor_payload_trgm_idx.sql (#7584) adds the partial
// trigram GIN serving the targeted anchor-scoped relationship fact load.
// Count 386 is 385 plus 360.
// 361_supply_chain_impact_scope_pass_state_watermark.sql (#11613 PR1) adds
// the holder freshness watermark columns (token, generation, evidence-
// complete) to the per-scope pass state. Count 387 is 386 plus 361.
// 362_supply_chain_impact_supports_key_presence.sql (#9975 round 6) adds the
// key_presence bitmask column on the supports table. Count 388 is 387 plus 362.
// 363_supply_chain_impact_supports_keyed_triple_guard_idx.sql (#9975 round 6)
// adds the covering btree for the triple-guarded keyed probe, built
// CONCURRENTLY. Count 389 is 388 plus 363.
// 364_fact_work_items_last_requeue_reason.sql (#11615) adds the nullable
// last_requeue_reason label to fact_work_items. Count 390 is 389 plus 364.
// 365_cross_scope_ack_trigger_requeue_reason.sql (#11615) converges the 093
// ACK trigger to stamp cross_scope_replay. Count 391 is 390 plus 365.
// 366_supply_chain_impact_supports_covering_winner_idx.sql (#11120 lane A)
// adds the covering winner index for the TOP-1-per-key probe rewrite.
// Count 392 is 391 plus 366.
// 367_collector_instances_projection.sql (#11715) adds the typed
// collector_instances projection columns and the generated freshness flag.
// Count 393 is 392 plus 367.
// 368_scanner_public_advisory_projection.sql (#11715) replaces
// reconcile_public_advisories_v1 in place so it stores the Go-derived
// projection on public-advisory-owned rows. Count 394 is 393 plus 368.
// 369_deferred_maintenance_reopen_owed.sql (#11728) adds the durable owed
// set for the bounded maintenance reopen wave. Count 395 is 394 plus 369.
// 370_supply_chain_impact_finding_supports_canonical_key_idx.sql (#11370)
// adds the plain canonical-key btree behind the identity-first explain, built
// CONCURRENTLY. 371_supply_chain_impact_winners_full_sweep.sql (#11119) adds
// the singleton persisted cursor of the bounded full winners resweep and the
// scope-mark set its start records. Count 397 is 395 plus 370 and 371.
// 372_scanner_public_advisory_completion_guard_when.sql (#11800) scopes the
// public advisory completion guard trigger with a WHEN clause. Count 398 is
// 397 plus 372. 374_fact_records_sbom_component_cpe_product_idx.sql (#11743)
// adds the partial expression index on sbom.component CPE 2.3 product keys
// (373 held by #11492). Count 399 is 398 plus 374.
// 375_advisory_catalog_rollup.sql (#11492) adds the precomputed advisory
// catalog rollup read model, child token/scope indexes, state, dirty queue,
// and capture triggers. 376_fact_records_vuln_advisory_key_active_idx.sql and
// 377_fact_records_vuln_ghsa_norm_active_idx.sql (#11492) add the partial
// expression indexes on fact_records serving incremental rollup recomputation
// and GHSA 1-hop norm expansion, each built CONCURRENTLY. Count 402 is 399
// plus 375, 376, and 377.
// 378_fact_work_items_reducer_claimable_source_idx.sql (#11512) adds the
// partial claimable-source btree on fact_work_items, built CONCURRENTLY.
// Count 403 is 402 plus 378.
// 379_drop_supply_chain_impact_supports_keyed_triple_guard_idx.sql (#11905)
// retires the redundant 363 triple-guard index concurrently in favor of 366's
// covering_winner_idx. Count 404 is 403 plus 379.
// 380_supply_chain_impact_finding_supports_cve_scope_gen_idx.sql and
// 381_supply_chain_impact_finding_supports_advisory_scope_gen_idx.sql (#10643)
// add the covering (cve_id/advisory_id, scope_id, generation_id) partial btrees
// for the WITH RECURSIVE loose index scan holder reads. Count 406 is 404 plus
// 380 and 381. 382_cross_scope_completion_semantic_targeting.sql (#11920) adds
// semantic hash and targeted cross-scope completion columns (count 407).
// 383-390 (#11940) add 16-shard winners maintenance: the deterministic 5-tuple
// hash function, shard_id columns on staging/dirty_log/materialization, scanner
// capture update, per-shard staging/dirty_log indexes, and the guarded
// scope-key unique index redefinition. Count 415 is 407 plus 383..390.
// 391-399 (#11937) retire nine verified zero-scan legacy/post-358 fact_records
// indexes concurrently; 400-401 (#11937 Part 2) replace the changed_since
// orphan anti-join poll with an ingestion_scopes AFTER DELETE statement trigger
// and one-shot orphan cleanup; 402-403 add generation_retention_row_count_cache
// and its scope_generations AFTER DELETE cleanup trigger.
// 404_scope_generations_committed_lsn.sql (#11938) adds nullable committed_lsn
// pg_lsn to scope_generations for LSN-fenced standby read routing.
// 405_fact_records_supply_chain_impact_repo_scope_probe_idx.sql (#12011) adds
// the kind-partial covering index on (scope_id, generation_id, fact_kind,
// fact_id) for repository_scope, built CONCURRENTLY.
// 406_fact_records_anchor_payload_trgm_fastupdate_off.sql (#12010) disables
// fastupdate on fact_records_anchor_payload_trgm_idx.
// 407_argocd_manifest_scope_index.sql (#11942) adds argocd_manifest_scope_index
// and its (generation_id, scope_id) FK cascade index.
// 408-414 (#11943 Stage 1) add single-DDL owner_scope_id columns, asset dirty
// triggers, and concurrent partial indexes.
// 415_domain_readiness_gates.sql and 416_domain_readiness_gates_backfill.sql
// (#11941) add materialized domain_readiness_gates + triggers + backfill.
// 417_fact_records_terraform_state_warning_idx.sql (#12029) adds the
// generation-blind partial index on fact_records (scope_id, observed_at DESC,
// fact_id DESC) WHERE fact_kind = 'terraform_state_warning', built CONCURRENTLY.
// 418_fact_records_identity_epoch_scope_gen_idx.sql (#12031) adds the covering
// partial index on (scope_id, generation_id, observed_at) for identity epoch probes.
// 419-420 (#11943 Stage 2A) add claim_owner/claim_until lease columns and the
// concurrent claim index on supply_chain_impact_asset_dirty_triggers (443 = 441 + 2).
// 421-423 (#12019) add relationship_reference_candidate_keys_backfill_markers
// plus concurrent partial pre-v2 and v2 unconditional-markers indexes (446 = 443 + 3).
// 424_container_image_identity_current_support_facts_index_anchored.sql (#12151)
// rewrites container_image_identity_current_support_facts_for to anchor v3 arms
// to existing indexes and short-circuit legacy_candidates when empty (447 = 446 + 1).
// 425_container_image_identity_scope_state_last_set_idx.sql (#12152) adds the
// concurrent partial index on container_image_identity_scope_state (last_set_id,
// scope_id) WHERE last_set_id IS NOT NULL for support-set GC anti-joins (448 = 447 + 1).
// 426_advisory_catalog_rollup_fact_kind_capture.sql (#12104) widens both
// advisory_catalog_rollup dirty-scope capture functions to key on advisory fact
// kinds and existing rollup membership in addition to scope_kind (449 = 448 + 1).
// 427_supply_chain_impact_finding_supports_subject_digest_idx.sql (#12160) adds
// the concurrent partial btree on supply_chain_impact_finding_supports
// (subject_digest) WHERE subject_digest <> `”` for hidden-by-grant probes (450 = 449 + 1).
// 428_fact_records_kubernetes_live_namespace_lookup_idx.sql (#12160) adds the
// concurrent partial btree on fact_records (BTRIM(payload->>'cluster_id'),
// BTRIM(payload->>'namespace'), observed_at DESC, fact_id DESC) for active
// kubernetes_live.namespace runtime-context lookups (451 = 450 + 1).
// 429-433 (#11943 Stage 2B-1) add vuln_catalog_package_index,
// vuln_catalog_cpe_index, supply_chain_impact_catalog_asset_index_state,
// asset_dependency_keys, asset_cpe_keys, and concurrent partial indexes
// supply_chain_impact_winners_cve_owner_idx,
// supply_chain_impact_asset_dirty_triggers_stage2b1_backfill_idx, and
// fact_work_items_supply_chain_stage2b1_backfill_active_idx (456 = 451 + 5).
// 434 (#12217) adds config_state_drift_repo_reopen_fingerprints (457 = 456 + 1).
// Plus 400-401 (#11937 Part 2) in the reserved slot brings the count to 459.
// 435-440 (#11937 Part 1B) retire six verified zero-scan non-unique fact_records
// indexes concurrently (465 = 459 + 6).
// 441 (#12219) adds fact_records_terraform_state_resource_multicloud_identity_idx (466 = 465 + 1).
// 442-445 (#12221) add fact_records_terraform_state_ecs_service_name_idx,
// eshu_aws_resource_target_keys_v1, fact_records_aws_resource_target_keys_v1_idx,
// and ingestion_scopes_aws_account_region_idx (470 = 466 + 4).
// 446 (#12268) adds workflow_runs_vuln_intel_latest_idx (471 = 470 + 1).
// 447 (#12223) adds graph_node_owner_cloud_resource_search_trgm_idx (472 = 471 + 1).
// 448 (#12224) adds dns_records_current (473 = 472 + 1).
// 449-450 (#12224) widen fact_work_items_cross_scope_source_v3_idx to include
// dns_record_materialization and drop v2 concurrently (475 = 473 + 2).
// 451 (#12313) adds supply_chain_impact_winners_repo_severity_priority_idx (476 = 475 + 1).
// 452 (#12225) adds terraform_provider_declarations and terraform_module_declarations
// with ingestion_scopes(scope_id) ON DELETE CASCADE and generation-leading indexes for explicit PruneSupersededGenerations pruning (477 = 476 + 1).
// 453 (#12308) adds content_entities_config_kind_partial_idx (478 = 477 + 1).
// 454-456 (#12307) add eshu_tfstate_resource_anchor_keys_v1,
// fact_records_tfstate_resource_anchor_keys_v1_idx, and
// fact_records_terraform_state_managed_type_idx (481 = 478 + 3).
// 457 (#12307) adds fact_records_tfstate_tag_observation_keyset_idx (482 = 481 + 1).
// 458-459 (#12310) add fact_records_aws_ssm_host_app_name_lookup_idx and
// fact_records_aws_ssm_host_instance_lookup_idx (484 = 482 + 2).
// 460 (#12222, PRRT_kwDOSU-uHM7AximS) adds dns_records_current_scope_keyset_idx
// concurrently on dns_records_current (scope_id, normalized_record_name, record_type, hosted_zone_id, record_uid) (485 = 484 + 1).
// 461 (#12310 round 2) adds fact_records_ssm_host_instance_idx (486 = 485 + 1).
// 462 (#12303) widens dns_records_current.provider CHECK to allow 'cloudflare'
// (487 = 486 + 1).
// 463-465 (#12303) widen fact_work_items_cross_scope_source_v4_idx, drop v3
// concurrently, and admit gcp_resource_materialization +
// cloudflare_resource_materialization completion producers (490 = 487 + 3).
// 466 (#12230) adds the kubernetes_live_objects_current read model (491 = 490 + 1).
// 467-470 (#12419) add four concurrent partial indexes on graph_node_owner and
// fact_records for set-based cloud resource management_origin filtering and
// raw_identity/ARN bridging (495 = 491 + 4).
// 471 (#12232) adds the kubernetes_live_objects_current read indexes (496 = 495 + 1).
// 472-473 (#12420) exclude AWS Secrets Manager & KMS ARN references in
// eshu_secret_line_findings and add repository_content_coverage_summaries (498 = 496 + 2).
// 474 (#12235) adds observability_assets_current, pagerduty_entities_current,
// and incidents_current read models with fleet search indexes (499 = 498 + 1).
// 475 (#12415) idempotently backfills repository_content_coverage_summaries from
// pre-existing content_files and content_entities rows (500 = 499 + 1).
// 476-477 (#12445) add the runtime-context exception partial index and the
// active EPSS scan anchor on fact_records (502 = 500 + 2).
// 478-479 (#12415) materialize legacy_facts inside the second arm of
// container_image_identity_current_supports and add the covering partial
// rollup index supply_chain_impact_winners_rollup_cover_idx (504 = 502 + 2).
// 480-481 (#12237) concurrently add fleet browse read indexes on incidents_current (506 = 504 + 2).
// 482 (#12454) adds cloud_vulnerability_posture_current,
// cloud_vulnerability_snapshots, cloud_vulnerability_findings,
// cloud_trusted_advisor_checks_current, cloud_trusted_advisor_resources_current,
// and cloud_account_metadata_current read models (507 = 506 + 1).
// 483-484 (#12462) widen fact_work_items_cross_scope_source_v5_idx to include
// cloud_resource_ownership_correlation and drop v4 concurrently (509 = 507 + 2).
// 485-487 (#12444) add cloud_resource_origin_inputs and its match/managed
// concurrent indexes for fact-free management_origin reads (512 = 509 + 3).
// 488 (#12470) adds the nullable not_before deferral column to
// aws_freshness_triggers (513 = 512 + 1).
// 489-491 (#12533) add reference_tokens TEXT[] and concurrent pre-v3 + v3 GIN
// indexes on relationship_reference_candidate_keys (516 = 513 + 3).
// 492-493 (#12489) add concurrent partial key indexes for the cloud resource
// list enrichment drift probes (518 = 516 + 2). 494 (#12489) adds whole-table
// extended statistics on the enrichment ARN and raw-identity keys (519 = 518 + 1).
// 495 (#12614) adds the concurrent secrets/IAM trust-chain expansion partial
// index (520 = 519 + 1); its header comment was then reworded on the same
// unmerged #12614 branch, which changed only its checksum.
// 496 (#12701) adds the concurrent terraform_remote_state reader partial
// index (521 = 520 + 1).
// 497 (#12257) adds the SBOM component, scanning alert, and CI/CD
// run/deployment read models (522 = 521 + 1).
// 498 (#12259) adds browse keyset indexes on security_scanning_alerts_current,
// cicd_runs_current, and cicd_deployments_current (523 = 522 + 1).
// 499 (#12774) adds nullable display_label and brand_preset branding columns
// to identity_provider_configs (524 = 523 + 1).
// 500-500b (#12776) add setup_completed_at on identity_bootstrap_credentials
// and idempotently backfill pre-existing consumed rows (526 = 524 + 2).
// 501 (#12262) adds the work_items_current and vault_inventory_current read
// models (527 = 526 + 1).
// 502 (#12262) adds the gcp_iam_bindings_current read model (528 = 527 + 1).
// 503 (#12263) adds the work_items_current external_links containment index
// (529 = 528 + 1).
// 504-505 (#12264) add the concurrent work_items_current browse ordering and
// components GIN indexes (531 = 529 + 2).
// 506 (#11944 Stage 2B PR1) adds fact_domain_family(TEXT), nullable
// fact_records.domain_family, and NOT VALID check constraint (532 = 531 + 1).
// 507 (#12857) adds the incident_finding_keys side table (533 = 532 + 1).
// 508 (#11944 Stage 2B PR2b) adds fact_records_domain_family_backfill_markers
// and fact_records_domain_family_backfill_progress (534 = 533 + 1).
// 509 (#12858) extends fact_domain_family(TEXT) with
// aws_cloudtrail_activity_summary -> cloud_infra (535 = 534 + 1).
// 510 (#11941 Wave 16A PR3) adds fact_work_items_nvd_baseline_live_idx
// partial concurrent index for NVD baseline undrained-generation lookups
// (536 = 535 + 1).
// 511 (#11944 Stage 2B PR3a) adds fact_records_domain_family_fact_id_uniq
// composite unique index over fact_records (domain_family, fact_id), built
// CONCURRENTLY as a sole statement (537 = 536 + 1).
// 512 (#11944 Stage 2B PR3a) validates
// fact_records_domain_family_matches_kind_chk (SHARE UPDATE EXCLUSIVE,
// NULL rows validate cleanly) (538 = 537 + 1).
// 513 (#11944 Stage 2B Pre-PR4) replaces 088's two transition-table
// statement triggers on fact_records with one partition-compatible FOR
// EACH ROW WHEN trigger, dropping the statement function (539 = 538 + 1).
// 514 (#11944 Stage 2B P0 hotfix) drops 511's composite unique index over
// fact_records (domain_family, fact_id) CONCURRENTLY as a sole statement,
// restoring fact_records_pkey as the sole unique arbiter (540 = 539 + 1).
// 515-516 (#11944 Stage 2B PR3) enforce fact_records.domain_family NOT NULL
// in two zero-lock files: 515 adds the named NOT NULL constraint NOT VALID
// (metadata-only, 23502 on new NULL writes), 516 validates it in a
// separate committed transaction (SHARE UPDATE EXCLUSIVE only)
// (542 = 540 + 2).
// 517 (#11944 Stage 2B PR4a part 2) stages the shadow LIST-partition parent
// with exactly the 8 fixed leaves (no DEFAULT), the backfill
// markers/progress/delta side tables, and the SECURITY DEFINER
// delta-capture function with its schema bound statically at migration
// time plus REVOKE ALL FROM PUBLIC (Wave 25B P0 #1); pure DDL, no-op once
// fact_records is partitioned (543 = 542 + 1).
// 517b (#11944 Stage 2B PR4a part 2) attaches the guarded CREATE TRIGGER
// firing 517's capture function (split the way 516 split from 515: the
// lock-shape gate refuses migration-time EXECUTE of DML text plus locking
// CREATE TRIGGER in one file; Wave 25B P2 #12); pure DDL, no-op once
// fact_records is partitioned (544 = 543 + 1).
// 519-521 (leaving 518 reserved for #11944 Stage 2B PR4 cutover) stop
// collector_evidence_summary write-amplification bloat: 519 adds the singleton
// collector_evidence_summary_materialization watermark table (fillfactor 50)
// for write-on-change resweeps, 520 sets collector_evidence_summary fillfactor
// 70 (catalog-only SHARE UPDATE EXCLUSIVE), and 521 concurrently drops the
// redundant prefix index collector_evidence_summary_scope_gen_idx (547 = 544 + 3).
// 522 (#12926) adds dependency statistics on the shared_projection_intents
// run key and ANALYZEs the table (548 = 547 + 1).
// 523 (#12925) adds the singleton collector_evidence_summary_full_materialization
// full-resweep watermark table so the maintainer can run incremental refreshes
// between full resweeps (549 = 548 + 1).
// 523b (#12940) replaces the five fact_records row trigger functions that
// reject or dirty-mark a pure NULL -> non-NULL domain_family backfill UPDATE
// (358, 092, 513, 338, 139); function replacement only, ordered before the
// never-deferred 524 (550 = 549 + 1).
// 524 (#11944 Stage 2B PR4b) is the atomic LIST-partition cutover promoting
// 517's shadow to live fact_records (populated fail-closed pre-checks plus
// a fresh-DB dynamic index clone, then the atomic swap); pure DDL, no-op
// once fact_records is partitioned (551 = 550 + 1).
// 525 and 526 (#12975) add the source-only partial trigram GIN indexes for
// unscoped content search (553 = 551 + 2).
// 527-528 (#12976) add concurrent partial jsonb_path_ops and pg_trgm GIN
// indexes over allowlisted cloud resource attributes on graph_node_owner
// (555 = 553 + 2).
// 529 (#12918 PR 3, Stage 5 of #11935) drops the retired fact_work_item_leases
// table and obsolete rolling-upgrade triggers/functions (088, 096 x3)
// while keeping permanent write-stops (092, 358, 513), 338 supports dirty
// triggers (deferred to #12921), and live runtime triggers (556 = 555 + 1).
// 530-531 (#12920 Wave 47B-1) prune the container_image_identity_current_supports
// legacy arm to the reducer_derived leaf and drop the post-soak #11944
// cutover scaffolding (558 = 556 + 2).
// 532a-532k (#12920 Stage 5 of #11935) concurrently drop the 6 write-stopped
// supply_chain_impact / container_image_identity indexes, the 2 unblocked
// kubernetes_live indexes, and the post-524 split anchor_payload_trgm_idx
// leaves plus the defensive unsplit name (569 = 558 + 11).
// 533 (#12822) adds the STORED generated envelope_present column on
// identity_bootstrap_credentials (570 = 569 + 1).
// 534 (#12785) adds security_scanning_alert_coverage_current, the latest
// collection-coverage state per (scope, alert_kind, provider) behind the
// proven-complete stale-alert sweep (571 = 570 + 1).
// 535 (#12248) adds config_state_drift_repo_reopen_pending, the durable
// pending-marker table for failed KindRepository reopen triggers (572 = 571 + 1).
// 536 (#12770) adds scope_retirements for standalone collector scope
// retirement tombstones (573 = 572 + 1).
// 537-539 (#12366) add the typed known_exploited column, build
// covering_winner_v2_idx for the KEV-first TOP-1 probe, and drop migration
// 366's v1 covering index net-zero (576 = 573 + 3).
// 540 (#12922) fences any unbackfilled infra repositories into
// infra_resource_entity_dirty_repos on direct upgrades that skipped the
// intermediate release after retiring InfraInventoryBackfillRunner (577 = 576 + 1).
// 541 (#11184) replaces enforce_cross_scope_required_replay() so the 365
// cross-scope ACK trigger resets replay_attempt_baseline alongside
// attempt_count (pure function DDL, zero table lock; 578 = 577 + 1).
// 542 (#13065) extends fact_domain_family(TEXT) with
// security_alert.scanning_coverage -> supply_chain (579 = 578 + 1).
// 543 (#11159) adds the leading dead_letter arm to
// enforce_cross_scope_required_replay() so a flagged unsafe dead letter
// keeps cross_scope_replay_required (pure function DDL; 580 = 579 + 1).
// 544 (#9071) adds concurrent partial index
// ingestion_scopes_security_alert_active_idx on
// ingestion_scopes ((payload->>'instance_id'), scope_id) for active
// security-alert scope retirement reads (581 = 580 + 1).
// 545 (#12921 Wave 4) drops the retired
// supply_chain_impact_winners_audit_sweep and
// supply_chain_impact_finding_supports_dirty tables, the two 338
// fact_records dirty triggers (parent plus partition clones), and
// supply_chain_impact_finding_supports_mark_dirty(); pure DDL
// (582 = 581 + 1).
// 546 (#10825) concurrently adds partial covering index
// relationship_generations_active_generation_idx on
// relationship_generations (generation_id, scope) WHERE status = 'active'
// for active-generation resolved_relationships joins (583 = 582 + 1).
// 547-548 (#11941) add concurrent partial active-queue indexes on
// fact_work_items for active_reducer_work and live_fence_keys,
// 549 adds the covering ingestion_scopes active-generation index for
// the stale gate, and 550 concurrently drops the superseded reducer
// conflict claim index (587 = 583 + 4).
// 551 (#10829) adds vulnerability_nvd_baseline_controls, the single-writer
// per-run operator pause/resume controls row written exclusively by the admin
// route (588 = 587 + 1).
// 552 (#10822 S1) adds the repository retirement runner claim columns
// (fenced_at, lease_epoch, takeover_at, plan_hash) on repository_retirements
// (589 = 588 + 1).
// 553 (#13189) adds the three nullable stamp-time anchor columns
// (anchor_generation_id, anchor_ingested_at, anchor_fact_id) to
// supply_chain_impact_winners_enrichment_first_carry (catalog-only single
// ALTER TABLE; 590 = 589 + 1).
// 554a/554b (#13294, split per #7961) add scanner_image_target_attempts.run_id
// and the split claim-plane (ADR-0001) scanner_image authority/epoch/attempt
// entrypoints; 555 (#13319) adds split claim-plane producer start/publish v2
// and worker authorize_scanner_attempt_v2 / record_scanner_scan_result_v1
// without touching collector_instances or workflow_* (594 = 592 + 2).
// 556 adds collector_scope_cursors, the generic CAS-fenced per-scope cursor
// table for non-Git satellite collectors (DDL-only, non-public-only, zero
// secondary indexes, zero triggers; 595 = 594 + 1).
// 557 adds crossplane_composition_targets, the per-scope CrossplaneComposition
// target-key side table for cross-scope XRD redrive (pure DDL, zero triggers,
// scope FK ON DELETE CASCADE; 596 = 595 + 1).
// 558 (#13488) adds kubernetes_live_object_ownership_current, the
// reducer-derived owning-repository side table for live Kubernetes objects
// (pure DDL, zero triggers, scope FK ON DELETE CASCADE; 597 = 596 + 1).
// 559 drops the four retired webhook trigger tables after the seam-6
// excision moved intake into cmd/ingester (598 = 597 + 1).
const (
	goldenBootstrapDefinitionsDigest = "d0858d2ef023469c09e877bf277c1e687695e7325adac0c14f80cc7ffc389e6b"
	goldenBootstrapDefinitionsCount  = 598
)

func TestBootstrapDefinitionsMatchesPreRefactorGolden(t *testing.T) {
	defs := BootstrapDefinitions()
	if len(defs) != goldenBootstrapDefinitionsCount {
		t.Fatalf("BootstrapDefinitions() count = %d, want %d", len(defs), goldenBootstrapDefinitionsCount)
	}
	h := sha256.New()
	for _, def := range defs {
		sqlSum := sha256.Sum256([]byte(def.SQL))
		fmt.Fprintf(h, "%s|%s|%s\n", def.Name, def.Path, hex.EncodeToString(sqlSum[:]))
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != goldenBootstrapDefinitionsDigest {
		t.Fatalf("BootstrapDefinitions() digest = %s, want %s (Name/Path/SQL/order must stay byte-identical)",
			got, goldenBootstrapDefinitionsDigest)
	}
}

// TestBootstrapDefinitionsHaveUniqueSequenceNumbers keeps recent migrations
// from claiming the same ordering slot after concurrent PRs merge. Older
// migrations intentionally reuse several slots, so the guard starts at 100.
func TestBootstrapDefinitionsHaveUniqueSequenceNumbers(t *testing.T) {
	seen := make(map[int]string)
	for _, def := range BootstrapDefinitions() {
		filename := path.Base(def.Path)
		parts := strings.SplitN(filename, "_", 2)
		if len(parts) != 2 {
			t.Fatalf("migration %q has no sequence prefix", filename)
		}
		sequence, err := strconv.Atoi(parts[0])
		if err != nil || sequence < 100 {
			continue
		}
		if previous, exists := seen[sequence]; exists {
			t.Fatalf("migration sequence %d is shared by %q and %q", sequence, previous, filename)
		}
		seen[sequence] = filename
	}
}

// TestBootstrapDefinitionsExcludesNonSQLFiles guards the embed pattern: only
// *.sql files may become definitions. embed.go itself, doc.go and README.md must
// never appear.
func TestBootstrapDefinitionsExcludesNonSQLFiles(t *testing.T) {
	for _, def := range BootstrapDefinitions() {
		if def.Name == "" {
			t.Fatalf("definition with empty name for path %q", def.Path)
		}
	}
	for _, name := range []string{"embed", "doc", "README", "AGENTS"} {
		for _, def := range BootstrapDefinitions() {
			if def.Name == name {
				t.Fatalf("non-SQL file %q leaked into BootstrapDefinitions()", name)
			}
		}
	}
}
