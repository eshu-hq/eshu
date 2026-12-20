// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"
)

// SQL for the reducer-owned supply-chain impact aggregate read model. The
// shared canonical-facts CTE deduplicates impact findings by canonical key and
// applies every scope predicate — including scoped-token repository/scope
// grants ($18/$19) — before any count, grouping, ordering, limit, or offset so
// aggregate totals and inventory buckets never include unauthorized rows.

// aggregateCanonicalFactsCTETemplate is the shared canonical-facts CTE every
// aggregate/inventory query below builds on; see the package comment above.
// It still carries the protected-reads mode marker until substitution below.
var aggregateCanonicalFactsCTETemplate = `
WITH ` + supplyChainImpactRuntimeFilterCTE("$8", "$9", "$10", "$18", "$19") + `,
source_candidates AS (
  SELECT fact.fact_id,
         fact.scope_id,
         COALESCE(NULLIF(fact.payload->>'suppression_state', ''), 'active') AS suppression_state,
         COALESCE(NULLIF(fact.payload->>'priority_score', '')::int, 0) AS priority_score,
         ` + supplyChainImpactPayloadFindingIDPresentSQL + ` AS has_payload_finding_id,
         ` + supplyChainImpactProtectedSourceCanonicalKeySQL + ` AS canonical_key,
         COALESCE(fact.payload->>'impact_status', '') AS impact_status,
         COALESCE(fact.payload->>'priority_bucket', '') AS priority_bucket,
         ` + severityBucketFactSQL + ` AS severity_bucket,
         COALESCE(fact.payload->>'repository_id', '') AS repository_id,
         COALESCE(LOWER((fact.payload->>'ecosystem') COLLATE "C") COLLATE "default", '') AS ecosystem,
         COALESCE(fact.payload->>'cve_id', '') AS cve_id,
         COALESCE(fact.payload->>'package_id', '') AS package_id,
         (COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited,
         COALESCE(fact.payload->'reachability'->>'state', '') AS reachability_state
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
` + supplyChainImpactProtectedSourceJoinsSQL + `
  WHERE fact.fact_kind = 'reducer_supply_chain_impact_finding'
    AND fact.domain_family = 'reducer_derived'
    AND fact.is_tombstone = FALSE
    AND generation.status = 'active'
    AND fact.scope_id <> '` + supplyChainImpactOperatorSuppressionScopeID + `'
` + supplyChainImpactProtectedSourcePredicateSQL("$21", "$22", "$23", "$24", "$25", "$26", "$19", "$20") + `
    AND ($1 = '' OR fact.payload->>'cve_id' = $1)
    AND ($2 = '' OR fact.payload->>'package_id' = $2)
    AND ($3 = '' OR fact.payload->>'repository_id' = $3)
    AND ($4 = '' OR fact.payload->>'subject_digest' = $4)
    AND ($5 = '' OR fact.payload->>'impact_status' = $5)
    AND ($6 = '' OR fact.payload->>'advisory_id' = $6 OR (fact.payload #> '{provenance,advisory_group_members}') ? $6)
    AND ($7 = '' OR LOWER((fact.payload->>'ecosystem') COLLATE "C") COLLATE "default" = LOWER(($7) COLLATE "C") COLLATE "default")
` + supplyChainImpactRuntimeFilterPredicate(
	"fact.payload->>'repository_id'",
	"fact.payload->>'subject_digest'",
	"$8",
	"$9",
	"$10",
) + `
    AND ($11 = '' OR ` + severityBucketFactSQL + ` = $11)
    AND (
          $12 = ''
          OR fact.payload->>'detection_profile' = $12
          OR (
                $12 = 'comprehensive'
                AND COALESCE(fact.payload->>'detection_profile', '') = ''
             )
          OR (
                $12 = 'precise'
                AND COALESCE(fact.payload->>'detection_profile', '') = ''
                AND fact.payload->>'impact_status' IN (
                      'affected_exact',
                      'not_affected_known_fixed'
                    )
                AND COALESCE(fact.payload->>'observed_version', '') <> ''
                AND fact.payload->>'match_reason' IN (
                      'npm_semver_affected_range',
                      'npm_semver_known_fixed',
                      'nuget_semver_affected_range',
                      'nuget_semver_known_fixed',
                      'cargo_semver_affected_range',
                      'cargo_semver_known_fixed',
                      'hex_semver_affected_range',
                      'hex_semver_known_fixed',
                      'maven_range_match',
                      'maven_known_fixed',
                      'swift_semver_affected_range',
                      'swift_semver_known_fixed'
                    )
             )
        )
    AND ($13 = '' OR fact.payload->>'priority_bucket' = $13)
    AND ($14 = 0 OR COALESCE(NULLIF(fact.payload->>'priority_score', '')::int, 0) >= $14)
    AND ($17 = '' OR fact.payload->>'image_ref' = $17)
    AND (
          (COALESCE(cardinality($18::text[]), 0) = 0 AND COALESCE(cardinality($19::text[]), 0) = 0)
          OR fact.payload->>'repository_id' = ANY($18::text[])
          OR fact.scope_id = ANY($19::text[])
          OR finding_class.source_class = 'derived'
        )
),
operator_candidates AS (
  SELECT fact.fact_id,
         COALESCE(NULLIF(fact.payload->>'suppression_state', ''), 'active') AS suppression_state,
         fact.payload #>> '{suppression,expires_at}' AS expires_at,
         COALESCE(NULLIF(fact.payload->>'priority_score', '')::int, 0) AS priority_score,
         ` + supplyChainImpactPayloadFindingIDPresentSQL + ` AS has_payload_finding_id,
         (COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited,
         ` + CanonicalFindingKeySQL + ` AS canonical_key
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
  WHERE fact.fact_kind = 'reducer_supply_chain_impact_finding'
    AND fact.domain_family = 'reducer_derived'
    AND fact.is_tombstone = FALSE
    AND generation.status = 'active'
    AND fact.scope_id = '` + supplyChainImpactOperatorSuppressionScopeID + `'
    AND COALESCE(NULLIF(fact.payload->>'suppression_state', ''), 'active') <> 'active'
),
source_winners AS (
  SELECT DISTINCT ON (canonical_key) *
  FROM source_candidates
  ORDER BY canonical_key,
           priority_score DESC,
           known_exploited DESC,
           has_payload_finding_id DESC,
           fact_id ASC
),
operator_overrides AS (
  SELECT DISTINCT ON (canonical_key) *
  FROM operator_candidates
  ORDER BY canonical_key,
           priority_score DESC,
           has_payload_finding_id DESC,
           fact_id ASC
),
joined_winners AS (
  SELECT source.impact_status,
         source.priority_bucket,
         source.severity_bucket,
         source.repository_id,
         source.ecosystem,
         source.cve_id,
         source.package_id,
         source.known_exploited,
         source.reachability_state,
         CASE
           WHEN override.fact_id IS NULL THEN source.suppression_state
           ELSE ` + supplyChainImpactEffectiveDecisionStateSQL(
	"override.suppression_state",
	"override.expires_at",
	"$20::timestamptz",
) + `
         END AS suppression_state
  FROM source_winners AS source
  LEFT JOIN operator_overrides AS override
    ON override.canonical_key = source.canonical_key
),
canonical_facts AS (
  SELECT impact_status,
         priority_bucket,
         severity_bucket,
         repository_id,
         ecosystem,
         cve_id,
         package_id,
         known_exploited,
         reachability_state
  FROM joined_winners AS fact
  WHERE ($15 = '' OR fact.suppression_state = $15)
    AND ($27 = '' OR fact.known_exploited = ($27 = 'true'))
    AND ($28 = '' OR ($28 = 'reachable' AND fact.reachability_state = 'reachable') OR ($28 = 'unreachable' AND fact.reachability_state = 'not_called') OR ($28 = 'unknown' AND fact.reachability_state NOT IN ('reachable', 'not_called')))
    AND (
      $16::boolean
      OR fact.suppression_state NOT IN (` + supplyChainImpactHiddenSuppressionStatesSQL + `)
    )
)
`

