// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	querySummaryLoadGlobalExposureTargets = "aws_relationship_load_global_exposure_targets"
	querySummaryLoadCloudflareWAFScopes   = "aws_relationship_load_cloudflare_waf_scopes"
	querySummaryLoadCloudflareWAFRulesets = "aws_relationship_load_cloudflare_waf_rulesets"

	defaultGlobalExposureTargetLimit = 10000
	defaultCloudflareScopeLimit      = 1000
	defaultCloudflareWAFRulesetLimit = 10000
)

// globalExposureTargetFactsQuery loads committed active aws-global CloudFront
// and WAFv2 resources/relationships for an AWS account via two scalar
// fact_kind UNION ALL branches so both custom and generic plans probe
// fact_records_scope_generation_idx on each committed (scope_id, generation_id).
const globalExposureTargetFactsQuery = `
WITH active_scopes AS MATERIALIZED (
    SELECT s.scope_id, s.generation_id
    FROM unnest($1::text[], $2::text[]) AS s(scope_id, generation_id)
)
SELECT
    matched.fact_id,
    matched.scope_id,
    matched.generation_id,
    matched.fact_kind,
    matched.stable_fact_key,
    matched.schema_version,
    matched.collector_kind,
    matched.fencing_token,
    matched.source_confidence,
    matched.source_system,
    matched.source_fact_key,
    matched.source_uri,
    matched.source_record_id,
    matched.observed_at,
    matched.is_tombstone,
    matched.payload
FROM (
    (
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
        WHERE fact.fact_kind = $3
          AND fact.is_tombstone = FALSE
          AND fact.payload->>'resource_type' IN ('aws_cloudfront_distribution', 'aws_wafv2_web_acl')
        ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
        LIMIT $5
    )
    UNION ALL
    (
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
        WHERE fact.fact_kind = $4
          AND fact.is_tombstone = FALSE
          AND fact.payload->>'relationship_type' IN ('cloudfront_distribution_uses_waf_web_acl', 'wafv2_web_acl_protects_resource')
        ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
        LIMIT $5
    )
) AS matched
ORDER BY matched.scope_id ASC, matched.observed_at ASC, matched.fact_id ASC
LIMIT $5
`

// activeCloudflareScopesQuery anchors active Cloudflare scopes via
// ingestion_scopes_source_idx (source_system = 'cloudflare') and joins
// scope_generations via scope_generations_scope_generation_idx, fetching
// scopeLimit+1 rows so scope-level truncation is detected accurately.
const activeCloudflareScopesQuery = `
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
`

