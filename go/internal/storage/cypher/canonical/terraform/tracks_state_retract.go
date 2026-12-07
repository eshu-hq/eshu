// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import "github.com/eshu-hq/eshu/go/internal/projector/canonical"

// TerraformStateTracksStateEdgeRetractCypher deletes a stale TRACKS_STATE edge
// whose TerraformStateResource endpoint was refreshed this generation
// (s.scope_id = $scope_id AND s.generation_id = $generation_id) when ownership
// was lost, moved to a different TerraformBackend node, or became ambiguous.
// Anchored on TerraformStateResource.uid ($uids excludes transient resolver
// failures so existing edges survive temporary Postgres outages).
// Inside CALL {}, importing WITH s followed by WITH s WHERE ... creates the
// Neo4j 2026.08.1 planner boundary that forces NodeUniqueIndexSeek(Locking)
// (180 dbhits vs 3,161 NodeIndexScan at 3,000 nodes).
const TerraformStateTracksStateEdgeRetractCypher = `MATCH (s:TerraformStateResource)
WHERE s.uid IN $uids
CALL {
  WITH s
  WITH s
  WHERE s.scope_id = $scope_id
    AND s.generation_id = $generation_id
  MATCH (s)<-[e:TRACKS_STATE]-(:TerraformBackend)
  WHERE e.evidence_source = 'projector/tfstate'
    AND e.generation_id <> $generation_id
  DELETE e
}`

// TerraformStateTracksStateEdgeRetractParts builds the generation-gated
// stale-TRACKS_STATE-edge retraction for non-first generations.
func TerraformStateTracksStateEdgeRetractParts(mat canonical.CanonicalMaterialization, batchSize int) []Part {
	return terraformStateResourceEdgeRetractParts(
		mat,
		batchSize,
		TerraformStateTracksStateEdgeRetractCypher,
		"TRACKS_STATE",
		"retract_stale_tracks_state_edge",
	)
}