// AggregateCanonicalFactsCTE substitutes the protected-reads mode marker so
// no composed aggregate query can reach Postgres with a raw marker. Derived
// reads stay closed through the substituted FALSE branch; this matches the
// ListFindings composition in findings_split_queries.go.
var AggregateCanonicalFactsCTE = supplyChainImpactReadModeSQL(aggregateCanonicalFactsCTETemplate, false)

// AggregateCountQuery returns the total finding count and the per-status
// breakdown (affected/affected_exact/affected_derived/possibly_affected/
// not_affected) over the canonical, scope-bounded fact set.
var AggregateCountQuery = AggregateCanonicalFactsCTE + `
SELECT
	COUNT(*) AS total,
	SUM(CASE WHEN impact_status IN ('affected_exact', 'affected_derived', 'possibly_affected') THEN 1 ELSE 0 END) AS affected,
	SUM(CASE WHEN impact_status = 'affected_exact' THEN 1 ELSE 0 END) AS affected_exact,
	SUM(CASE WHEN impact_status = 'affected_derived' THEN 1 ELSE 0 END) AS affected_derived,
	SUM(CASE WHEN impact_status = 'possibly_affected' THEN 1 ELSE 0 END) AS possibly_affected,
	SUM(CASE WHEN impact_status LIKE 'not_affected%' THEN 1 ELSE 0 END) AS not_affected
FROM canonical_facts;
`

