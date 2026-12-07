// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import "github.com/eshu-hq/eshu/go/internal/projector/canonical"

// TerraformStateTracksStateEdgeCypher links the uniquely owning config-declared
// TerraformBackend node to every TerraformStateResource node projected from its
// resolved remote or local state snapshot. Both endpoints are indexed by their
// uid uniqueness constraints (`TerraformBackend(uid)` and
// `TerraformStateResource(uid)`), preventing monorepo fan-out even when a repo
// contains multiple TerraformBackend blocks across roots.
const TerraformStateTracksStateEdgeCypher = `UNWIND $rows AS row
MATCH (b:TerraformBackend {uid: row.backend_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (b)-[e:TRACKS_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.scope_id = row.scope_id,
    e.generation_id = row.generation_id`

// TerraformStateTracksStateEdgeParts builds the batched TRACKS_STATE edge write
// for state resources whose backend ownership resolved uniquely
// (OwnershipOutcome == TerraformStateOwnershipResolved) to an identifiable
// TerraformBackend node UID (OwningBackendUID != ""). Fails closed on
// ambiguous/unowned backends and duplicate matching backend declarations.
func TerraformStateTracksStateEdgeParts(mat canonical.CanonicalMaterialization, batchSize int) []Part {
	rows := make([]map[string]any, 0, len(mat.TerraformStateResources))
	for _, row := range mat.TerraformStateResources {
		if row.OwnershipOutcome != canonical.TerraformStateOwnershipResolved ||
			row.OwningRepoID == "" ||
			row.OwningBackendUID == "" {
			continue
		}
		rows = append(rows, map[string]any{
			"uid":           row.UID,
			"backend_uid":   row.OwningBackendUID,
			"scope_id":      mat.ScopeID,
			"generation_id": mat.GenerationID,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return BatchedParts(
		TerraformStateTracksStateEdgeCypher,
		rows,
		batchSize,
		"TRACKS_STATE",
		mat,
	)
}
