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
// argocd_manifest_scope_index (#11942, migration 407). Its generation_id
// foreign key cascades from scope_generations on generation_id alone, so the
// arm probes argocd_manifest_scope_index_generation_idx directly, matching
// generationRetentionRowCountsOwedArm.
const generationRetentionRowCountsArgoCDScopeIndexArm = `
UNION ALL
SELECT candidate.generation_id, 'argocd_manifest_scope_index' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN argocd_manifest_scope_index AS row
  ON row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`

// generationRetentionRowCountsTerraformProvidersArm counts
// terraform_provider_declarations (#12225, migration 452). Its generation_id
// foreign key cascades from scope_generations on generation_id alone, so the
// arm probes terraform_provider_declarations_generation_idx directly.
const generationRetentionRowCountsTerraformProvidersArm = `
UNION ALL
SELECT candidate.generation_id, 'terraform_provider_declarations' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN terraform_provider_declarations AS row
  ON row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`

// generationRetentionRowCountsTerraformModulesArm counts
// terraform_module_declarations (#12225, migration 452). Its generation_id
// foreign key cascades from scope_generations on generation_id alone, so the
// arm probes terraform_module_declarations_generation_idx directly.
const generationRetentionRowCountsTerraformModulesArm = `
UNION ALL
SELECT candidate.generation_id, 'terraform_module_declarations' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN terraform_module_declarations AS row
  ON row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`
