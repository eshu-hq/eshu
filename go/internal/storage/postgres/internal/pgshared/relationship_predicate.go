// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

// IncompleteScopeRelationshipGenerationsPredicate matches the active scopes
// holding the corpus fence: a retired-or-pending current generation, or no
// generation row with live deployment_mapping work that could still produce
// one. Shared by the boolean completeness query and the holder-listing query
// below so the two cannot drift apart (#6730).
const IncompleteScopeRelationshipGenerationsPredicate = `
  s.status = 'active'
    AND (
      EXISTS (
        SELECT 1
        FROM relationship_generations AS rg
        WHERE rg.scope = s.scope_id
          AND rg.generation_id = s.active_generation_id
          AND rg.status <> 'active'
      )
      OR (
        NOT EXISTS (
          SELECT 1
          FROM relationship_generations AS rg
          WHERE rg.scope = s.scope_id
            AND rg.generation_id = s.active_generation_id
        )
        AND EXISTS (
          SELECT 1
          FROM fact_work_items AS w
          WHERE w.stage = 'reducer'
            AND w.domain = 'deployment_mapping'
            AND w.scope_id = s.scope_id
            AND w.status IN ('pending', 'claimed', 'running', 'retrying')
        )
      )
    )
`
