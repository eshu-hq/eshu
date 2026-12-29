// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	cloudjoin "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// candidateSiblingScopesQuery samples readiness of canonical AWS scopes sharing
// one (account_id, region) pair ($1, $2), excluding the caller's scope ($3).
// account_scopes MATERIALIZED narrows ingestion_scopes via
// ingestion_scopes_aws_account_region_idx (source_system = 'aws',
// split_part(scope_id, ':', 2) = $1, split_part(scope_id, ':', 3) = $2)
// before split_part shape validation enforces 3-part aws:<account>:<region> or
// 4-part aws:<account>:<region>:<slice> scope IDs.
const candidateSiblingScopesQuery = `
WITH account_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.source_system = 'aws'
      AND $1 <> ''
      AND $2 <> ''
      AND position(':' IN $1) = 0
      AND position(':' IN $2) = 0
      AND split_part(scope.scope_id, ':', 2) = $1
      AND split_part(scope.scope_id, ':', 3) = $2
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
// The materialized inner arm probes fact_records_aws_resource_target_keys_v1_idx
// via literal fact_kind = 'aws_resource' (so even generic prepared plans match
// the partial index) before joining active_scopes. The domain_family =
// 'cloud_infra' literal prunes every other LIST partition (#11944):
// aws_resource maps to cloud_infra in facts.DomainFamilyForFactKind, and the
// writer stamps the same value via fact_domain_family(), so the predicate
// drops no authorized row.
const batchedSiblingTargetFactsQuery = `
WITH active_scopes AS MATERIALIZED (
    SELECT s.scope_id, s.generation_id
    FROM unnest($1::text[], $2::text[]) AS s(scope_id, generation_id)
),
matched_facts AS MATERIALIZED (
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
        COALESCE(fact.source_uri, '') AS source_uri,
        COALESCE(fact.source_record_id, '') AS source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind = 'aws_resource'
      AND fact.fact_kind = $3
      AND fact.domain_family = 'cloud_infra'
      AND fact.is_tombstone = FALSE
      AND eshu_aws_resource_target_keys_v1(fact.payload) && $4::text[]
    OFFSET 0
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
    fact.source_uri,
    fact.source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM matched_facts AS fact
JOIN active_scopes AS active
  ON active.scope_id = fact.scope_id
 AND active.generation_id = fact.generation_id
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// Closed db.query.summary read labels stamped on postgres.query spans (#12221).
const (
	querySummaryCandidateSiblingScopes = "aws_relationship_candidate_sibling_scopes"
	querySummaryLoadSiblingTargets     = "aws_relationship_load_sibling_targets"
	querySummaryECSListTfstateClaims   = "aws_ecs_list_tfstate_claims"
)

// RelationshipTargetStore implements cloudjoin.SiblingTargetLoader over Postgres.
type RelationshipTargetStore struct {
	DB                        db.Queryer
	GlobalExposureTargetLimit int
	CloudflareScopeLimit      int
	CloudflareWAFRulesetLimit int
	// CloudflareWAFCacheTTL configures the short-TTL LoadCloudflareWAFRulesets
	// cache (0 uses default 30s; < 0 disables caching; custom Cloudflare limits
	// also bypass the cache).
	CloudflareWAFCacheTTL time.Duration

	now     func() time.Time
	cfCache cloudflareWAFRulesetCache
}

// LoadSiblingTargets loads matching aws_resource facts from active, node-committed
// sibling scopes sharing the exact (account_id, region) of the request.
func (s *RelationshipTargetStore) LoadSiblingTargets(
	ctx context.Context,
	request cloudjoin.SiblingTargetRequest,
) (cloudjoin.SiblingTargetSnapshot[facts.Envelope], error) {
	if s == nil {
		return cloudjoin.SiblingTargetSnapshot[facts.Envelope]{}, fmt.Errorf("aws relationship cross-scope target store requires a database")
	}
	keys := normalizeNonEmptyKeys(request.TargetKeys)
	if len(keys) == 0 {
		return cloudjoin.SiblingTargetSnapshot[facts.Envelope]{}, nil
	}
	scopes, err := s.ListSiblingScopes(ctx, request.AccountID, request.Region, request.ExcludeScopeID)
	if err != nil {
		return cloudjoin.SiblingTargetSnapshot[facts.Envelope]{}, err
	}
	snapshot := cloudjoin.SiblingTargetSnapshot[facts.Envelope]{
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
		return cloudjoin.SiblingTargetSnapshot[facts.Envelope]{}, err
	}
	snapshot.Resources = resources
	return snapshot, nil
}

// ListSiblingScopes implements cloudjoin.SiblingScopeLister for cheap readiness
// polling without querying target facts.
func (s *RelationshipTargetStore) ListSiblingScopes(
	ctx context.Context,
	accountID, region, excludeScopeID string,
) ([]cloudjoin.SiblingTargetScope, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("aws relationship cross-scope target store requires a database")
	}
	account := strings.TrimSpace(accountID)
	trimmedRegion := strings.TrimSpace(region)
	if account == "" || trimmedRegion == "" || strings.Contains(account, ":") || strings.Contains(trimmedRegion, ":") {
		return nil, fmt.Errorf("aws relationship cross-scope target lookup requires non-empty account and region")
	}
	return s.listCandidateScopes(ctx, account, trimmedRegion, excludeScopeID)
}

