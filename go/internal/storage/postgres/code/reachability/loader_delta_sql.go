// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

const (
	// DeltaLoadOutcomeLoaded reports that an active delta candidate resolved its
	// lineage chain and produced an effective active edge snapshot.
	DeltaLoadOutcomeLoaded = "loaded"
	// DeltaLoadOutcomeBaseUnavailable reports that an active delta candidate
	// failed closed because its lineage chain or base full run was missing,
	// pruned, incomplete, cyclic, or over-depth.
	DeltaLoadOutcomeBaseUnavailable = "base_unavailable"

	// maxDeltaReachabilityChainDepth bounds the number of incremental delta
	// generations folded over one base full generation.
	maxDeltaReachabilityChainDepth = 32
	// maxDeltaReachabilityChainLinks is the maximum total links [F, D1..Dk]
	// (MaxDeltaChainDepth + 1).
	maxDeltaReachabilityChainLinks = maxDeltaReachabilityChainDepth + 1
)

const deltaReachabilityTargetGenerationSQL = `
SELECT g.generation_id,
       g.status,
       g.is_delta,
       coalesce(nullif(btrim(g.source_commit_sha), ''), '') AS source_commit_sha,
       coalesce(nullif(btrim(g.delta_baseline_commit_sha), ''), '') AS delta_baseline_commit_sha,
       coalesce(nullif(btrim(g.delta_union_base_commit_sha), ''), '') AS delta_union_base_commit_sha,
       coalesce(g.payload->>'delta_incremental', '') = 'true' AS delta_incremental,
       g.activated_at,
       (g.status = 'active' AND s.active_generation_id = g.generation_id) AS still_active
FROM scope_generations AS g
JOIN ingestion_scopes AS s
  ON s.scope_id = g.scope_id
WHERE g.scope_id = $1
  AND g.generation_id = $2
`

const deltaReachabilityLegacyFullBaseSQL = `
SELECT generation_id,
       status,
       is_delta,
       coalesce(nullif(btrim(source_commit_sha), ''), '') AS source_commit_sha,
       activated_at
FROM scope_generations
WHERE scope_id = $1
  AND is_delta = false
  AND activated_at IS NOT NULL
  AND status IN ('active', 'completed', 'superseded')
  AND source_commit_sha = $2
ORDER BY (status IN ('active', 'completed')) DESC, ingested_at DESC, generation_id DESC
LIMIT 1
`

// deltaReachabilityFencedChainSQL walks backward from an incremental fenced
// delta generation Dk to its root full generation F at union_base ($3),
// stepping strictly backward in (activated_at, generation_id) with a visited
// cycle guard and a depth cap of $4 (MaxDeltaChainDepth + 1).
const deltaReachabilityFencedChainSQL = `
WITH RECURSIVE chain AS (
    SELECT g.generation_id,
           g.status,
           g.is_delta,
           coalesce(nullif(btrim(g.source_commit_sha), ''), '') AS source_commit_sha,
           coalesce(nullif(btrim(g.delta_baseline_commit_sha), ''), '') AS delta_baseline_commit_sha,
           g.activated_at,
           1 AS depth,
           ARRAY[g.generation_id] AS visited
    FROM scope_generations AS g
    WHERE g.scope_id = $1
      AND g.generation_id = $2
      AND g.is_delta = true
      AND g.activated_at IS NOT NULL
    UNION ALL
    SELECT prev.generation_id,
           prev.status,
           prev.is_delta,
           coalesce(nullif(btrim(prev.source_commit_sha), ''), '') AS source_commit_sha,
           coalesce(nullif(btrim(prev.delta_baseline_commit_sha), ''), '') AS delta_baseline_commit_sha,
           prev.activated_at,
           chain.depth + 1 AS depth,
           chain.visited || prev.generation_id AS visited
    FROM chain
    CROSS JOIN LATERAL (
        SELECT p.generation_id,
               p.status,
               p.is_delta,
               p.source_commit_sha,
               p.delta_baseline_commit_sha,
               p.activated_at
        FROM scope_generations AS p
        WHERE p.scope_id = $1
          AND p.activated_at IS NOT NULL
          AND p.status IN ('active', 'completed', 'superseded')
          AND p.source_commit_sha = chain.delta_baseline_commit_sha
          AND NOT (p.generation_id = ANY(chain.visited))
          AND (
              p.activated_at < chain.activated_at
              OR (p.activated_at = chain.activated_at AND p.generation_id < chain.generation_id)
          )
          AND (p.is_delta = true OR p.source_commit_sha = $3)
        ORDER BY p.activated_at DESC,
                 (NOT p.is_delta AND p.source_commit_sha = $3) DESC,
                 (p.status IN ('active', 'completed')) DESC,
                 p.generation_id DESC
        LIMIT 1
    ) AS prev
    WHERE chain.is_delta = true
      AND chain.delta_baseline_commit_sha <> ''
      AND chain.depth < $4
)
SELECT generation_id, status, is_delta, source_commit_sha, activated_at
FROM chain
ORDER BY depth DESC
`

