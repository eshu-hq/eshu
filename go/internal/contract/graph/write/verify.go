// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import (
	"context"
	"reflect"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/intent"
)

const batchRunsOnLegacyCleanupCypher = `UNWIND $rows AS row
MATCH (i:WorkloadInstance {id: row.instance_id})
MATCH (p:Platform {id: row.platform_id})
MATCH (i)-[rel:RUNS_ON]->(p)
WHERE rel.identity_key IS NULL
DELETE rel`

const batchRunsOnEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (i:WorkloadInstance {id: row.instance_id})
MATCH (p:Platform {id: row.platform_id})
MERGE (i)-[rel:RUNS_ON {identity_key: 'canonical'}]->(p)`

const batchRunsOnOwnedPropsCypher = `UNWIND $rows AS row
MATCH (i:WorkloadInstance {id: row.instance_id})
MATCH (p:Platform {id: row.platform_id})
MATCH (i)-[rel:RUNS_ON {identity_key: 'canonical'}]->(p)
WHERE rel.evidence_source IS NULL OR rel.evidence_source = row.evidence_source
SET rel.confidence = row.platform_confidence,
    rel.reason = 'Workload instance runs on inferred platform',
    rel.evidence_source = row.evidence_source,
    rel.source_tool = null`

// BatchRunsOnLegacyCleanupCypher deletes pre-keyed RUNS_ON edges before the
// keyed upsert runs. It is the single source of truth for the first
// statement of the materializer's atomic RUNS_ON replay group; the
// reducer's batchRuntimePlatformRunsOnLegacyIdentityCleanupCypher aliases
// it so the recognition predicate and the writer cannot drift apart.
const BatchRunsOnLegacyCleanupCypher = batchRunsOnLegacyCleanupCypher

// BatchRunsOnEdgeUpsertCypher establishes the shared RUNS_ON edge identity.
// It is the single source of truth for the second statement of the
// materializer's atomic RUNS_ON replay group; the reducer's
// batchRuntimePlatformRunsOnEdgeUpsertCypher aliases it.
const BatchRunsOnEdgeUpsertCypher = batchRunsOnEdgeUpsertCypher

// BatchRunsOnOwnedPropsCypher stamps the workload-owned RUNS_ON property
// tuple under the ownership predicate. It is the single source of truth for
// the third statement of the materializer's atomic RUNS_ON replay group;
// the reducer's batchRuntimePlatformRunsOnOwnedEdgePropertiesCypher aliases
// it.
const BatchRunsOnOwnedPropsCypher = batchRunsOnOwnedPropsCypher

// DeployableUnitEdgeVerifier proves every admitted edge row is present in the graph.
type DeployableUnitEdgeVerifier interface {
	VerifyDeployableUnitEdges(ctx context.Context, rows []intent.Row, evidenceSource string) error
}

// IsWorkloadRunsOnReplayGroup recognizes the materializer's exact atomic
// legacy-cleanup, keyed-identity, and owned-tuple write sequence.
func IsWorkloadRunsOnReplayGroup(group []Statement) bool {
	if len(group) != 3 ||
		group[0].Cypher != batchRunsOnLegacyCleanupCypher ||
		group[1].Cypher != batchRunsOnEdgeUpsertCypher ||
		group[2].Cypher != batchRunsOnOwnedPropsCypher {
		return false
	}
	if len(group[0].Parameters) != 1 ||
		len(group[1].Parameters) != 1 ||
		len(group[2].Parameters) != 1 {
		return false
	}
	rows, ok := group[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rows) == 0 ||
		!reflect.DeepEqual(rows, group[1].Parameters["rows"]) ||
		!reflect.DeepEqual(rows, group[2].Parameters["rows"]) {
		return false
	}
	seenPairs := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		for _, key := range []string{"instance_id", "platform_id", "evidence_source"} {
			value, ok := row[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				return false
			}
		}
		pair := row["instance_id"].(string) + "\x00" + row["platform_id"].(string)
		if previous, exists := seenPairs[pair]; exists && !reflect.DeepEqual(previous, row) {
			return false
		}
		seenPairs[pair] = row
	}
	return true
}
