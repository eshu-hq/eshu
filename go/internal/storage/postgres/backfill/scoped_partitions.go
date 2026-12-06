// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file enumerates the (scope_id, generation_id) partitions the
// deferred-backfill fact load fans out over: the partition type, its listing
// query, and its loader. The per-partition load itself lives in scoped_load.go.
// ScopeGenerationPartition identifies one (scope_id, generation_id) the deferred
// relationship backfill's fact load fans out over (issue #3710). Each partition is
// one scope's latest generation; the pair is the partition key, so two scopes that
// would collapse to the same derived repo_id stay distinct.
type ScopeGenerationPartition struct {
	ScopeID      string
	GenerationID string
}

// excludedNonRelationshipScopeKindsSQL lists every durable ingestion_scopes.scope_kind
// whose collectors cannot emit content, file, or gcp_cloud_relationship facts (or,
// for repository_ref, are isolated from canonical graph projection). Built from
// scope.Kind* constants so the SQL predicate stays in compile-time lockstep with
// go/internal/scope. Using a denylist with (scope.scope_kind NOT IN (...) OR
// scope.scope_kind IS NULL) keeps column MCV statistics usable by the planner
// (unlike wrapping scope_kind in COALESCE), drops >95% of fleet scopes (chiefly
// vulnerability_intelligence), and keeps repository scopes, GCP account scopes,
// future relationship-bearing scope kinds, and synthetic test fixtures with NULL
// or empty scope_kind intact (issue #11830).
const excludedNonRelationshipScopeKindsSQL = "" +
	"'" + string(scope.KindCICDRun) + "', " +
	"'" + string(scope.KindCluster) + "', " +
	"'" + string(scope.KindContainerRegistryRepository) + "', " +
	"'" + string(scope.KindDocumentationSource) + "', " +
	"'" + string(scope.KindEventTrigger) + "', " +
	"'" + string(scope.KindJiraSite) + "', " +
	"'" + string(scope.KindPackageRegistry) + "', " +
	"'" + string(scope.KindPagerDutyAccount) + "', " +
	"'" + string(scope.KindRegion) + "', " +
	"'" + string(scope.KindRepositoryRef) + "', " +
	"'" + string(scope.KindSBOMAttestation) + "', " +
	"'" + string(scope.KindScannerWorker) + "', " +
	"'" + string(scope.KindSecurityAlert) + "', " +
	"'" + string(scope.KindStateSnapshot) + "', " +
	"'" + string(scope.KindVaultCluster) + "', " +
	"'" + string(scope.KindVulnerabilityIntelligence) + "'"

// ExcludedNonRelationshipScopeKindsSQL exports excludedNonRelationshipScopeKindsSQL
// so package-postgres shard and coverage scans share the exact scope-kind filter.
const ExcludedNonRelationshipScopeKindsSQL = excludedNonRelationshipScopeKindsSQL

// ActiveScopeGenerationPartitionsQuery lists every relationship-eligible
// (scope_id, generation_id) matching the COALESCE(active_generation_id, newest
// scope_generations row) contract. The deferred relationship backfill's
// per-scope fact load (issue #3710) partitions on this set rather than on
// ActiveRepositoryGenerationsQuery: the latter filters fact_kind =
// 'repository', so it covers only git scopes and silently omits cloud scopes
// (for example gcp:project:...:relationship:global, scope_kind = 'account')
// that carry gcp_cloud_relationship facts but no repository fact. Keying on
// the (scope_id, generation_id) PAIR also avoids repo_id collapse.
//
// Driving from ingestion_scopes filtered by (scope.scope_kind NOT IN (...) OR
// scope.scope_kind IS NULL) and probing scope_generations_scope_latest_lookup_idx
// through a single-row LATERAL lookup (issues #11830, #11986) drops >95% of
// fleet scopes (chiefly vulnerability_intelligence and repository_ref) before
// touching scope_generations.
const ActiveScopeGenerationPartitionsQuery = `SELECT
    scope.scope_id,
    COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
FROM ingestion_scopes AS scope
JOIN LATERAL (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = scope.scope_id
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
) AS latest_gen ON TRUE
WHERE (scope.scope_kind NOT IN (` + excludedNonRelationshipScopeKindsSQL + `) OR scope.scope_kind IS NULL)
  AND COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
ORDER BY scope.scope_id, generation_id
`

// LoadActiveScopeGenerationPartitions returns the (scope_id, generation_id)
// pairs for every relationship-eligible scope's latest generation, sorted by
// (scope_id, generation_id) for a deterministic fan-out order. It is the
// partition source for the deferred relationship backfill's per-scope fact load
// (issue #3710): unlike LoadActiveRepositoryGenerations it does not filter to
// fact_kind = 'repository', so cloud scopes that carry gcp_cloud_relationship
// facts but no repository fact are still partitioned, and it keys on the
// (scope_id, generation_id) pair so no two scopes collapse. Non-relationship
// scope kinds listed in excludedNonRelationshipScopeKindsSQL (chiefly
// vulnerability_intelligence and repository_ref) are excluded (issue #11830),
// matching ActiveRepositoryGenerationsQuery so every content/file/
// gcp_cloud_relationship fact on a canonical scope remains reachable through
// some partition.
//
// The partition set is a start-of-pass snapshot (a single read, not a serializable
// transaction). A generation that activates after the snapshot but before the
// per-scope queries run is picked up on the next deferred pass, since readiness is
// republished each pass; this matches the visibility window of the prior single
// corpus scan and is not a regression.
func LoadActiveScopeGenerationPartitions(
	ctx context.Context,
	queryer db.Queryer,
) ([]ScopeGenerationPartition, error) {
	if queryer == nil {
		return nil, nil
	}

	rows, err := queryer.QueryContext(ctx, ActiveScopeGenerationPartitionsQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var partitions []ScopeGenerationPartition
	for rows.Next() {
		var partition ScopeGenerationPartition
		if err := rows.Scan(&partition.ScopeID, &partition.GenerationID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(partition.ScopeID) == "" || strings.TrimSpace(partition.GenerationID) == "" {
			continue
		}
		partitions = append(partitions, partition)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return partitions, nil
}