const deltaReachabilityUnfencedBaseSQL = `
SELECT generation_id,
       status,
       is_delta,
       coalesce(nullif(btrim(source_commit_sha), ''), '') AS source_commit_sha,
       activated_at
FROM scope_generations
WHERE scope_id = $1
  AND is_delta = false
  AND activated_at IS NOT NULL
  AND status IN ('active', 'completed', 'superseded')
  AND (
      activated_at < $2
      OR (activated_at = $2 AND generation_id < $3)
  )
ORDER BY activated_at DESC, generation_id DESC
LIMIT 1
`

const deltaReachabilityUnfencedDeltasSQL = `
SELECT generation_id,
       status,
       is_delta,
       coalesce(nullif(btrim(source_commit_sha), ''), '') AS source_commit_sha,
       activated_at
FROM scope_generations
WHERE scope_id = $1
  AND is_delta = true
  AND activated_at IS NOT NULL
  AND status IN ('active', 'completed', 'superseded')
  AND (
      activated_at > $2
      OR (activated_at = $2 AND generation_id > $3)
  )
  AND (
      activated_at < $4
      OR (activated_at = $4 AND generation_id <= $5)
  )
ORDER BY activated_at ASC, generation_id ASC
LIMIT $6
`

const deltaReachabilityVerifyBaseFullRunSQL = `
SELECT acceptance.source_run_id
FROM shared_projection_acceptance AS acceptance
JOIN scope_generations AS generation
  ON generation.generation_id = acceptance.generation_id
 AND generation.scope_id = acceptance.scope_id
WHERE acceptance.scope_id = $1
  AND acceptance.acceptance_unit_id = $2
  AND acceptance.generation_id = $3
  AND ` + CompleteRunGateSQL + `
ORDER BY acceptance.updated_at DESC, acceptance.source_run_id DESC
LIMIT 1
`

const deltaReachabilityVerifyIntermediateRunsSQL = `
SELECT acceptance.generation_id, acceptance.source_run_id
FROM shared_projection_acceptance AS acceptance
JOIN scope_generations AS generation
  ON generation.generation_id = acceptance.generation_id
 AND generation.scope_id = acceptance.scope_id
WHERE acceptance.scope_id = $1
  AND acceptance.acceptance_unit_id = $2
  AND acceptance.generation_id = ANY($3::text[])
  AND ` + ReachabilityRunGateSQL + `
ORDER BY acceptance.generation_id ASC, acceptance.updated_at DESC, acceptance.source_run_id DESC
`

const deltaReachabilityRetentionPrunedSQL = `
SELECT EXISTS (
    SELECT 1
    FROM generation_retention_events AS event
    WHERE event.scope_id_hash = $1
      AND event.generation_id_hash = ANY($2::text[])
)
`