// AggregatePriorityCountQuery groups the canonical, scope-bounded fact set
// by priority bucket, treating an unset bucket as "unknown".
var AggregatePriorityCountQuery = AggregateCanonicalFactsCTE + `
SELECT
	COALESCE(NULLIF(fact.priority_bucket, ''), 'unknown') AS bucket,
	COUNT(*) AS bucket_count
FROM canonical_facts AS fact
GROUP BY bucket;
`

// AggregateSeverityCountQuery groups the canonical, scope-bounded fact set
// by severity bucket, treating an unset bucket as "none".
var AggregateSeverityCountQuery = AggregateCanonicalFactsCTE + `
SELECT
	COALESCE(NULLIF(fact.severity_bucket, ''), 'none') AS bucket,
	COUNT(*) AS bucket_count
FROM canonical_facts AS fact
GROUP BY bucket;
`

// AggregateCombinedCountQuery returns the full count envelope (status totals
// plus priority and severity buckets) in one Postgres statement (#10970). The
// unscoped count route previously ran AggregateCountQuery,
// AggregatePriorityCountQuery, and AggregateSeverityCountQuery back to back,
// rebuilding the canonical-facts CTE — including the DISTINCT ON canonical-key
// sort — three times per request. The combined shape builds canonical_facts
// once (the planner materializes the 8-reference CTE; no MATERIALIZED
// keyword, so sibling queries sharing the CTE keep their own plans) and
// derives every total and bucket from that single build, so one request pays
// one CTE build and one dedup sort instead of three. Buckets keep the same
// unknown/none defaults as the facet queries.
var AggregateCombinedCountQuery = AggregateCanonicalFactsCTE + `
SELECT
	(SELECT COUNT(*) FROM canonical_facts) AS total,
	(SELECT COUNT(*) FROM canonical_facts WHERE impact_status IN ('affected_exact', 'affected_derived', 'possibly_affected')) AS affected,
	(SELECT COUNT(*) FROM canonical_facts WHERE impact_status = 'affected_exact') AS affected_exact,
	(SELECT COUNT(*) FROM canonical_facts WHERE impact_status = 'affected_derived') AS affected_derived,
	(SELECT COUNT(*) FROM canonical_facts WHERE impact_status = 'possibly_affected') AS possibly_affected,
	(SELECT COUNT(*) FROM canonical_facts WHERE impact_status LIKE 'not_affected%') AS not_affected,
	(SELECT COALESCE(jsonb_agg(jsonb_build_object('bucket', bucket, 'bucket_count', bucket_count)), '[]'::jsonb)
	 FROM (SELECT COALESCE(NULLIF(fact.priority_bucket, ''), 'unknown') AS bucket, COUNT(*) AS bucket_count
	       FROM canonical_facts AS fact GROUP BY bucket) AS priority_buckets) AS priority_buckets,
	(SELECT COALESCE(jsonb_agg(jsonb_build_object('bucket', bucket, 'bucket_count', bucket_count)), '[]'::jsonb)
	 FROM (SELECT COALESCE(NULLIF(fact.severity_bucket, ''), 'none') AS bucket, COUNT(*) AS bucket_count
	       FROM canonical_facts AS fact GROUP BY bucket) AS severity_buckets) AS severity_buckets,
	(SELECT COUNT(DISTINCT NULLIF(repository_id, '')) FROM canonical_facts) AS affected_repositories,
	(SELECT COUNT(DISTINCT NULLIF(package_id, '')) FROM canonical_facts) AS affected_packages;
`

