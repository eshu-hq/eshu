// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	querySummaryLoadGlobalExposureTargets = "aws_relationship_load_global_exposure_targets"
	querySummaryLoadCloudflareWAFRulesets = "aws_relationship_load_cloudflare_waf_rulesets"

	defaultGlobalExposureTargetLimit = 10000
	defaultCloudflareScopeLimit      = 1000
	defaultCloudflareWAFRulesetLimit = 10000
)

// globalExposureTargetFactsQuery loads committed active aws-global CloudFront
// and WAFv2 resources/relationships for an AWS account via
// fact_records_scope_generation_idx on each committed (scope_id, generation_id).
const globalExposureTargetFactsQuery = `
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
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM active_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
WHERE fact.fact_kind = ANY($3::text[])
  AND fact.is_tombstone = FALSE
  AND (
      (fact.fact_kind = 'aws_resource'
       AND fact.payload->>'resource_type' IN ('aws_cloudfront_distribution', 'aws_wafv2_web_acl'))
      OR
      (fact.fact_kind = 'aws_relationship'
       AND fact.payload->>'relationship_type' IN ('cloudfront_distribution_uses_waf_web_acl', 'wafv2_web_acl_protects_resource'))
  )
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// cloudflareWAFRulesetsQuery anchors active Cloudflare scopes via
// ingestion_scopes_source_idx (source_system = 'cloudflare') and probes
// fact_records_scope_generation_idx for active cloudflare_waf_ruleset facts.
const cloudflareWAFRulesetsQuery = `
WITH active_cloudflare_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id AS generation_id
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = scope.active_generation_id
    WHERE scope.source_system = 'cloudflare'
      AND scope.active_generation_id IS NOT NULL
      AND generation.status = 'active'
    ORDER BY scope.scope_id ASC
    LIMIT $1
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
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM active_cloudflare_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
WHERE fact.fact_kind = $2
  AND fact.is_tombstone = FALSE
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// LoadGlobalExposureTargets implements cloudjoin.GlobalExposureTargetLoader,
// loading committed aws-global CloudFront and WAFv2 facts for accountID so
// regional ALBs join cross-region CloudFront distributions in Phase 2.
func (s RelationshipTargetStore) LoadGlobalExposureTargets(
	ctx context.Context,
	accountID, excludeScopeID string,
) ([]facts.Envelope, error) {
	account := strings.TrimSpace(accountID)
	if account == "" || strings.Contains(account, ":") {
		return nil, fmt.Errorf("aws global exposure target lookup requires non-empty account id")
	}
	scopes, err := s.ListSiblingScopes(ctx, account, "aws-global", excludeScopeID)
	if err != nil {
		return nil, err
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
		return nil, nil
	}

	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadGlobalExposureTargets)
	rows, err := s.DB.QueryContext(
		queryCtx,
		globalExposureTargetFactsQuery,
		array.StringArray(activeScopeIDs),
		array.StringArray(activeGenIDs),
		array.StringArray([]string{cloud.AWSResourceFactKind, cloud.AWSRelationshipFactKind}),
		defaultGlobalExposureTargetLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("load aws-global indirect exposure targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanFactEnvelopes(rows, "aws-global indirect exposure target")
}

// LoadCloudflareWAFRulesets implements cloudjoin.CloudflareWAFLoader, loading
// active non-tombstoned cloudflare_waf_ruleset facts from Postgres.
func (s RelationshipTargetStore) LoadCloudflareWAFRulesets(ctx context.Context) ([]facts.Envelope, error) {
	if s.DB == nil {
		return nil, fmt.Errorf("cloudflare waf ruleset loader requires a database")
	}
	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadCloudflareWAFRulesets)
	rows, err := s.DB.QueryContext(
		queryCtx,
		cloudflareWAFRulesetsQuery,
		defaultCloudflareScopeLimit,
		factschema.FactKindCloudflareWAFRuleset,
		defaultCloudflareWAFRulesetLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("load active cloudflare_waf_ruleset facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanFactEnvelopes(rows, "cloudflare_waf_ruleset")
}

func scanFactEnvelopes(rows db.Rows, label string) ([]facts.Envelope, error) {
	var envs []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan %s: %w", label, scanErr)
		}
		envs = append(envs, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", label, err)
	}
	return envs, nil
}
