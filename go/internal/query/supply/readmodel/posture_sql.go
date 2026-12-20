// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const postureHiddenSuppressionStatesSQL = "'not_affected','accepted_risk','false_positive','ignored','advisory_retracted'"

func dependabotGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		arms = append(arms, "fact.scope_id = ANY("+args.add(array.Of(g.AllowedScopeIDs))+"::text[])")
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "fact.payload->>'repository_id' = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+"::text[])")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

func cveImpactGrantPredicate(g Grant, args *sqlArgs) string {
	if g.AllScopes {
		return ""
	}
	arms := make([]string, 0, 2)
	if len(g.AllowedScopeIDs) > 0 {
		scopeParam := args.add(array.Of(g.AllowedScopeIDs))
		arms = append(arms, fmt.Sprintf(
			"((fact.owner_scope_id <> '' AND fact.owner_scope_id = ANY(%s::text[])) OR (fact.owner_scope_id = '' AND fact.scope_id = ANY(%s::text[])))",
			scopeParam, scopeParam,
		))
	}
	if len(g.AllowedRepositoryIDs) > 0 {
		arms = append(arms, "fact.repository_id = ANY("+args.add(array.Of(g.AllowedRepositoryIDs))+"::text[])")
	}
	if len(arms) == 0 {
		return "FALSE"
	}
	if len(arms) == 1 {
		return arms[0]
	}
	return "(" + strings.Join(arms, " OR ") + ")"
}

// buildCodeScanningPostureCountQuery returns exact per-severity totals and open
// counts for code scanning alerts with deterministic ordering and no silent cap.
func buildCodeScanningPostureCountQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
		"alert_kind = " + args.add(AlertKindCodeScanning),
	}
	if gp := alertGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `SELECT COALESCE(severity, '') AS severity,
       COUNT(*) AS total_count,
       COUNT(*) FILTER (WHERE state = 'open') AS open_count
FROM security_scanning_alerts_current` + whereClause(preds) + `
GROUP BY COALESCE(severity, '')
ORDER BY severity ASC`
	return query, args.values
}

// buildCodeScanningPostureTopRulesQuery returns up to limit+1 distinct rule IDs
// ordered by frequency descending then rule_id ascending so callers can compute
// an explicit truncated flag.
func buildCodeScanningPostureTopRulesQuery(repoID string, grant Grant, limit int) (string, []any) {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
		"alert_kind = " + args.add(AlertKindCodeScanning),
		"rule_id <> ''",
	}
	if gp := alertGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `SELECT rule_id, COUNT(*) AS cnt
FROM security_scanning_alerts_current` + whereClause(preds) + `
GROUP BY rule_id
ORDER BY cnt DESC, rule_id ASC
LIMIT ` + args.add(limit+1)
	return query, args.values
}

// buildSecretScanningPostureQuery returns exact metadata-only counts grouped by
// validity and secret_type. Security invariant: only state, validity, and
// secret_type pattern name are referenced.
func buildSecretScanningPostureQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
		"alert_kind = " + args.add(AlertKindSecretScanning),
	}
	if gp := alertGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `SELECT COALESCE(validity, '') AS validity,
       COALESCE(secret_type, '') AS secret_type,
       COUNT(*) AS total_count,
       COUNT(*) FILTER (WHERE state = 'open') AS open_count
FROM security_scanning_alerts_current` + whereClause(preds) + `
GROUP BY COALESCE(validity, ''), COALESCE(secret_type, '')
ORDER BY validity ASC, secret_type ASC`
	return query, args.values
}

