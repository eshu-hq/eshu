// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"
	"strings"
)

// groupedInventoryArgCount is the bound-parameter count of every grouped
// inventory query: the twenty aggregate filter arguments in the aggregate
// store's order ($1..$20, see PostgresAggregateStore.SupplyChainImpactInventory)
// plus limit ($21) and offset ($22). The caller-authorization arguments the
// aggregate passes ($21..$26 there) are not bound: they feed only the derived
// protected-read branch, which the winners table never holds (static winners
// only, enforced by supplyChainImpactStaticWinnerPredicateSQL).
const groupedInventoryArgCount = 22

// groupedInventoryGrantSQL is the scoped-token grant predicate over a
// repository and scope expression, the same shape the runtime-filter CTE and
// the winners list read apply. Both arrays empty means unrestricted.
func groupedInventoryGrantSQL(repositoryExpr, scopeExpr string) string {
	return `(
          (COALESCE(cardinality($18::text[]), 0) = 0 AND COALESCE(cardinality($19::text[]), 0) = 0)
          OR ` + repositoryExpr + ` = ANY($18::text[])
          OR ` + scopeExpr + ` = ANY($19::text[])
        )`
}

// groupedInventoryEffectiveStateSQL is the read-time effective suppression
// state of one winner: an operator decision whose expiry is at or before the
// single read clock ($20) reads 'expired', exactly as the winners list read
// and the aggregate canonical-facts CTE evaluate it.
var groupedInventoryEffectiveStateSQL = supplyChainImpactEffectiveDecisionStateSQL(
	"w.suppression_state",
	"COALESCE(w.suppression_expires_at::text, '')",
	"$20::timestamptz",
)

// groupedInventoryFindingsCTE selects the filtered finding set from the
// maintained winners table: one row per canonical key, so a COUNT over it is
// the /impact/count total for the same filters. The predicates mirror
// ListFindingsFromWinnersQuery renumbered onto the aggregate argument order.
var groupedInventoryFindingsCTE = `
grouped_findings AS MATERIALIZED (
  SELECT w.repository_id,
         w.canonical_key,
         w.subject_digest,
         w.impact_status,
         w.severity_bucket,
         w.priority_score
  FROM supply_chain_impact_canonical_winners AS w
  WHERE TRUE
` + supplyChainImpactStaticWinnerPredicateSQL + `
    AND ($1 = '' OR w.cve_id = $1)
    AND ($2 = '' OR w.package_id = $2)
    AND ($3 = '' OR w.repository_id = $3)
    AND ($4 = '' OR w.subject_digest = $4)
    AND ($5 = '' OR w.impact_status = $5)
    AND ($6 = '' OR w.advisory_id = $6)
    AND ($7 = '' OR LOWER((w.ecosystem) COLLATE "C") COLLATE "default" = LOWER(($7) COLLATE "C") COLLATE "default")
` + supplyChainImpactRuntimeFilterPredicate("w.repository_id", "w.subject_digest", "$8", "$9", "$10") + `
    AND ($11 = '' OR w.severity_bucket = $11)
    AND (
          $12 = ''
          OR w.detection_profile = $12
          OR ($12 = 'comprehensive' AND COALESCE(w.detection_profile, '') = '')
          OR (
                $12 = 'precise'
                AND COALESCE(w.detection_profile, '') = ''
                AND w.impact_status IN ('affected_exact', 'not_affected_known_fixed')
                AND COALESCE(w.observed_version, '') <> ''
                AND w.match_reason IN (
                      'npm_semver_affected_range', 'npm_semver_known_fixed',
                      'nuget_semver_affected_range', 'nuget_semver_known_fixed',
                      'cargo_semver_affected_range', 'cargo_semver_known_fixed',
                      'hex_semver_affected_range', 'hex_semver_known_fixed',
                      'maven_range_match', 'maven_known_fixed',
                      'swift_semver_affected_range', 'swift_semver_known_fixed'
                    )
             )
        )
    AND ($13 = '' OR w.priority_bucket = $13)
    AND ($14 = 0 OR w.priority_score >= $14)
    AND ($15 = '' OR ` + groupedInventoryEffectiveStateSQL + ` = $15)
    AND (
          $16::boolean
          OR ` + groupedInventoryEffectiveStateSQL + ` NOT IN (` + supplyChainImpactHiddenSuppressionStatesSQL + `)
        )
    AND ($17 = '' OR w.image_ref = $17)
    AND ` + aggregateWinnersGrantSQL("w.repository_id", "w.owner_scope_id", "w.winner_scope_id") + `
)`

