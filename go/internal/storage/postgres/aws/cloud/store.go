// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// candidateSiblingScopesQuery samples readiness of canonical AWS scopes sharing
// one (account_id, region) pair ($1, $2), excluding the caller's scope ($3).
// account_scopes MATERIALIZED narrows ingestion_scopes via
// ingestion_scopes_source_idx (source_system = 'aws') before split_part shape
// validation enforces 3-part aws:<account>:<region> or 4-part
// aws:<account>:<region>:<slice> scope IDs with exact region equality.
const candidateSiblingScopesQuery = `
WITH account_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.source_system = 'aws'
      AND $1 <> ''
      AND $2 <> ''
      AND position(':' IN $1) = 0
      AND position(':' IN $2) = 0
      AND starts_with(scope.scope_id, 'aws:' || $1 || ':' || $2)
      AND scope.scope_id <> $3
),
candidates AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM account_scopes AS scope
    WHERE split_part(scope.scope_id, ':', 3) = $2
      AND (
          scope.scope_id = 'aws:' || $1 || ':' || $2
          OR (
              split_part(scope.scope_id, ':', 4) <> ''
              AND scope.scope_id = 'aws:' || $1 || ':' || $2 || ':' || split_part(scope.scope_id, ':', 4)
          )
      )
)
SELECT candidate.scope_id,
       COALESCE(candidate.active_generation_id, '') AS active_generation_id,
       COALESCE(active.status = 'active', FALSE) AS generation_active,
       EXISTS (
           SELECT 1 FROM graph_projection_phase_state AS phase
           WHERE phase.scope_id = candidate.scope_id
             AND phase.acceptance_unit_id = 'aws_resource_materialization:' || candidate.scope_id
             AND phase.source_run_id = candidate.active_generation_id
             AND phase.generation_id = candidate.active_generation_id
             AND phase.keyspace = 'cloud_resource_uid'
             AND phase.phase = 'canonical_nodes_committed'
       ) AS nodes_committed,
       EXISTS (
           SELECT 1 FROM scope_generations AS pending
           WHERE pending.scope_id = candidate.scope_id
             AND pending.status = 'pending'
       ) AS generation_pending
FROM candidates AS candidate
LEFT JOIN scope_generations AS active
  ON active.scope_id = candidate.scope_id
 AND active.generation_id = candidate.active_generation_id
ORDER BY candidate.scope_id
`

