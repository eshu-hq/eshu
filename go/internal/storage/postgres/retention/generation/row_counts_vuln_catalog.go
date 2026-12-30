// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

// generationRetentionRowCountsVulnCatalogArms count the two normalized
// vulnerability catalog key tables (#11943 Stage 2B-1), vuln_catalog_package_index
// and vuln_catalog_cpe_index. Each carries a generation_id foreign key that
// cascades from scope_generations on generation_id alone, so each arm is
// generation-only and counts exactly the rows the cascade deletes, like
// generationRetentionRowCountsOwedArm. Each probes its (generation_id) btree
// (vuln_catalog_package_index_gen_fk_idx, vuln_catalog_cpe_index_gen_fk_idx),
// the same index the cascade delete probes, so the cost follows the batch.
// Without these arms BatchRowLimit and the retention events under-counted the
// prune (#13647).
const generationRetentionRowCountsVulnCatalogArms = `
UNION ALL
SELECT candidate.generation_id, 'vuln_catalog_package_index' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN vuln_catalog_package_index AS row
  ON row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
UNION ALL
SELECT candidate.generation_id, 'vuln_catalog_cpe_index' AS table_name, COUNT(row.generation_id) AS row_count
FROM generation_retention_row_counts AS candidate
LEFT JOIN vuln_catalog_cpe_index AS row
  ON row.generation_id = candidate.generation_id
GROUP BY candidate.generation_id
`
