// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"fmt"
	"strings"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// RetractTerraformModuleSourceEvidence deletes TERRAFORM_MODULE_SOURCE
// USES_MODULE rows sourced at sourceRepoID under generationID outside keep
// (#13678). Rides relationship_evidence_generation_idx on (generation_id,
// relationship_type) via RetractTerraformRemoteStateEvidenceSQL.
func RetractTerraformModuleSourceEvidence(
	ctx context.Context,
	database db.ExecQueryer,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	return retractEvidenceByKind(
		ctx,
		database,
		"terraform_module_source",
		generationID,
		sourceRepoID,
		relationships.RelUsesModule,
		relationships.EvidenceKindTerraformModuleSource,
		keep,
	)
}

// RetractTerraformModuleSourceEvidence deletes stale TERRAFORM_MODULE_SOURCE
// USES_MODULE evidence rows outside keep (#13678).
func (s EvidenceStore) RetractTerraformModuleSourceEvidence(
	ctx context.Context,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	return RetractTerraformModuleSourceEvidence(ctx, s.database, generationID, sourceRepoID, keep)
}

func retractEvidenceByKind(
	ctx context.Context,
	database db.ExecQueryer,
	label, generationID, sourceRepoID string,
	relType relationships.RelationshipType,
	evidenceKind relationships.EvidenceKind,
	keep []relationships.EvidenceFact,
) (int64, error) {
	if strings.TrimSpace(generationID) == "" || strings.TrimSpace(sourceRepoID) == "" {
		return 0, fmt.Errorf("retract %s evidence: generation and source repository are required", label)
	}
	keepIDs := make([]string, 0, len(keep))
	for _, fact := range keep {
		id, _, err := EvidenceFactID(generationID, fact)
		if err != nil {
			return 0, err
		}
		keepIDs = append(keepIDs, id)
	}
	result, err := database.ExecContext(ctx, RetractTerraformRemoteStateEvidenceSQL,
		generationID,
		string(relType),
		string(evidenceKind),
		sourceRepoID,
		keepIDs,
	)
	if err != nil {
		return 0, fmt.Errorf("retract %s evidence for generation %q: %w", label, generationID, err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("retract %s evidence rows affected: %w", label, err)
	}
	return deleted, nil
}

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