// buildDependabotPostureQuery computes exact active, deduplicated Dependabot
// alert counts from reducer_security_alert_reconciliation using the top-level
// payload keys written by securityalert.PostgresSecurityAlertReconciliationWriter.
func buildDependabotPostureQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	extraPreds := []string{
		"fact.payload->>'repository_id' = " + args.add(repoID),
	}
	if gp := dependabotGrantPredicate(grant, args); gp != "" {
		extraPreds = append(extraPreds, gp)
	}
	query := `WITH candidate_facts AS MATERIALIZED (
  SELECT fact.fact_id,
         fact.scope_id,
         fact.generation_id,
         fact.observed_at,
         fact.ingested_at,
         fact.payload
  FROM fact_records AS fact
  WHERE fact.fact_kind = 'reducer_security_alert_reconciliation'
    AND fact.domain_family = 'reducer_derived'
    AND fact.is_tombstone = FALSE
    AND ` + strings.Join(extraPreds, " AND ") + `
),
current_alerts AS (
  SELECT fact.payload,
         ROW_NUMBER() OVER (
           PARTITION BY
             COALESCE(NULLIF(fact.payload->>'provider', ''), 'unknown'),
             COALESCE(NULLIF(fact.payload->>'provider_alert_id', ''), NULLIF(fact.payload->>'provider_alert_number', ''), 'unknown'),
             COALESCE(NULLIF(fact.payload->>'provider_repository_id', ''), NULLIF(fact.payload->>'scope_id', ''), NULLIF(fact.payload->>'repository_id', ''), 'unknown'),
             COALESCE(NULLIF(fact.payload->>'package_id', ''), 'unknown'),
             COALESCE(NULLIF(fact.payload->'cve_ids', 'null'::jsonb), '[]'::jsonb),
             COALESCE(NULLIF(fact.payload->'ghsa_ids', 'null'::jsonb), '[]'::jsonb)
           ORDER BY
             fact.observed_at DESC,
             fact.ingested_at DESC,
             CASE fact.payload->>'reconciliation_status'
               WHEN 'stale' THEN 50
               WHEN 'matched' THEN 40
               WHEN 'unmatched' THEN 30
               WHEN 'fixed' THEN 20
               WHEN 'dismissed' THEN 20
               WHEN 'provider_only' THEN 0
               ELSE 10
             END DESC,
             fact.fact_id DESC
         ) AS alert_rank
  FROM candidate_facts AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
  WHERE generation.status = 'active'
)
SELECT COALESCE(payload->>'severity', '') AS severity,
       COUNT(*) AS total_count,
       COUNT(*) FILTER (WHERE COALESCE(payload->>'provider_state', '') = 'open') AS open_count
FROM current_alerts
WHERE alert_rank = 1
GROUP BY COALESCE(payload->>'severity', '')
ORDER BY severity ASC`
	return query, args.values
}

