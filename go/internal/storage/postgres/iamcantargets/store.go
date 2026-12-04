// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iamcantargets

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// candidateScopesQuery samples the readiness of every AWS scope that could hold
// a requested CAN_PERFORM target (#6785, #12027): same account ($1), matching
// either a 3-part regional scope (aws:<account>:<region>) or a 4-part
// service-slice scope (aws:<account>:<region>:<slice>), filtered by requested
// regions ($2) or any region when $3 is true (for regionless S3 bucket ARNs),
// excluding the permission's own scope ($4). Per scope it returns the active
// generation, whether that generation is in status 'active', whether
// aws_resource_materialization committed CloudResource nodes for it, and
// whether any generation is still 'pending'.
//
// Measured before landing (#12027, PostgreSQL 18.7, real 440-migration schema,
// force_generic_plan, 25 100 seeded scopes across 50 accounts x 17 regions x 6
// scopes + 20 000 git, 75 300 seeded generations): regional 7.433 ms (5 matched
// scopes), account-wide S3 8.656 ms (101 matched scopes). The per-candidate
// probes use index scans on scope_generations_scope_generation_idx,
// graph_projection_phase_state_pkey, and scope_generations_scope_idx.
const candidateScopesQuery = `
WITH candidates AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id LIKE 'aws:' || $1 || ':%'
      AND split_part(scope.scope_id, ':', 2) = $1
      AND scope.scope_id <> $4
      AND scope.scope_id ~ '^aws:[^:]+:[^:]+(:[^:]+)?$'
      AND ($3::boolean OR split_part(scope.scope_id, ':', 3) = ANY($2::text[]))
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

// batchedTargetFactsQuery loads the exact requested aws_resource target ARNs
// ($4) across every sampled active (scope_id, active_generation_id) pair
// ($1/$2) in one round trip (#12027), avoiding per-scope N+1 round trips when
// an S3 target spans regions and service slices.
//
// Measured before landing (PostgreSQL 18.7, real 440-migration schema,
// force_generic_plan, 40 800 aws_resource facts): regional 5 scopes / 3 ARNs =
// 0.092 ms (1 round trip vs 5 per-scope queries totaling 0.119 ms); account-wide
// S3 101 scopes / 17 ARNs = 0.766 ms (1 round trip vs 101 per-scope queries
// totaling 2.414 ms). Uses Nested Loop -> Index Scan on
// fact_records_scope_generation_keyset_idx.
const batchedTargetFactsQuery = `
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
  AND fact.payload ->> 'arn' = ANY($4::text[])
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// FactLister is kept for backwards compatibility with callers wiring a fact
// store beside DB; Store now executes batchedTargetFactsQuery directly over DB
// in one round trip across all active candidate scopes (#12027).
type FactLister interface {
	ListFactsByKindAndPayloadValue(
		ctx context.Context,
		scopeID string,
		generationID string,
		factKind string,
		payloadKey string,
		payloadValues []string,
	) ([]facts.Envelope, error)
}

// Store implements iamcan.CrossScopeTargetLoader over Postgres. It samples
// candidate-scope readiness first, then reads only the requested exact ARNs
// across all active candidate scopes pinned to the generation IDs that sample
// saw, so a generation that activates mid-call is never judged against the
// committed flag of a different generation.
type Store struct {
	DB    db.Queryer
	Facts FactLister
}

// LoadCrossScopeTargets answers one bounded cross-scope request. Reads are
// bounded by account, requested region (or account-wide for regionless S3),
// and exact ARN; an empty request issues no query.
func (s Store) LoadCrossScopeTargets(
	ctx context.Context,
	request iamcan.CrossScopeTargetRequest,
) (iamcan.CrossScopeTargetSnapshot, error) {
	if len(request.Targets) == 0 {
		return iamcan.CrossScopeTargetSnapshot{}, nil
	}
	if s.DB == nil {
		return iamcan.CrossScopeTargetSnapshot{}, fmt.Errorf("iam can_perform cross-scope target store requires a database")
	}

	regions, anyRegion, arns := collectTargetFilters(request.Targets)
	scopes, err := s.listCandidateScopes(ctx, request, regions, anyRegion)
	if err != nil {
		return iamcan.CrossScopeTargetSnapshot{}, err
	}
	snapshot := iamcan.CrossScopeTargetSnapshot{Scopes: scopes, Resources: make(map[string][]facts.Envelope)}

	activeScopeIDs := make([]string, 0, len(scopes))
	activeGenIDs := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if !scope.GenerationActive || scope.ActiveGenerationID == "" {
			continue
		}
		activeScopeIDs = append(activeScopeIDs, scope.ScopeID)
		activeGenIDs = append(activeGenIDs, scope.ActiveGenerationID)
	}
	if len(activeScopeIDs) == 0 || len(arns) == 0 {
		return snapshot, nil
	}

	resources, err := s.loadTargetFactsBatch(ctx, activeScopeIDs, activeGenIDs, arns)
	if err != nil {
		return iamcan.CrossScopeTargetSnapshot{}, err
	}
	snapshot.Resources = resources
	return snapshot, nil
}

func collectTargetFilters(targets []iamcan.CrossScopeTarget) (regions []string, anyRegion bool, arns []string) {
	regionSet := make(map[string]struct{}, len(targets))
	arnSet := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		if target.ARN != "" {
			arnSet[target.ARN] = struct{}{}
		}
		if target.Region == "" {
			anyRegion = true
		} else {
			regionSet[target.Region] = struct{}{}
		}
	}
	regions = make([]string, 0, len(regionSet))
	for region := range regionSet {
		regions = append(regions, region)
	}
	sort.Strings(regions)
	arns = make([]string, 0, len(arnSet))
	for arn := range arnSet {
		arns = append(arns, arn)
	}
	sort.Strings(arns)
	return regions, anyRegion, arns
}

func (s Store) listCandidateScopes(
	ctx context.Context,
	request iamcan.CrossScopeTargetRequest,
	regions []string,
	anyRegion bool,
) ([]iamcan.CrossScopeTargetScope, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		candidateScopesQuery,
		request.AccountID,
		array.StringArray(regions),
		anyRegion,
		request.ExcludeScopeID,
	)
	if err != nil {
		return nil, fmt.Errorf("list cross-scope iam can_perform target scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var scopes []iamcan.CrossScopeTargetScope
	for rows.Next() {
		var scope iamcan.CrossScopeTargetScope
		if err := rows.Scan(
			&scope.ScopeID,
			&scope.ActiveGenerationID,
			&scope.GenerationActive,
			&scope.NodesCommitted,
			&scope.GenerationPending,
		); err != nil {
			return nil, fmt.Errorf("scan cross-scope iam can_perform target scope: %w", err)
		}
		scopes = append(scopes, scope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cross-scope iam can_perform target scopes: %w", err)
	}
	return scopes, nil
}

func (s Store) loadTargetFactsBatch(
	ctx context.Context,
	scopeIDs []string,
	generationIDs []string,
	arns []string,
) (map[string][]facts.Envelope, error) {
	rows, err := s.DB.QueryContext(
		ctx,
		batchedTargetFactsQuery,
		array.StringArray(scopeIDs),
		array.StringArray(generationIDs),
		cloud.AWSResourceFactKind,
		array.StringArray(arns),
	)
	if err != nil {
		return nil, fmt.Errorf("load cross-scope aws_resource targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	resources := make(map[string][]facts.Envelope)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan cross-scope aws_resource target: %w", scanErr)
		}
		resources[envelope.ScopeID] = append(resources[envelope.ScopeID], envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cross-scope aws_resource targets: %w", err)
	}
	return resources, nil
}