func (s *RelationshipTargetStore) listCandidateScopes(
	ctx context.Context,
	accountID, region, excludeScopeID string,
) ([]cloudjoin.SiblingTargetScope, error) {
	queryCtx := db.WithQuerySummary(ctx, querySummaryCandidateSiblingScopes)
	rows, err := s.DB.QueryContext(queryCtx, candidateSiblingScopesQuery, accountID, region, excludeScopeID)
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

func (s *RelationshipTargetStore) loadTargetFactsBatch(
	ctx context.Context,
	scopeIDs, generationIDs, targetKeys []string,
) (map[string][]facts.Envelope, error) {
	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadSiblingTargets)
	rows, err := s.DB.QueryContext(
		queryCtx,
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
// Real terraformstate.Parse payloads carry address, mode, type, name, module,
// provider, and attributes (with AWS provider v5 ECS service ARN under
// attributes.id rather than attributes.arn), never repo_id or path. The LATERAL
// probe anchors on fact_records_terraform_state_ecs_service_name_idx via
// OFFSET 0 and enforces state_snapshot active-generation ownership + LIMIT $2
// inside the probe so superseded generations are filtered per candidate row
// without materializing an unbounded intermediate CTE.
const ecsTfstateLookupSQL = `
WITH requested_names AS (
    SELECT DISTINCT btrim(n) AS name
    FROM unnest($1::text[]) AS n
    WHERE btrim(n) <> ''
)
SELECT
    matched.scope_id,
    matched.service_name,
    matched.cluster,
    matched.address,
    matched.service_arn
FROM requested_names AS req
CROSS JOIN LATERAL (
    SELECT
        fact.fact_id,
        fact.scope_id,
        btrim(COALESCE(fact.payload->'attributes'->>'name', '')) AS service_name,
        btrim(COALESCE(fact.payload->'attributes'->>'cluster', '')) AS cluster,
        btrim(COALESCE(fact.payload->>'address', '')) AS address,
        COALESCE(
            NULLIF(btrim(COALESCE(fact.payload->'attributes'->>'arn', '')), ''),
            CASE
                WHEN btrim(COALESCE(fact.payload->'attributes'->>'id', '')) LIKE 'arn:%'
                THEN btrim(fact.payload->'attributes'->>'id')
                ELSE ''
            END
        ) AS service_arn
    FROM (
        SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.payload
        FROM fact_records AS fact
        WHERE fact.fact_kind = 'terraform_state_resource'
          AND fact.is_tombstone = FALSE
          AND fact.payload->>'type' = 'aws_ecs_service'
          AND btrim(COALESCE(fact.payload->'attributes'->>'name', '')) = req.name
          AND btrim(COALESCE(fact.payload->'attributes'->>'cluster', '')) <> ''
        OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.scope_kind = 'state_snapshot'
     AND scope.active_generation_id IS NOT NULL
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE generation.status = 'active'
    LIMIT $2
) AS matched
ORDER BY matched.scope_id ASC, matched.address ASC, matched.fact_id ASC
LIMIT $2
`

// ECSTfstateStore serves bounded applied-state lookups for aws_ecs_service
// from active terraform_state_resource fact generations.
type ECSTfstateStore struct {
	Reader          db.Queryer
	BackendResolver *tfstatebackend.Resolver
	Limit           int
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

	queryCtx := db.WithQuerySummary(ctx, querySummaryECSListTfstateClaims)
	rows, err := s.Reader.QueryContext(queryCtx, ecsTfstateLookupSQL, array.StringArray(names), limit+1)
	if err != nil {
		return cloudjoin.ECSTfstateResult{}, fmt.Errorf("query active ECS terraform_state_resource claims: %w", err)
	}
	defer func() { _ = rows.Close() }()

	claims := make([]cloudjoin.ECSTfstateClaim, 0, min(len(names), limit))
	complete := true
	for rows.Next() {
		var claim cloudjoin.ECSTfstateClaim
		if scanErr := rows.Scan(
			&claim.ScopeID,
			&claim.Name,
			&claim.Cluster,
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
	if err := s.resolveOwningRepositories(ctx, claims); err != nil {
		return cloudjoin.ECSTfstateResult{}, err
	}
	return cloudjoin.ECSTfstateResult{Claims: claims, Complete: true}, nil
}

func (s ECSTfstateStore) resolveOwningRepositories(ctx context.Context, claims []cloudjoin.ECSTfstateClaim) error {
	if s.BackendResolver == nil || len(claims) == 0 {
		return nil
	}
	keys := make([]tfstatebackend.BackendLocatorKey, 0, len(claims))
	claimKeys := make(map[int]tfstatebackend.BackendLocatorKey, len(claims))
	for i, claim := range claims {
		if key, ok := parseStateSnapshotScopeLocator(claim.ScopeID); ok {
			keys = append(keys, key)
			claimKeys[i] = key
		}
	}
	if len(keys) == 0 {
		return nil
	}
	resolutions, err := s.BackendResolver.ResolveConfigCommitsForBackends(ctx, keys)
	if err != nil {
		return fmt.Errorf("resolve ECS tfstate owning repositories: %w", err)
	}
	for i := range claims {
		key, ok := claimKeys[i]
		if !ok {
			continue
		}
		res, found := resolutions[key]
		if !found {
			continue
		}
		if errors.Is(res.Err, tfstatebackend.ErrAmbiguousBackendOwner) {
			claims[i].RepoAmbiguous = true
			continue
		}
		if res.Err == nil && strings.TrimSpace(res.Anchor.RepoID) != "" {
			claims[i].RepoID = strings.TrimSpace(res.Anchor.RepoID)
		}
	}
	return nil
}

func parseStateSnapshotScopeLocator(scopeID string) (tfstatebackend.BackendLocatorKey, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(scopeID), "state_snapshot:")
	if !ok {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	kind, hash, ok := strings.Cut(rest, ":")
	if !ok || strings.TrimSpace(kind) == "" || strings.TrimSpace(hash) == "" || strings.Contains(hash, ":") {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	return tfstatebackend.BackendLocatorKey{
		BackendKind: strings.TrimSpace(kind),
		LocatorHash: strings.TrimSpace(hash),
	}, true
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