// groupedInventoryMapLeg renders one current runtime-fact leg of the
// repository-to-group map: active generation, not tombstoned, the repository
// anchor decoded by the same decoder the runtime-filter CTE uses, and the
// group value BTRIM-ed (the filter legs match the exact value or its BTRIM, so
// a trimmed bucket value X returns exactly the repositories filter=X returns).
// extraFrom adds a lateral source before the decoder join; where carries the
// fact kind and value guards.
func groupedInventoryMapLeg(dimExpr, extraFrom, where string) string {
	return `
  SELECT runtime_repository.repository_id,
         ''::text AS subject_digest,
         ` + dimExpr + ` AS dim_id,
         -- COALESCE: an empty grant array may bind as NULL, and NULL must
         -- read as "not granted" here or a hidden repository never marks its
         -- bucket partial.
         COALESCE(` + groupedInventoryGrantSQL("runtime_repository.repository_id", "runtime_fact.scope_id") + `, FALSE) AS granted
  FROM fact_records AS runtime_fact
  JOIN ingestion_scopes AS runtime_scope
    ON runtime_scope.scope_id = runtime_fact.scope_id
   AND runtime_scope.active_generation_id = runtime_fact.generation_id
  JOIN scope_generations AS runtime_generation
    ON runtime_generation.scope_id = runtime_fact.scope_id
   AND runtime_generation.generation_id = runtime_fact.generation_id` + extraFrom +
		supplyChainRuntimeRepositoryDecoderJoin("runtime_fact.payload", "runtime_fact.scope_id", "runtime_repository") + `
  WHERE runtime_fact.is_tombstone = FALSE
    AND runtime_generation.status = 'active'
    AND COALESCE(runtime_repository.repository_id, '') <> ''` + where
}

// groupedInventoryKubernetesNamespaceEnvLeg emits digest-anchored environment
// map rows from exact digest-mode reducer_kubernetes_correlation facts joined
// on (cluster_id, namespace) to the latest active kubernetes_live.namespace
// fact enforcing #5434 label precedence and canonicalization (#12160). Under a
// scoped grant ($18/$19), BOTH the correlation scope and the namespace scope
// must be granted; ungranted pairs emit granted = FALSE so grouped_hidden marks
// partially visible buckets partial.
var groupedInventoryKubernetesNamespaceEnvLeg = `
  SELECT k8s_match.repository_id,
         k8s_match.subject_digest,
         k8s_match.dim_id,
         k8s_match.granted
  FROM (
    WITH ns_env AS MATERIALIZED (` + supplyChainKubernetesNamespaceLatestActiveSQL("") + `
    ),
    corr_active AS MATERIALIZED (` + supplyChainKubernetesCorrelationActiveDigestSubquerySQL("") + `
    )
    SELECT ''::text AS repository_id,
           corr_active.source_digest AS subject_digest,
           ns_env.canonical_env AS dim_id,
           COALESCE(
             (
               COALESCE(cardinality($18::text[]), 0) = 0
               AND COALESCE(cardinality($19::text[]), 0) = 0
             )
             OR (
                  corr_active.corr_scope_id = ANY($19::text[])
                  AND ns_env.ns_scope_id = ANY($19::text[])
                ),
             FALSE
           ) AS granted
    FROM ns_env
    JOIN corr_active
      ON corr_active.cluster_id = ns_env.cluster_id
     AND corr_active.namespace = ns_env.namespace
    WHERE ns_env.canonical_env <> ''
  ) AS k8s_match`

// groupedInventoryAcceptedCorrelationSQL is the outcome guard the
// runtime-filter CTE applies to catalog and CI/CD correlation facts.
const groupedInventoryAcceptedCorrelationSQL = `
    AND BTRIM(COALESCE(runtime_fact.payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(runtime_fact.payload->>'provenance_only', ''))) <> 'true'`

// groupedInventoryStringFieldLeg is a map leg whose group value is one string
// payload field of fact kind kind.
func groupedInventoryStringFieldLeg(kind, field string, accepted bool) string {
	guard := `
    AND runtime_fact.fact_kind = '` + kind + `'`
	if accepted {
		guard += groupedInventoryAcceptedCorrelationSQL
	}
	guard += `
    AND jsonb_typeof(runtime_fact.payload->'` + field + `') = 'string'
    AND BTRIM(runtime_fact.payload->>'` + field + `') <> ''`
	return groupedInventoryMapLeg("BTRIM(runtime_fact.payload->>'"+field+"')", "", guard)
}