// cloudflareWAFRulesetsQuery probes fact_records_scope_generation_idx across
// sampled active Cloudflare (scope_id, generation_id) pairs for active
// cloudflare_waf_ruleset facts, bounded by LIMIT $4 (rulesetLimit+1).
const cloudflareWAFRulesetsQuery = `
WITH active_cloudflare_scopes AS MATERIALIZED (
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
FROM active_cloudflare_scopes AS active
JOIN fact_records AS fact
  ON fact.scope_id = active.scope_id
 AND fact.generation_id = active.generation_id
WHERE fact.fact_kind = $3
  AND fact.is_tombstone = FALSE
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

func effectiveQueryLimit(configured, fallback int) int {
	if configured > 0 {
		return configured
	}
	return fallback
}

// LoadGlobalExposureTargets implements cloudjoin.GlobalExposureTargetLoader,
// loading committed aws-global CloudFront and WAFv2 facts for accountID so
// regional ALBs join cross-region CloudFront distributions in Phase 2.
func (s RelationshipTargetStore) LoadGlobalExposureTargets(
	ctx context.Context,
	accountID, excludeScopeID string,
) (cloudjoin.GlobalExposureTargetResult, error) {
	account := strings.TrimSpace(accountID)
	if account == "" || strings.Contains(account, ":") {
		return cloudjoin.GlobalExposureTargetResult{}, fmt.Errorf("aws global exposure target lookup requires non-empty account id")
	}
	scopes, err := s.ListSiblingScopes(ctx, account, "aws-global", excludeScopeID)
	if err != nil {
		return cloudjoin.GlobalExposureTargetResult{}, err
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
		return cloudjoin.GlobalExposureTargetResult{}, nil
	}

	limit := effectiveQueryLimit(s.GlobalExposureTargetLimit, defaultGlobalExposureTargetLimit)
	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadGlobalExposureTargets)
	rows, err := s.DB.QueryContext(
		queryCtx,
		globalExposureTargetFactsQuery,
		array.StringArray(activeScopeIDs),
		array.StringArray(activeGenIDs),
		cloud.AWSResourceFactKind,
		cloud.AWSRelationshipFactKind,
		limit+1,
	)
	if err != nil {
		return cloudjoin.GlobalExposureTargetResult{}, fmt.Errorf("load aws-global indirect exposure targets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	envs, truncated, err := scanBoundedFactEnvelopes(rows, "aws-global indirect exposure target", limit)
	if err != nil {
		return cloudjoin.GlobalExposureTargetResult{}, err
	}
	if truncated {
		slog.WarnContext(
			ctx,
			"aws-global indirect exposure target query truncated at limit",
			slog.Int("limit", limit),
			slog.Int("scope_count", len(activeScopeIDs)),
		)
	}
	return cloudjoin.GlobalExposureTargetResult{Envelopes: envs, Truncated: truncated}, nil
}

// LoadCloudflareWAFRulesets implements cloudjoin.CloudflareWAFLoader, loading
// active non-tombstoned cloudflare_waf_ruleset facts from Postgres.
func (s RelationshipTargetStore) LoadCloudflareWAFRulesets(ctx context.Context) (cloudjoin.CloudflareWAFRulesetResult, error) {
	if s.DB == nil {
		return cloudjoin.CloudflareWAFRulesetResult{}, fmt.Errorf("cloudflare waf ruleset loader requires a database")
	}
	scopeLimit := effectiveQueryLimit(s.CloudflareScopeLimit, defaultCloudflareScopeLimit)
	scopeIDs, genIDs, scopesTruncated, err := s.loadActiveCloudflareScopes(ctx, scopeLimit)
	if err != nil {
		return cloudjoin.CloudflareWAFRulesetResult{}, err
	}
	if scopesTruncated {
		slog.WarnContext(
			ctx,
			"cloudflare active scope lookup truncated at limit",
			slog.Int("limit", scopeLimit),
		)
	}
	if len(scopeIDs) == 0 {
		return cloudjoin.CloudflareWAFRulesetResult{Truncated: scopesTruncated}, nil
	}

	rulesetLimit := effectiveQueryLimit(s.CloudflareWAFRulesetLimit, defaultCloudflareWAFRulesetLimit)
	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadCloudflareWAFRulesets)
	rows, err := s.DB.QueryContext(
		queryCtx,
		cloudflareWAFRulesetsQuery,
		array.StringArray(scopeIDs),
		array.StringArray(genIDs),
		factschema.FactKindCloudflareWAFRuleset,
		rulesetLimit+1,
	)
	if err != nil {
		return cloudjoin.CloudflareWAFRulesetResult{}, fmt.Errorf("load active cloudflare_waf_ruleset facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	envs, rulesetsTruncated, err := scanBoundedFactEnvelopes(rows, "cloudflare_waf_ruleset", rulesetLimit)
	if err != nil {
		return cloudjoin.CloudflareWAFRulesetResult{}, err
	}
	if rulesetsTruncated {
		slog.WarnContext(
			ctx,
			"cloudflare waf ruleset query truncated at limit",
			slog.Int("limit", rulesetLimit),
			slog.Int("scope_count", len(scopeIDs)),
		)
	}
	return cloudjoin.CloudflareWAFRulesetResult{
		Envelopes: envs,
		Truncated: scopesTruncated || rulesetsTruncated,
	}, nil
}

func (s RelationshipTargetStore) loadActiveCloudflareScopes(
	ctx context.Context,
	scopeLimit int,
) (scopeIDs, genIDs []string, truncated bool, err error) {
	queryCtx := db.WithQuerySummary(ctx, querySummaryLoadCloudflareWAFScopes)
	rows, err := s.DB.QueryContext(queryCtx, activeCloudflareScopesQuery, scopeLimit+1)
	if err != nil {
		return nil, nil, false, fmt.Errorf("list active cloudflare scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var scopeID, genID string
		if scanErr := rows.Scan(&scopeID, &genID); scanErr != nil {
			return nil, nil, false, fmt.Errorf("scan active cloudflare scope: %w", scanErr)
		}
		if len(scopeIDs) == scopeLimit {
			truncated = true
			break
		}
		scopeIDs = append(scopeIDs, scopeID)
		genIDs = append(genIDs, genID)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, fmt.Errorf("iterate active cloudflare scopes: %w", err)
	}
	return scopeIDs, genIDs, truncated, nil
}

func scanBoundedFactEnvelopes(rows db.Rows, label string, limit int) ([]facts.Envelope, bool, error) {
	var envs []facts.Envelope
	truncated := false
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, false, fmt.Errorf("scan %s: %w", label, scanErr)
		}
		if limit > 0 && len(envs) == limit {
			truncated = true
			break
		}
		envs = append(envs, env)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate %s: %w", label, err)
	}
	return envs, truncated, nil
}
