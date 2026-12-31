// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"strings"

	reducerroot "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ResolveRepoActiveGenerationsQuery resolves a batch of canonical repository
// graph IDs to their active (scope_id, generation_id) pairs.
//
// Rather than scanning every scope_generations row through a corpus-wide
// DISTINCT ON CTE, candidate_scopes bounds the search to:
//
//   - Arm 1: exact canonical git repository scopes
//     (scope.GitRepositoryScopePrefix || target.repo_id) via
//     ingestion_scopes_pkey, intentionally excluding branch-pinned
//     repository_ref ("@<ref>") scopes so non-default-branch snapshots cannot
//     shadow canonical repositories.
//   - Arm 2: non-prefixed, non-vulnerability_intelligence scopes (covering
//     synthetic or legacy scopes whose scope_id does not carry the git prefix,
//     including empty or NULL scope_kind via IS DISTINCT FROM).
//
// For each candidate scope, latest_generations resolves
// COALESCE(scope.active_generation_id, latest_gen.generation_id) through a
// single-row LATERAL index lookup on scope_generations_scope_latest_lookup_idx
// (issue #11986), then probes fact_records for fact_kind = 'repository' and
// matches repo_id = ANY($1).
const ResolveRepoActiveGenerationsQuery = `WITH candidate_scopes AS (
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    JOIN unnest($1::text[]) AS target(repo_id)
      ON scope.scope_id = '` + scope.GitRepositoryScopePrefix + `' || target.repo_id
    UNION
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE CASE
            WHEN scope.scope_kind IS DISTINCT FROM '` + string(scope.KindVulnerabilityIntelligence) + `'
              THEN scope.scope_id NOT LIKE '` + scope.GitRepositoryScopePrefix + `%'
            ELSE FALSE
          END
),
latest_generations AS (
    SELECT
        scope.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM candidate_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
)
SELECT DISTINCT ON (repo_id)
    repo_id,
    fact.scope_id,
    fact.generation_id
FROM (
    SELECT
        COALESCE(
            fact.payload->>'repo_id',
            fact.payload->>'graph_id',
            fact.payload->>'name',
            ''
        ) AS repo_id,
        fact.scope_id,
        fact.generation_id,
        fact.observed_at,
        fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest
      ON latest.scope_id = fact.scope_id
     AND latest.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'repository'
) AS fact
WHERE repo_id = ANY($1)
ORDER BY repo_id, observed_at DESC, fact_id DESC
`

// RepoScopeResolver resolves repository graph IDs to their active scope and
// generation identities. Implements reducerroot.DeploymentRepoScopeResolver.
type RepoScopeResolver struct {
	DB db.Queryer
}

// ResolveRepoActiveGenerations returns the active scope and generation for each
// requested repository graph ID. Repositories without an active generation are
// omitted from the result.
func (r RepoScopeResolver) ResolveRepoActiveGenerations(
	ctx context.Context,
	repoIDs []string,
) (map[string]reducerroot.RepoScopeIdentity, error) {
	if r.DB == nil || len(repoIDs) == 0 {
		return nil, nil
	}

	rows, err := r.DB.QueryContext(ctx, ResolveRepoActiveGenerationsQuery, repoIDs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]reducerroot.RepoScopeIdentity, len(repoIDs))
	for rows.Next() {
		var repoID, scopeID, generationID string
		if err := rows.Scan(&repoID, &scopeID, &generationID); err != nil {
			return nil, err
		}
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			continue
		}
		result[repoID] = reducerroot.RepoScopeIdentity{
			ScopeID:      scopeID,
			GenerationID: generationID,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