// buildCVEImpactPostureQuery computes exact active, deduplicated CVE/KEV and
// reachability posture counts over supply_chain_impact_finding_supports using
// the canonical active-generation join, static-authority guards, canonical_key
// winner ranking, and operator suppression override lateral probe.
func buildCVEImpactPostureQuery(repoID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := []string{
		"generation.status = 'active'",
		"fact.scope_id <> 'operator:vulnerability_suppressions'",
		"finding_association.finding_fact_id IS NULL",
		"fact.scope_id NOT LIKE 'image://derived/%'",
		"(finding_class.finding_fact_id IS NULL OR (finding_class.source_class = 'static' AND finding_class.lifecycle = 'active'))",
		"fact.repository_id = " + args.add(repoID),
	}
	if gp := cveImpactGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `WITH source_candidates AS (
  SELECT fact.fact_id,
         fact.canonical_key,
         fact.priority_score,
         fact.has_payload_finding_id,
         fact.suppression_state,
         fact.impact_status,
         fact.severity_bucket,
         (COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited,
         COALESCE(fact.payload->'reachability'->>'state', '') AS reachability_state
  FROM supply_chain_impact_finding_supports AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
  LEFT JOIN scanner_image_result_fact_classifications AS finding_class
    ON finding_class.finding_fact_id = fact.fact_id
  LEFT JOIN scanner_image_result_fact_associations AS finding_association
    ON finding_association.finding_fact_id = fact.fact_id` + whereClause(preds) + `
),
source_winners AS (
  SELECT DISTINCT ON (canonical_key) *
  FROM source_candidates
  ORDER BY canonical_key, priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC
),
joined_winners AS (
  SELECT source.impact_status,
         source.severity_bucket,
         source.known_exploited,
         source.reachability_state,
         CASE
           WHEN override.fact_id IS NULL THEN source.suppression_state
           WHEN override.suppression_state NOT IN (` + postureHiddenSuppressionStatesSQL + `) OR NULLIF(override.expires_at, '') IS NULL THEN override.suppression_state
           WHEN NOT pg_input_is_valid(override.expires_at, 'timestamp with time zone') THEN 'expired'
           WHEN (override.expires_at)::timestamptz <= NOW() THEN 'expired'
           ELSE override.suppression_state
         END AS effective_suppression_state
  FROM source_winners AS source
  LEFT JOIN LATERAL (
    SELECT op.fact_id,
           op.suppression_state,
           op.payload #>> '{suppression,expires_at}' AS expires_at
    FROM supply_chain_impact_finding_supports AS op
    WHERE op.scope_id = 'operator:vulnerability_suppressions'
      AND op.canonical_key = source.canonical_key
      AND op.suppression_state <> 'active'
      AND op.generation_id = (
        SELECT g.generation_id
        FROM ingestion_scopes AS s
        JOIN scope_generations AS g
          ON g.scope_id = s.scope_id
         AND g.generation_id = s.active_generation_id
        WHERE s.scope_id = 'operator:vulnerability_suppressions'
          AND g.status = 'active'
      )
    ORDER BY op.priority_score DESC, op.has_payload_finding_id DESC, op.fact_id ASC
    LIMIT 1
  ) AS override ON TRUE
),
canonical_facts AS (
  SELECT impact_status, severity_bucket, known_exploited, reachability_state
  FROM joined_winners
  WHERE effective_suppression_state NOT IN (` + postureHiddenSuppressionStatesSQL + `)
)
SELECT COALESCE(severity_bucket, '') AS severity_bucket,
       COUNT(*) AS total_findings,
       COUNT(*) FILTER (WHERE impact_status IN ('affected_exact', 'affected_derived', 'possibly_affected')) AS affected_findings,
       COUNT(*) FILTER (WHERE known_exploited) AS kev_findings,
       COUNT(*) FILTER (WHERE reachability_state = 'reachable') AS reachable_findings
FROM canonical_facts
GROUP BY COALESCE(severity_bucket, '')
ORDER BY severity_bucket ASC`
	return query, args.values
}

func packagePosturePredicates(repoID, workloadID string, grant Grant, args *sqlArgs) []string {
	var anchorArms []string
	if repoID != "" {
		anchorArms = append(anchorArms, "repository_ids @> ARRAY["+args.add(repoID)+"]::text[]")
	}
	if workloadID != "" {
		anchorArms = append(anchorArms, "workload_ids @> ARRAY["+args.add(workloadID)+"]::text[]")
	}
	preds := []string{"(" + joinOr(anchorArms) + ")"}
	if gp := sbomGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	return preds
}

func buildPackagePostureCountQuery(repoID, workloadID string, grant Grant) (string, []any) {
	args := &sqlArgs{}
	preds := packagePosturePredicates(repoID, workloadID, grant, args)
	query := `SELECT COALESCE(ecosystem, '') AS ecosystem, COUNT(*) AS cnt
FROM sbom_components_current` + whereClause(preds) + `
GROUP BY COALESCE(ecosystem, '')
ORDER BY ecosystem ASC`
	return query, args.values
}

func buildPackagePostureSampleQuery(repoID, workloadID string, grant Grant, limit int) (string, []any) {
	args := &sqlArgs{}
	preds := packagePosturePredicates(repoID, workloadID, grant, args)
	query := `SELECT purl, package_name, ecosystem, version, licenses
FROM sbom_components_current` + whereClause(preds) + `
ORDER BY scope_id ASC, document_id ASC, component_key ASC
LIMIT ` + args.add(limit+1)
	return query, args.values
}
