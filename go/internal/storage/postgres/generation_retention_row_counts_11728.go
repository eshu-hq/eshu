// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// generationRetentionRowCountsOwedArm counts deferred_maintenance_reopen_owed,
// the #11728 owed set of the bounded maintenance reopen wave. Its
// generation_id foreign key cascades from scope_generations on generation_id
// alone, so the arm is generation-only and counts exactly the cascaded rows.
// It probes deferred_maintenance_reopen_owed_generation_idx (migration 369),
// the same index the cascade delete probes.
const generationRetentionRowCountsOwedArm = `
UNION ALL
SELECT candidate.generation_id, 'deferred_maintenance_reopen_owed' AS table_name, COUNT(owed.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN deferred_maintenance_reopen_owed AS owed
  ON owed.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`

// generationRetentionRowCountsArgoCDScopeIndexArm counts
// argocd_manifest_scope_index (#11942, migration 405). Its PRIMARY KEY is
// (scope_id, generation_id), matching deferred_backfill_partition_memo, so
// joining through scope_generations probes the primary key index-only.
const generationRetentionRowCountsArgoCDScopeIndexArm = `
UNION ALL
SELECT candidate.generation_id, 'argocd_manifest_scope_index' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN scope_generations AS generation
  ON generation.generation_id = candidate.generation_id
LEFT JOIN argocd_manifest_scope_index AS row
  ON row.scope_id = generation.scope_id
 AND row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`