const supplyChainImpactInventoryGroupExpressionPlaceholder = "__SUPPLY_CHAIN_IMPACT_GROUP_EXPRESSION__"

// InventoryQueryTemplate groups the canonical, scope-bounded fact set by a
// caller-selected dimension. The group-expression placeholder is substituted
// with one of the InventoryBy* SQL expressions before the query runs.
var InventoryQueryTemplate = AggregateCanonicalFactsCTE + `
SELECT ` + supplyChainImpactInventoryGroupExpressionPlaceholder + ` AS bucket, COUNT(*) AS bucket_count
FROM canonical_facts AS fact
GROUP BY bucket
ORDER BY bucket_count DESC, bucket
LIMIT $29 OFFSET $30;
`

// InventoryQuery inserts one expression selected by the
// closed InventoryDimension enum. A sentinel replacement is
// deliberate: fmt.Sprintf over the complete SQL would reinterpret percent
// literals in runtime repository-scope LIKE patterns.
func InventoryQuery(groupExpr string) string {
	return strings.Replace(
		InventoryQueryTemplate,
		supplyChainImpactInventoryGroupExpressionPlaceholder,
		groupExpr,
		1,
	)
}

// InventorySupportsQuery is InventoryQuery over the supports CTE, the read a
// granted call takes (#10880 PR-B2a).
func InventorySupportsQuery(groupExpr string) string {
	return strings.Replace(
		InventorySupportsQueryTemplate,
		supplyChainImpactInventoryGroupExpressionPlaceholder,
		groupExpr,
		1,
	)
}

// supplyChainImpactInventoryGroupExpression maps the dimension enum to the
// safe SQL expression substituted into the inventory query template. Only
// known enum values are accepted, so the substitution stays parameter-safe.
func supplyChainImpactInventoryGroupExpression(dimension InventoryDimension) (string, error) {
	switch dimension {
	case InventoryByStatus:
		return "COALESCE(NULLIF(fact.impact_status, ''), 'unknown')", nil
	case InventoryByPriorityBucket:
		return "COALESCE(NULLIF(fact.priority_bucket, ''), 'unknown')", nil
	case InventoryBySeverity:
		return "COALESCE(NULLIF(fact.severity_bucket, ''), 'none')", nil
	case InventoryByRepository:
		return "COALESCE(NULLIF(fact.repository_id, ''), 'unknown')", nil
	case InventoryByEcosystem:
		return "COALESCE(NULLIF(fact.ecosystem, ''), 'unknown')", nil
	case InventoryByCVE:
		return "COALESCE(NULLIF(fact.cve_id, ''), 'unknown')", nil
	case InventoryByPackage:
		return "COALESCE(NULLIF(fact.package_id, ''), 'unknown')", nil
	default:
		return "", fmt.Errorf("unsupported supply chain impact inventory dimension: %q", dimension)
	}
}
