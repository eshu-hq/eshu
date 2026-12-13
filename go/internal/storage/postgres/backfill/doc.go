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
// signal for both passes. Evidence stays insert-only, so a row whose owner
// later drops or moves the key stays until the reader's next generation.
//
// The package imports the db contracts and the leaf facts, relationships,
// reducer contract, scope, and telemetry packages, never the parent postgres
// package.
//
// Anchor-scoped relationship fact loads (LoadAnchorScopedRelationshipFactsBudget)
// probe relationship_reference_candidate_keys_backfill_markers once per call:
// when v3 is ready both Query A (keyed um_*) and Query B (keyed exact
// reference_tokens && $1::text[]) run against relationship_reference_candidate_keys;
// when only v2 is ready Query A stays keyed while Query B falls back to
// fact_records_anchor_payload_trgm_idx; otherwise the legacy single LIKE ANY
// query runs fail-open (#12019, #12533).
package backfill