const deltaReachabilityRepositoryFactsSQL = `
SELECT generation_id, fact_kind, payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = ANY($2::text[])
  AND domain_family = 'code'
  AND fact_kind IN ('repository', 'repositoryFact')
`

const deltaReachabilityChainEdgesSQL = `
WITH links AS (
    SELECT generation_id, source_run_id
    FROM unnest($3::text[], $4::text[]) AS t(generation_id, source_run_id)
)
SELECT intent.generation_id,
       intent.payload->>'caller_entity_id' AS source_entity_id,
       intent.payload->>'callee_entity_id' AS target_entity_id,
       coalesce(nullif(intent.payload->>'relationship_type', ''), 'CALLS') AS relationship_type,
       coalesce(nullif(intent.payload->>'resolution_method', ''), 'unspecified') AS resolution_method,
       coalesce(nullif(intent.payload->>'caller_file', ''), nullif(intent.payload->>'source_file', ''), '') AS source_file,
       coalesce(nullif(intent.payload->>'callee_file', ''), '') AS callee_file,
       coalesce(nullif(intent.payload->>'callee_symbol', ''), '') AS callee_symbol,
       coalesce(nullif(intent.payload->>'callee_entity_type', ''), '') AS callee_entity_type,
       coalesce(nullif(intent.payload->>'full_name', ''), '') AS full_name,
       coalesce(nullif(btrim(intent.payload->>'callee_repo_id'), ''), nullif(btrim(intent.payload->>'target_repo_id'), ''), '') AS callee_repo_id
FROM links
JOIN shared_projection_intents AS intent
  ON intent.scope_id = $1
 AND intent.acceptance_unit_id = $2
 AND intent.source_run_id = links.source_run_id
 AND intent.generation_id = links.generation_id
 AND intent.projection_domain = 'code_calls'
 AND intent.completed_at IS NOT NULL
WHERE NOT intent.is_refresh_intent
  AND coalesce(intent.payload->>'action', '') <> 'refresh'
  AND intent.payload->>'caller_entity_id' <> ''
  AND intent.payload->>'callee_entity_id' <> ''
UNION ALL
SELECT intent.generation_id,
       intent.payload->>'child_entity_id' AS source_entity_id,
       intent.payload->>'parent_entity_id' AS target_entity_id,
       coalesce(nullif(intent.payload->>'relationship_type', ''), 'INHERITS') AS relationship_type,
       coalesce(nullif(intent.payload->>'resolution_method', ''), 'unspecified') AS resolution_method,
       coalesce(nullif(intent.payload->>'child_path', ''), '') AS source_file,
       '' AS callee_file,
       '' AS callee_symbol,
       '' AS callee_entity_type,
       '' AS full_name,
       coalesce(nullif(btrim(intent.payload->>'parent_repo_id'), ''), nullif(btrim(intent.payload->>'target_repo_id'), ''), '') AS callee_repo_id
FROM links
JOIN shared_projection_intents AS intent
  ON intent.scope_id = $1
 AND intent.acceptance_unit_id = $2
 AND intent.source_run_id = links.source_run_id
 AND intent.generation_id = links.generation_id
 AND intent.projection_domain = 'inheritance_edges'
 AND intent.completed_at IS NOT NULL
WHERE NOT intent.is_refresh_intent
  AND coalesce(intent.payload->>'action', '') <> 'refresh'
  AND intent.payload->>'child_entity_id' <> ''
  AND intent.payload->>'parent_entity_id' <> ''
`

const deltaReachabilityLiveEntityIDsSQL = `
SELECT entity_id
FROM content_entities
WHERE entity_id = ANY($1::text[])
`

const deltaReachabilityModifiedFileEntitiesSQL = `
SELECT entity_id,
       relative_path,
       entity_name,
       entity_type,
       coalesce(nullif(btrim(metadata->>'scip_symbol'), ''), '') AS scip_symbol
FROM content_entities
WHERE repo_id = $1
  AND relative_path = ANY($2::text[])
`