// batchedSiblingTargetFactsQuery loads active aws_resource facts across the
// sampled active (scope_id, generation_id) sibling pairs ($1/$2) matching any
// requested trimmed ARN, resource_id, or correlation_anchors element ($4).
// Filtering on (scope_id, generation_id, fact_kind) engages
// fact_records_scope_generation_keyset_idx before per-row JSONB key checks.
const batchedSiblingTargetFactsQuery = `
WITH active_scopes AS MATERIALIZED (
    SELECT s.scope_id, s.generation_id
    FROM unnest($1::text[], $2::text[]) AS s(scope_id, generation_id)
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM active_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
 AND fact.fact_kind = $3
WHERE fact.is_tombstone = FALSE
  AND (
      btrim(COALESCE(fact.payload->>'arn', '')) = ANY($4::text[])
      OR btrim(COALESCE(fact.payload->>'resource_id', '')) = ANY($4::text[])
      OR EXISTS (
          SELECT 1
          FROM jsonb_array_elements_text(
              CASE WHEN jsonb_typeof(fact.payload->'correlation_anchors') = 'array'
                   THEN fact.payload->'correlation_anchors'
                   ELSE '[]'::jsonb
              END
          ) AS anchor(val)
          WHERE btrim(anchor.val) = ANY($4::text[])
      )
  )
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// RelationshipTargetStore implements cloudjoin.SiblingTargetLoader over Postgres.
type RelationshipTargetStore struct {
	DB db.Queryer
}

// LoadSiblingTargets loads matching aws_resource facts from active, node-committed
// sibling scopes sharing the exact (account_id, region) of the request.
func (s RelationshipTargetStore) LoadSiblingTargets(
	ctx context.Context,
	request cloudjoin.SiblingTargetRequest,
) (cloudjoin.SiblingTargetSnapshot, error) {
	keys := normalizeNonEmptyKeys(request.TargetKeys)
	if len(keys) == 0 {
		return cloudjoin.SiblingTargetSnapshot{}, nil
	}
	if s.DB == nil {
		return cloudjoin.SiblingTargetSnapshot{}, fmt.Errorf("aws relationship cross-scope target store requires a database")
	}
	account := strings.TrimSpace(request.AccountID)
	region := strings.TrimSpace(request.Region)
	if account == "" || region == "" || strings.Contains(account, ":") || strings.Contains(region, ":") {
		return cloudjoin.SiblingTargetSnapshot{}, fmt.Errorf("aws relationship cross-scope target lookup requires non-empty account and region")
	}

	scopes, err := s.listCandidateScopes(ctx, account, region, request.ExcludeScopeID)
	if err != nil {
		return cloudjoin.SiblingTargetSnapshot{}, err
	}
	snapshot := cloudjoin.SiblingTargetSnapshot{
		Scopes:    scopes,
		Resources: make(map[string][]facts.Envelope),
	}

	activeScopeIDs := make([]string, 0, len(scopes))
	activeGenIDs := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if !scope.GenerationActive || !scope.NodesCommitted || scope.ActiveGenerationID == "" {
			continue
		}
		activeScopeIDs = append(activeScopeIDs, scope.ScopeID)
		activeGenIDs = append(activeGenIDs, scope.ActiveGenerationID)
	}
	if len(activeScopeIDs) == 0 {
		return snapshot, nil
	}

	resources, err := s.loadTargetFactsBatch(ctx, activeScopeIDs, activeGenIDs, keys)
	if err != nil {
		return cloudjoin.SiblingTargetSnapshot{}, err
	}
	snapshot.Resources = resources
	return snapshot, nil
}

func (s RelationshipTargetStore) listCandidateScopes(
	ctx context.Context,
	accountID, region, excludeScopeID string,
) ([]cloudjoin.SiblingTargetScope, error) {
	rows, err := s.DB.QueryContext(ctx, candidateSiblingScopesQuery, accountID, region, excludeScopeID)
	if err != nil {
		return nil, fmt.Errorf("list cross-scope aws relationship target scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var scopes []cloudjoin.SiblingTargetScope
	for rows.Next() {
		var scope cloudjoin.SiblingTargetScope
		if err := rows.Scan(
			&scope.ScopeID,
			&scope.ActiveGenerationID,
			&scope.GenerationActive,
			&scope.NodesCommitted,
			&scope.GenerationPending,
		); err != nil {
			return nil, fmt.Errorf("scan cross-scope aws relationship target scope: %w", err)
		}
		scopes = append(scopes, scope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cross-scope aws relationship target scopes: %w", err)
	}
	return scopes, nil
}

func (s RelationshipTargetStore) loadTargetFactsBatch(
	ctx context.Context,
	scopeIDs, generationIDs, targetKeys []string,
) (map[string][]facts.Envelope, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		batchedSiblingTargetFactsQuery,
		array.StringArray(scopeIDs),
		array.StringArray(generationIDs),
		cloud.AWSResourceFactKind,
		array.StringArray(targetKeys),
	)
	if err != nil {
		return nil, fmt.Errorf("load cross-scope aws_resource relationship targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	resources := make(map[string][]facts.Envelope)
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan cross-scope aws_resource relationship target: %w", scanErr)
		}
		resources[env.ScopeID] = append(resources[env.ScopeID], env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cross-scope aws_resource relationship targets: %w", err)
	}
	return resources, nil
}

// ecsTfstateLookupSQL queries active terraform_state_resource rows for
// aws_ecs_service matching the requested ECS service names, bounded by LIMIT.
// Joins scope_generations with status = 'active' so stale and superseded
// state snapshots are excluded.
const ecsTfstateLookupSQL = `
SELECT
    btrim(COALESCE(fact.payload->'attributes'->>'name', '')) AS service_name,
    btrim(COALESCE(fact.payload->'attributes'->>'cluster', '')) AS cluster,
    btrim(COALESCE(fact.payload->>'repo_id', '')) AS repo_id,
    btrim(COALESCE(fact.payload->>'path', '')) AS path,
    btrim(COALESCE(fact.payload->>'address', '')) AS address,
    btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) AS service_arn
