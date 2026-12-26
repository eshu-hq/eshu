// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package deltachain owns cycle-safe PostgreSQL delta-chain resolution,
// retention-event probing, read-surface SQL templates, overlay candidate
// folding, and successor-guard anchor file-set resolution for Eshu's
// incremental delta indexing (v2) and legacy cumulative (#7797/#8780) delta
// readers.
//
// Invariants:
//   - Dependency direction is strictly one-way: parent storage/postgres and
//     sibling leaf packages import deltachain; deltachain never imports
//     storage/postgres.
//   - Every chain walk caps recursion at MaxDepth (32 deltas, 33 generations
//     including the root full generation F), steps strictly backward in
//     activation chronology (activated_at, generation_id), and carries a
//     visited generation_id array so commit-SHA cycles from git reverts cannot
//     loop.
//   - Mixed fenced-to-unfenced transitions (F(A) -> D1(B, fenced) ->
//     D2(dirty, unfenced)) follow baseline_sha -> source_commit_sha whenever
//     the current link is fenced and step by activation chronology when both
//     the target union base and the current link baseline are empty.
//   - Every superseded prior link in [F, D1, ..., D(k-1)] is probed against
//     generation_retention_events via BasePrunedQuery; any recorded prune or
//     probe error fails closed with *projector.DeltaBaseMissingError.
//   - Batch chain resolution (ResolveBatch) resolves any number of reached
//     incremental delta scopes in at most two SQL statements (one batched
//     recursive CTE over unnest($1, $2) plus at most one batched retention
//     probe over all superseded prior links).
//   - Successor-guard anchor sizing computes both the anchor live file count
//     and the touched-file intersection over the same effective live file set
//     folded across [F, D1, ..., D(k-1)], and resolves unfenced incremental
//     filesystem anchors via the newest prior activated full generation.
package deltachain
