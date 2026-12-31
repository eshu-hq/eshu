// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package backfill owns the deferred relationship backfill engine: the
// corpus-wide backward-evidence discovery pass, the bounded per-repository
// batch writes behind it, the per-partition fan-in that publishes readiness
// and the partition memo, the per-commit new-repository backfill, and the
// generation freshness guard the commit path consults. It was extracted from
// the postgres root (issue #7794) so the targeted-maintenance family (#7648)
// can nest behind the same seam.
//
// A pass discovers evidence with relationships.DiscoverEvidence over
// anchor-scoped facts, commits it in bounded per-repository-batch
// transactions that each hold only their own repositories' exclusive
// maintenance locks, then publishes backward-evidence readiness and the
// partition memo in a per-partition fan-in. No step holds a fleet-wide lock.
// The memo gate lets later passes skip partitions whose evidence already
// committed under the current catalog fingerprint, and the whole-pass fan-in
// then leaves those partitions unpublished when the pass inserted no evidence
// under them and their readiness row exists.
//
// Store carries the engine's durable handles: the database, the transaction
// beginner, the batch-size and worker-count overrides, the clock, the logger,
// and the instruments, plus the seams to root-owned behavior the engine must
// not import: the catalog loader, the evidence-store and phase-store
// constructors, and the post-commit phase wake (#11104), which re-wakes the
// exact-phase waits a readiness publication satisfies after its transaction
// commits.
// The root IngestionStore builds a Store with all seams supplied; the
// exported entry points the rest of the program uses stay methods on
// IngestionStore in the parent package and delegate here.
//
// ListDeployableUnitReopenCandidatesQuery and its fragments gate the
// deployable_unit_correlation reopen on the input fingerprint the item's last
// success recorded (#8283); RecordDeployableUnitReopenFingerprintQuery is the
// claim-fenced write that records it. The generic ListCorpusReopenCandidates
// builders extend the same gate to workload_materialization and
// service_catalog_correlation (#10877).
//
// DecideSuccessor, DecideDeltaFileUnion, and DecideNonCarriedLoaderFailure
// hold the verdict of the #7926 destructive-successor backstop (#8750, #12590).
// A full successor is compared with the prior generation's collector rows,
// never rows a reducer wrote back into it; when a full AWS successor falls
// under half after a transient whole-service loader failure on a non-carried
// service, DecideSuccessor requests a probe and DecideNonCarriedLoaderFailure
// compares the surviving non-warning facts against the remaining comparable
// prior rows. A git delta successor is sized by the file-level union it will
// project over its anchor generation: a zero-query lower bound stores ordinary
// deltas, and only a delta that may remove most of the anchor's files is
// probed and refused on its exact union. The functions do no I/O; the root
// supplies the counts and records the decision.
//
// Terraform remote-state reads (#12701) are not resolved by DiscoverEvidence.
// Store.LoadTerraformRemoteState, a required TerraformRemoteStateLoader port
// the root fills with tfstate's canonical reader-and-owner index, is called
// once per pass; RunAllRelationshipEvidence returns
// ErrTerraformRemoteStateLoaderRequired when it is nil and fails the pass on a
// load error. The whole pass resolves every read and adds the evidence under
// the reader repository before the batch writer runs, so it is written,
// published, and reopened like discovered evidence. The step ignores the
// partition memo: a memo-hit partition that gains a row is un-skipped by the
// inserted-row revision. RecordTerraformRemoteStateResolution is the shared
// signal for both passes.
//
// Remote-state evidence is retracted, not insert-only (#12724). When an owner
// drops or moves a key, or a second owner makes it ambiguous, the reader's
// active generation still holds the old row. The pass plans a retraction for
// each reader the index observed (TerraformRemoteStateRetractionFor,
// Store.WithTerraformRemoteStateRetraction). Inside the reader's batch, after
// the snapshot guard, EvidenceStore.RetractTerraformRemoteStateEvidence deletes
// the reader's TERRAFORM_REMOTE_STATE READS_CONFIG_FROM rows outside the
// pass's own keep set. The keep set uses the insert's evidence_id digest, so
// an unchanged pass deletes nothing. A reader observed at a different
// generation than the batch's lock-time generation is skipped and counted
// (remote_state_retract_skipped_stale_index), so a superseded generation is
// never mutated. Deleted rows count as changed rows, which un-skips the memo
// and reopens the reader's items like an insert.
//
// Terraform module-source evidence follows the same retraction contract on
// partitions whose source facts were loaded in full (#13678): both the whole
// pass (TerraformModuleSourceRetractionForSnapshot, when non-degraded) and the
// targeted pass (TerraformModuleSourceRetractionForTargeted, excluding
// memo-skipped and parked partitions) install Store.WithTerraformModuleSourceRetraction
// so EvidenceStore.RetractTerraformModuleSourceEvidence deletes stale
// TERRAFORM_MODULE_SOURCE USES_MODULE rows outside the pass's keep set,
// counts deleted rows as changed (reopening deployment_mapping), and records
// terraform_module_source_evidence_deleted.
//
// One oversized partition cannot fail the pass (#11536). When a
// partition's own fact load breaches the fact-load budget — a byte-budget
// breach on the streaming loaders, or the raw SQLSTATE 57014 the deferred
// per-partition query returns under its 120s statement_timeout, both
// classified by isFactLoadBudgetParkError — the fan-out parks only that
// (scope_id, generation_id) partition: its facts are excluded, it is
// removed from the load snapshot and the memo skip-set (so neither the
// batch guard, the fan-in, nor the reopen gate can publish or credit it),
// and the pass returns the typed PartitionLoadPark as degraded state.
// Healthy siblings commit, publish, and memoize normally; the parked
// partition has no memo row, so a later pass always reloads it. The
// classification is retryable, never fatal: a budget breach is not a
// deferred_relationship_maintenance_failure, and the ingester does not
// count a parked pass as one. Every non-budget load error keeps the
// fail-loud first-error latch and sibling cancel. A parked load ends its
// fact_load block degraded, logs deferred_backfill_partition_parked per
// partition (the line names the scope; the
// eshu_dp_deferred_backfill_partitions_parked_total counter carries only
// reason=fact_load_budget_exceeded), and a parked whole pass completes as
// deferred_backfill_completed_parked, never the clean completed line.
//
// The package imports the db contracts and the leaf facts, relationships,
// reducer contract, scope, and telemetry packages, never the parent postgres
// package.
//
// Anchor-scoped relationship fact loads (LoadAnchorScopedRelationshipFactsBudget,
// StreamAnchorScopedRelationshipFactsByPartition) execute the v3 keyed path
// unconditionally (#12922): both Query A (keyed um_*) and Query B (keyed exact
// reference_tokens && $1::text[]) run against relationship_reference_candidate_keys
// without probing backfill completion markers. Migrations 532i-532k (#12920)
// retired the 13 GB fact_records_anchor_payload_trgm_idx trigram GIN leaves, so
// v3 exact-token GIN (relationship_reference_candidate_keys_tokens_gin_idx) is
// the sole indexed anchor path while LIKE ANY remains only for oversized anchors
// (> MaxCatalogReferenceTokenBytes). The partition-streaming entry point
// (StreamAnchorScopedRelationshipFactsByPartition, #12941) merges
// partition-ordered sources in COLLATE "C" (scope_id, generation_id, fact_id)
// order so each partition is delivered once with deduplicated facts, and
// enforces budget.MaxBytes per partition rather than cumulatively across the
// fleet. The per-commit budget loader uses the same single-pass source at
// v3 (#13037, loadKeyedFactsWholeLoadBudget) but charges budget.MaxBytes
// cumulatively across the whole load, counting the breaching row in its
// stats before returning ErrRelationshipFactLoadBudgetExceeded.
// With v3 ready the source is single-pass (#12951):
// ListKeyedUnconditionalMarkerCandidateKeysQuery and
// ListKeyedCatalogAnchorCandidateKeysQuery each run once per call in their own
// short guarded snapshot and return only (scope_id, generation_id, fact_id)
// keys, resolving active generations only for the matched scopes. The keys
// are merged and deduplicated in Go, and HydratePartitionRelationshipFactRecordsQuery
// loads them in chunks of at most pageSize consecutive keys that may span
// partitions, returned in key order, through a two-arm UNION ALL of exact
// (domain_family, fact_id) primary-key probes: the code arm for
// fact_kind IN ('content', 'file') and the cloud_infra arm for
// fact_kind = 'gcp_cloud_relationship', stopping at the first match
// (LIMIT 1) with no domain_family IS NULL arm. WithExcludedPartitions (#12960) drops
// caller-excluded partitions before v3 hydration (and before legacy budget
// checks) so already-loaded owed partitions never exhaust budget.MaxBytes on
// self-matches. budget.MaxBytes is charged per partition row by
// row across chunk boundaries. Key memory is O(total candidate keys); payload
// memory stays O(one chunk). Oversized
// anchors add a keyset-paged legacy LIKE ANY stream to the merge, and below
// v3 the #12941 keyset streams run unchanged. visit always runs on the
// caller's ctx: only key scans and hydration chunks charge the fetch budget.
package backfill
