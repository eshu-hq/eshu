// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reset clears the Postgres dedup state that would otherwise stop
// a graph rebuild-from-facts at source-local structure (#4594).
//
// Eshu's graph is a projection: throw it away, keep Postgres, and a refinalize
// replays every recoverable generation to rebuild it: each active scope's active
// generation, and each failed scope's newest failed generation (#7116). That worked for source-local
// structure and stopped there, because five pieces of Postgres state outlive a
// graph wipe and each one tells the pipeline the work is already done.
//
//  1. Succeeded reducer work items. A re-projection re-derives every reducer
//     intent, but the enqueue is ON CONFLICT (work_item_id) DO NOTHING and the
//     ids are stable, so each one collides with its succeeded row and is dropped.
//     The projector's intent_enqueue log line reports enqueued_count 0 and the
//     domain never runs again.
//  2. Shared projection intents with completed_at set. The partition workers
//     drain only completed_at IS NULL, and the upsert's COALESCE deliberately
//     refuses to reopen a completed row.
//  3. Graph projection phase rows, which assert that canonical nodes are
//     committed. After a wipe that assertion is false, and it is the worst kind
//     of false: the edge Cypher is MATCH-only, so work admitted on a stale
//     readiness answer matches nothing, writes nothing, and still acks succeeded.
//  4. Active relationship generations. The phase wipe does not touch
//     relationship_generations, so without retirement the re-projection's
//     resolved read keeps serving the prior wave's rows as current truth.
//  5. Shared projection acceptance rows (#7673). They grant the
//     repo_dependency lane projection authority for the refinalized
//     generation, so without clearing them the lane keeps writing edges for
//     history instead of rebuilding. The re-projection's intent commits
//     re-advance them from first principles.
//
// Both dedup guards stay exactly as they are. They are correct for ordinary
// operation, where every shard drain, reopen, and retry depends on completed
// work staying completed. What this package adds is a reset scoped to the
// generations a refinalize is actually rebuilding, issued once by the recovery
// path, in the same transaction as the projector re-enqueue.
//
// ApplyPreRetirement and RetireResolutionGenerations are the reset entry
// points; Counts reports what they cleared. The ordered coordination around it
// — ReadAffectedGenerations, WaitForReducerDrain,
// AcquireReducerClaimFence in claim_fence.go, EnqueueProjectorWork, and
// AssertRetirementFenced in refinalize.go — is part of the same contract: the caller runs the sequence in
// its transaction around Apply, so every statement binds the one generation set
// read first. That one read also classifies every scope it could not cover
// (recovery.SkipReason*), so the skipped-scope report describes the same
// snapshot as the covered set. The generation read also returns is_delta for
// each covered generation (#7797): a delta carries only the files that changed
// since its baseline, so re-projecting it onto a wiped graph restores only
// those files. Generations.DeltaActive classifies those pairs with
// recovery.IsGitDefaultBranchScope, and RequestReindex records a
// per-repository reindex watermark for each git default-branch scope among
// them, in the same transaction, so a git ingester's scheduled selection forces
// a full re-parse when it next syncs the repository. retry.go applies the
// bounded claim-fence retry policy (55P03/40P01); after acquisition, the
// caller context governs commit. Ordered per-target-scope FOR NO KEY UPDATE
// row locks on non-terminal reducer fact_work_items rows
// (RefinalizeReducerClaimFenceQuery), paired with exclusive per-scope
// reducer-enqueue advisory locks and a second row-lock pass, fence claim
// UPDATEs (which skip locked rows via FOR UPDATE SKIP LOCKED without stalling
// unrelated scopes), concurrent ReducerQueue.Enqueue inserts on target scopes,
// and the SELECT FOR UPDATE used by exact-claim relationship publication for
// only the final recheck, reset, retirement, and commit window (#6184 P1
// review, #12919). AssertRetirementFenced always rechecks live leases before
// commit to also close rolling-upgrade skew.
//
// A refinalize transaction runs at Postgres's default READ COMMITTED
// isolation, so a statement that re-derived the generation set would get its
// own snapshot, and an ingester activating a generation mid-refinalize could
// leave the enqueue rebuilding one generation while the resets cleared
// another. One read, every statement binds it.
//
// Why the reducer rows are DELETED rather than reset to pending: a pending row
// is claimable immediately, before the projector re-run that owns its inputs has
// committed anything. In ordinary operation a reducer intent exists only because
// the projector already emitted it, after the canonical node write; resetting to
// pending breaks that causality and lets a handler write into a wiped graph and
// ack succeeded, which is the same silent-incompleteness defect this package
// exists to fix. Deleting restores first-ingest semantics: the work exists again
// only once its producer has run. It also avoids a second trap --
// reset-to-pending violates
// fact_work_items_container_image_identity_v2_status_check, which ties status to
// container_image_identity_v2_authorized_status, so a blind status rewrite fails
// on exactly the rows that carry that coupled column family.
package reset