// groupedInventoryWorkloadEntityKeyLeg emits one map row per workload-prefixed
// entity key of a workload identity fact. The workload_id filter matches an
// identity fact whose entity_keys (array or bare string) holds the filter
// value or its BTRIM when the value starts with "workload:", so the bucket must
// too or bucket X would miss findings the filter returns.
var groupedInventoryWorkloadEntityKeyLeg = groupedInventoryMapLeg(
	"BTRIM(entity_key.value)",
	`
  CROSS JOIN LATERAL jsonb_array_elements_text(
    CASE
      WHEN jsonb_typeof(runtime_fact.payload->'entity_keys') = 'array'
        THEN runtime_fact.payload->'entity_keys'
      WHEN jsonb_typeof(runtime_fact.payload->'entity_keys') = 'string'
        THEN jsonb_build_array(runtime_fact.payload->'entity_keys')
      ELSE '[]'::jsonb
    END
  ) AS entity_key(value)`,
	`
    AND runtime_fact.fact_kind = 'reducer_workload_identity'
    AND BTRIM(entity_key.value) LIKE 'workload:%'`,
)

// groupedInventoryMapRowsSQL selects the map legs of one dimension from the
// closed GroupedInventoryDimension set; request text never reaches the SQL.
func groupedInventoryMapRowsSQL(dimension GroupedInventoryDimension) (string, error) {
	switch dimension {
	case GroupedInventoryByService:
		return groupedInventoryStringFieldLeg(serviceCatalogCorrelationFactKind, "service_id", true), nil
	case GroupedInventoryByWorkload:
		return groupedInventoryStringFieldLeg("reducer_workload_identity", "workload_id", false) +
			"\n  UNION ALL\n" + groupedInventoryWorkloadEntityKeyLeg +
			"\n  UNION ALL\n" + groupedInventoryStringFieldLeg(serviceCatalogCorrelationFactKind, "workload_id", true), nil
	case GroupedInventoryByEnvironment:
		return groupedInventoryStringFieldLeg(cicdRunCorrelationFactKind, "environment", true) +
			"\n  UNION ALL\n" + groupedInventoryKubernetesNamespaceEnvLeg, nil
	default:
		return "", fmt.Errorf("unsupported supply chain impact grouped inventory dimension: %q", dimension)
	}
}

