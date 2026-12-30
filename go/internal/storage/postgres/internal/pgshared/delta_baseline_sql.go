// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

// ActiveGenerationPredicate selects a scope's active generation. The delta
// sync baseline read below and the projector's delta-baseline fence
// (deltaBaselineFenceQuery, #7319) share it, so the commit a delta is diffed
// from and the commit the fence compares it with come from the same rule. The
// destructive-successor guard's active read (#8750) uses it too.
const ActiveGenerationPredicate = `status = 'active'
  AND activated_at IS NOT NULL`

// DeltaSyncBaselineQuery reads what a git delta sync diffs from (#8780), in
// one statement and so one snapshot, always as exactly one row:
//
//   - active_*: the scope's active generation, the one whose content the
//     graph holds. Its commit is the #7319 fence commit a delta records as
//     delta_baseline_commit_sha. Projector Ack supersedes the previous active
//     generation and activates the new one in one transaction, so a reader
//     sees exactly one of them. A generation superseded while still pending
//     never activated (#7317), so it is never the active row. When no
//     generation is active the columns are empty and the caller takes the
//     full-snapshot path. Served by the partial unique index
//     scope_generations_active_scope_idx as a single-row lookup.
//   - newest_full_commit_sha: the newest activated full generation's commit,
//     the union base the delta's changed set is diffed from. It uses the
//     projected_full rule of fullReconcileStateQuery. Generation retention's
//     delta_base CTE keeps the same row for a delta-active scope (#7802)
//     provided no activated full carries a status outside
//     (active,completed,superseded); a mismatch refuses fail-closed
//     to a forced full.
//     An ordered LIMIT 1 read on scope_generations_scope_latest_lookup_idx.
const DeltaSyncBaselineQuery = `
SELECT COALESCE(active.source_commit_sha, ''),
       COALESCE(active.is_delta, false),
       COALESCE(projected.source_commit_sha, '')
FROM (SELECT 1) AS one
LEFT JOIN LATERAL (
    SELECT source_commit_sha, is_delta
    FROM scope_generations
    WHERE scope_id = $1
      AND ` + ActiveGenerationPredicate + `
    LIMIT 1
) AS active ON true
LEFT JOIN LATERAL (
    SELECT projected.source_commit_sha
    FROM scope_generations AS projected
    WHERE projected.scope_id = $1
      AND projected.is_delta = false
      AND projected.activated_at IS NOT NULL
      AND projected.status IN ('active', 'completed', 'superseded')
    ORDER BY projected.ingested_at DESC, projected.generation_id DESC
    LIMIT 1
) AS projected ON true
`