FROM scope_generations AS generation
JOIN fact_records AS fact
  ON fact.scope_id = generation.scope_id
 AND fact.generation_id = generation.generation_id
WHERE generation.status = 'active'
  AND fact.fact_kind = 'terraform_state_resource'
  AND fact.is_tombstone = FALSE
  AND COALESCE(fact.payload->>'resource_type', fact.payload->>'type') = 'aws_ecs_service'
  AND btrim(COALESCE(fact.payload->'attributes'->>'name', '')) = ANY($1::text[])
  AND btrim(COALESCE(fact.payload->'attributes'->>'cluster', '')) <> ''
ORDER BY fact.scope_id ASC, fact.payload->>'address' ASC, fact.fact_id ASC
LIMIT $2
`

// ECSTfstateStore serves bounded applied-state lookups for aws_ecs_service
// from active terraform_state_resource fact generations.
type ECSTfstateStore struct {
	Reader db.Queryer
	Limit  int
}

// NewECSTfstateStore binds an active terraform_state_resource reader with a
// safety limit. Non-positive limits default to cloudjoin.DefaultECSTfstateLookupCap.
func NewECSTfstateStore(reader db.Queryer, limit int) ECSTfstateStore {
	if limit <= 0 {
		limit = cloudjoin.DefaultECSTfstateLookupCap
	}
	return ECSTfstateStore{Reader: reader, Limit: limit}
}

// ListECSTfstateClaims implements cloudjoin.ECSTfstateLookup.
func (s ECSTfstateStore) ListECSTfstateClaims(
	ctx context.Context,
	serviceNames []string,
) (cloudjoin.ECSTfstateResult, error) {
	names := normalizeNonEmptyKeys(serviceNames)
	if len(names) == 0 {
		return cloudjoin.ECSTfstateResult{Complete: true}, nil
	}
	if s.Reader == nil {
		return cloudjoin.ECSTfstateResult{}, fmt.Errorf("ECS tfstate lookup reader is required")
	}
	limit := s.Limit
	if limit <= 0 {
		limit = cloudjoin.DefaultECSTfstateLookupCap
	}

	rows, err := s.Reader.QueryContext(ctx, ecsTfstateLookupSQL, array.StringArray(names), limit+1)
	if err != nil {
		return cloudjoin.ECSTfstateResult{}, fmt.Errorf("query active ECS terraform_state_resource claims: %w", err)
	}
	defer func() { _ = rows.Close() }()

	claims := make([]cloudjoin.ECSTfstateClaim, 0, min(len(names), limit))
	complete := true
	for rows.Next() {
		var claim cloudjoin.ECSTfstateClaim
		if scanErr := rows.Scan(
			&claim.Name,
			&claim.Cluster,
			&claim.RepoID,
			&claim.Path,
			&claim.Address,
			&claim.ServiceARN,
		); scanErr != nil {
			return cloudjoin.ECSTfstateResult{}, fmt.Errorf("scan ECS terraform_state_resource claim: %w", scanErr)
		}
		if len(claims) == limit {
			complete = false
			break
		}
		claims = append(claims, claim)
	}
	if err := rows.Err(); err != nil {
		return cloudjoin.ECSTfstateResult{}, fmt.Errorf("iterate ECS terraform_state_resource claims: %w", err)
	}
	if !complete {
		return cloudjoin.ECSTfstateResult{Claims: nil, Complete: false}, nil
	}
	return cloudjoin.ECSTfstateResult{Claims: claims, Complete: true}, nil
}

func normalizeNonEmptyKeys(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, key := range raw {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