// groupedInventoryTailSQL fans each finding out to every granted group its
// repository or subject digest maps to (deduplicating (canonical_key, bucket)
// across repository and digest legs before aggregation so dual CI/CD + K8s
// matches never double-count; unmapped findings land in the "" unattributed
// bucket), aggregates per bucket, pages deterministically, and returns the
// whole-set finding count on every row. The totals row is the driving
// relation, so an empty page still returns one row carrying distinct_findings.
var groupedInventoryTailSQL = `,
grouped_map AS MATERIALIZED (
  SELECT map_row.repository_id,
         map_row.subject_digest,
         map_row.dim_id,
         BOOL_OR(map_row.granted) AS granted
  FROM grouped_map_rows AS map_row
  WHERE COALESCE(map_row.repository_id, '') <> ''
     OR COALESCE(map_row.subject_digest, '') <> ''
  GROUP BY map_row.repository_id, map_row.subject_digest, map_row.dim_id
),
grouped_hidden AS MATERIALIZED (
  SELECT DISTINCT hidden_map.dim_id
  FROM grouped_map AS hidden_map
  WHERE NOT hidden_map.granted
),
grouped_repo_map AS (
  SELECT repository_id, dim_id
  FROM grouped_map
  WHERE granted
    AND repository_id <> ''
),
grouped_digest_map AS (
  SELECT subject_digest, dim_id
  FROM grouped_map
  WHERE granted
    AND subject_digest <> ''
),
grouped_finding_matches AS (
  SELECT finding.canonical_key,
         repo_map.dim_id AS bucket,
         finding.impact_status,
         finding.severity_bucket,
         finding.priority_score
  FROM grouped_findings AS finding
  JOIN grouped_repo_map AS repo_map
    ON repo_map.repository_id = finding.repository_id
  WHERE finding.repository_id <> ''

  UNION

  SELECT finding.canonical_key,
         digest_map.dim_id AS bucket,
         finding.impact_status,
         finding.severity_bucket,
         finding.priority_score
  FROM grouped_findings AS finding
  JOIN grouped_digest_map AS digest_map
    ON digest_map.subject_digest = finding.subject_digest
  WHERE finding.subject_digest <> ''
),
grouped_finding_buckets AS (
  SELECT canonical_key,
         bucket,
         COALESCE(NULLIF(impact_status, ''), 'unknown') AS impact_status,
         COALESCE(NULLIF(severity_bucket, ''), 'none') AS severity_bucket,
         priority_score
  FROM grouped_finding_matches

  UNION ALL

  SELECT finding.canonical_key,
         ''::text AS bucket,
         COALESCE(NULLIF(finding.impact_status, ''), 'unknown') AS impact_status,
         COALESCE(NULLIF(finding.severity_bucket, ''), 'none') AS severity_bucket,
         finding.priority_score
  FROM grouped_findings AS finding
  WHERE NOT EXISTS (
    SELECT 1
    FROM grouped_repo_map AS repo_map
    WHERE finding.repository_id <> ''
      AND repo_map.repository_id = finding.repository_id
  )
    AND NOT EXISTS (
      SELECT 1
      FROM grouped_digest_map AS digest_map
      WHERE finding.subject_digest <> ''
        AND digest_map.subject_digest = finding.subject_digest
    )
),
grouped_cells AS MATERIALIZED (
  SELECT bucket,
         impact_status,
         severity_bucket,
         COUNT(*) AS cell_count,
         MAX(priority_score) AS max_priority
  FROM grouped_finding_buckets
  GROUP BY 1, 2, 3
),
grouped_page AS MATERIALIZED (
  SELECT bucket.bucket,
         bucket.bucket_count,
         bucket.max_priority
  FROM (
    SELECT cell.bucket,
           SUM(cell.cell_count)::bigint AS bucket_count,
           COALESCE(MAX(cell.max_priority), 0)::bigint AS max_priority
    FROM grouped_cells AS cell
    GROUP BY cell.bucket
  ) AS bucket
  ORDER BY bucket.max_priority DESC, bucket.bucket_count DESC, bucket.bucket ASC
  LIMIT $21 OFFSET $22
),
grouped_status AS (
  SELECT status_cell.bucket,
         jsonb_object_agg(status_cell.impact_status, status_cell.status_count) AS by_status
  FROM (
    SELECT cell.bucket, cell.impact_status, SUM(cell.cell_count)::bigint AS status_count
    FROM grouped_cells AS cell
    JOIN grouped_page AS page ON page.bucket = cell.bucket
    GROUP BY cell.bucket, cell.impact_status
  ) AS status_cell
  GROUP BY status_cell.bucket
),
grouped_severity AS (
  SELECT severity_cell.bucket,
         jsonb_object_agg(severity_cell.severity_bucket, severity_cell.severity_count) AS by_severity
  FROM (
    SELECT cell.bucket, cell.severity_bucket, SUM(cell.cell_count)::bigint AS severity_count
    FROM grouped_cells AS cell
    JOIN grouped_page AS page ON page.bucket = cell.bucket
    GROUP BY cell.bucket, cell.severity_bucket
  ) AS severity_cell
  GROUP BY severity_cell.bucket
),
grouped_total AS (
  SELECT COUNT(*)::bigint AS distinct_findings
  FROM grouped_findings
)
SELECT page.bucket,
       page.bucket = '' AS unattributed,
       page.bucket_count,
       page.max_priority,
       status.by_status,
       severity.by_severity,
       (hidden.dim_id IS NOT NULL) AS hidden_by_grant,
       total.distinct_findings
FROM grouped_total AS total
LEFT JOIN grouped_page AS page ON TRUE
LEFT JOIN grouped_status AS status ON status.bucket = page.bucket
LEFT JOIN grouped_severity AS severity ON severity.bucket = page.bucket
LEFT JOIN grouped_hidden AS hidden ON hidden.dim_id = page.bucket
ORDER BY page.max_priority DESC, page.bucket_count DESC, page.bucket ASC`

// groupedInventoryQuery builds the winners-sourced grouped inventory query for
// one dimension. The runtime-filter CTE is the same one the aggregate and
// winners list reads use, so composed filters (group_by=environment with
// service_id=X) keep their AND semantics; it is inert when the runtime filters
// are blank. The protected-reads marker is substituted closed (FALSE), as the
// aggregate composition does.
func groupedInventoryQuery(dimension GroupedInventoryDimension) (string, error) {
	return groupedInventoryBuildQuery(dimension, groupedInventoryFindingsCTE, groupedInventoryTailSQL)
}

func groupedInventoryBuildQuery(dimension GroupedInventoryDimension, findingsCTE, tail string) (string, error) {
	mapRows, err := groupedInventoryMapRowsSQL(dimension)
	if err != nil {
		return "", err
	}
	query := `
WITH ` + supplyChainImpactRuntimeFilterCTE("$8", "$9", "$10", "$18", "$19") + `,` +
		findingsCTE + `,
grouped_map_rows AS MATERIALIZED (` + mapRows + `
)` + tail
	return supplyChainImpactReadModeSQL(query, false), nil
}

// groupedInventoryMustReplace replaces exactly one occurrence of old in text.
// It panics at package init when the unscoped text drifts, so the scoped
// variant can never be built from a shape it was not written against.
func groupedInventoryMustReplace(text, old, replacement string) string {
	if strings.Count(text, old) != 1 {
		panic(fmt.Sprintf("grouped inventory scoped SQL: expected one %q", old))
	}
	return strings.Replace(text, old, replacement, 1)
}
