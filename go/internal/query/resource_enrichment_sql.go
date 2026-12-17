// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"strings"
)

// cloudResourceKeyedFactsFromAs drives a page-keyed fact CTE from the page's
// distinct keys: one equality lookup per key on the fact kind's key index
// (inside an OFFSET 0 fence), then the scope and generation rows the
// caller's active-generation and grant predicates check (#12489).
//
// Driving from ingestion_scopes, the planner estimated the ingestion_scopes x
// scope_generations join at one row (it was every active scope) and read
// every active fact of the kind through fact_records_scope_generation_idx:
// measured on a 60k corpus, the raw-identity CTE read 60,000 identity facts
// to return 100. A plain `key = ANY($keys)` fence was not enough either: the
// shared payload->>'arn' expression statistics estimated ~15k rows for 100
// ARNs, so the AWS drift probe scanned the whole kind once per scope. One
// equality per key leaves no array-selectivity estimate, uses the per-kind
// partial key indexes (118, 469, 492, 493) or the primary key, and bounds the
// work by the page size, the same shape state_matches already uses.
//
// keySource yields a "key" column (DISTINCT, so a repeated key cannot repeat
// a fact row); keyedWhere repeats the outer fact_kind and tombstone filters
// on the "keyed" alias; keyExpr is the indexed key expression on "keyed".
// The projection lists only the seven fact_records columns the outer CTEs read
// instead of keyed.* so least-privilege roles with column-level SELECT grants
// do not fail with SQLSTATE 42501 when new columns are added to fact_records.
// The outer WHERE keeps every original predicate, so the result set is
// unchanged.
func cloudResourceKeyedFactsFromAs(alias, keySource, keyedWhere, keyExpr string) string {
	return "FROM " + keySource + " AS page_key" +
		" CROSS JOIN LATERAL (SELECT keyed.fact_id, keyed.scope_id, keyed.generation_id, keyed.fact_kind, keyed.observed_at, keyed.is_tombstone, keyed.payload FROM fact_records AS keyed WHERE " + keyedWhere +
		" AND " + keyExpr + " = page_key.key OFFSET 0) AS " + alias +
		" JOIN ingestion_scopes AS scope ON scope.scope_id = " + alias + ".scope_id" +
		" JOIN scope_generations AS generation ON generation.generation_id = " + alias + ".generation_id"
}

// cloudResourceDistinctKeysFrom is the keySource for a bound text[] parameter.
func cloudResourceDistinctKeysFrom(arrayArg string) string {
	return "(SELECT DISTINCT unnest(" + arrayArg + "::text[]) AS key)"
}

// buildCloudResourceEnrichmentFactsQuery returns the one-statement fact read
// that hydrates an already-selected page: identity, multi-cloud drift, source,
// raw-identity, Terraform state, and AWS drift evidence, each keyed by the
// page's uids, source fact ids, or ARNs.
func buildCloudResourceEnrichmentFactsQuery(
	uids, sourceFactIDs, arns []string,
	allScopes bool,
	allowedRepoIDs, allowedScopeIDs []string,
) (string, []any) {
	args := make([]any, 0, 5)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	uidArg := bind(uids)
	var repoArg, scopeArg string
	if !allScopes {
		repoArg = bind(allowedRepoIDs)
		scopeArg = bind(allowedScopeIDs)
	}
	authFor := func(alias string) string {
		if allScopes {
			return ""
		}
		return " AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[])) OR " + alias + ".scope_id = ANY(" + scopeArg + "::text[]))"
	}

	var ctes, unions []string
	ctes = append(ctes, `identity_facts AS (
  SELECT DISTINCT ON (fact.payload->>'cloud_resource_uid')
         'identity_fact'::text AS row_kind,
         fact.payload->>'cloud_resource_uid' AS match_key,
         COALESCE(NULLIF(BTRIM(fact.payload->>'management_origin'), ''), '') AS management_origin,
         COALESCE(NULLIF(BTRIM(fact.payload->>'owning_repo_id'), ''), '') AS owning_repo_id,
         COALESCE(NULLIF(BTRIM(fact.payload->>'terraform_state_address'), ''), '') AS terraform_state_address,
         ''::text AS drift_config_scope_id,
         ''::text AS state_backend_kind,
         ''::text AS state_locator_hash,
         COALESCE(fact.payload->'attributes', '{}'::jsonb) AS attributes
  `+cloudResourceKeyedFactsFromAs("fact", cloudResourceDistinctKeysFrom(uidArg), "keyed.domain_family = 'reducer_derived' AND keyed.fact_kind = 'reducer_cloud_resource_identity' AND keyed.is_tombstone = FALSE", "keyed.payload->>'cloud_resource_uid'")+`
  WHERE fact.fact_kind = 'reducer_cloud_resource_identity'
    AND fact.is_tombstone = FALSE
    AND fact.payload->>'cloud_resource_uid' = ANY(`+uidArg+`::text[])
    `+cloudResourceActiveFactWhereAs("fact")+authFor("fact")+`
  ORDER BY fact.payload->>'cloud_resource_uid', fact.observed_at DESC, fact.fact_id DESC
)`, `drift_multi_facts AS (
  SELECT DISTINCT ON (fact.payload->>'cloud_resource_uid')
         'drift_uid'::text AS row_kind,
         fact.payload->>'cloud_resource_uid' AS match_key,
         ''::text,
         COALESCE(NULLIF(BTRIM(fact.payload->>'owning_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), '') AS owning_repo_id,
         COALESCE(NULLIF(BTRIM(fact.payload->>'matched_terraform_state_address'), ''), '') AS terraform_state_address,
         COALESCE((
           SELECT NULLIF(BTRIM(ev->>'scope_id'), '')
           FROM jsonb_array_elements(COALESCE(fact.payload->'evidence', '[]'::jsonb)) AS ev
           WHERE ev->>'evidence_type' = 'terraform_config_resource'
             AND NULLIF(BTRIM(ev->>'scope_id'), '') IS NOT NULL
           LIMIT 1
         ), '') AS drift_config_scope_id,
         ''::text, ''::text, '{}'::jsonb
  `+cloudResourceKeyedFactsFromAs("fact", cloudResourceDistinctKeysFrom(uidArg), "keyed.domain_family = 'reducer_derived' AND keyed.fact_kind = 'reducer_multi_cloud_runtime_drift_finding' AND keyed.is_tombstone = FALSE", "keyed.payload->>'cloud_resource_uid'")+`
  WHERE fact.fact_kind = 'reducer_multi_cloud_runtime_drift_finding'
    AND fact.is_tombstone = FALSE
    AND fact.payload->>'cloud_resource_uid' = ANY(`+uidArg+`::text[])
    `+cloudResourceActiveFactWhereAs("fact")+authFor("fact")+`
  ORDER BY fact.payload->>'cloud_resource_uid', fact.observed_at DESC, fact.fact_id DESC
)`)
	unions = append(unions,
		"SELECT * FROM identity_facts",
		"SELECT * FROM drift_multi_facts",
	)

	if len(sourceFactIDs) > 0 {
		srcArg := bind(sourceFactIDs)
		ctes = append(ctes, `source_facts AS (
  SELECT 'source_fact'::text, fact.fact_id, ''::text, ''::text, ''::text, ''::text, ''::text, ''::text,
         COALESCE(fact.payload->'attributes', '{}'::jsonb)
  `+cloudResourceKeyedFactsFromAs("fact", cloudResourceDistinctKeysFrom(srcArg), "keyed.domain_family = 'cloud_infra' AND keyed.fact_kind IN ('aws_resource', 'ec2_instance_posture', 's3_bucket_posture', 'rds_instance_posture') AND keyed.is_tombstone = FALSE", "keyed.fact_id")+`
  WHERE fact.fact_kind IN ('aws_resource', 'ec2_instance_posture', 's3_bucket_posture', 'rds_instance_posture')
    AND fact.fact_id = ANY(`+srcArg+`::text[])
    `+cloudResourceActiveFactWhereAs("fact")+authFor("fact")+`
)`)
		unions = append(unions, "SELECT * FROM source_facts")
	}

	if len(arns) > 0 {
		arnCTEs, arnUnions := buildCloudResourceEnrichmentARNCTEs(bind(arns), repoArg, scopeArg, allScopes, authFor)
		ctes = append(ctes, arnCTEs...)
		unions = append(unions, arnUnions...)
	}

	return "WITH " + strings.Join(ctes, ",\n") + "\n" + strings.Join(unions, "\nUNION ALL\n"), args
}

func buildCloudResourceEnrichmentARNCTEs(
	arnArg, repoArg, scopeArg string,
	allScopes bool,
	authFor func(string) string,
) ([]string, []string) {
	stateAuth := authFor("fact")
	if !allScopes {
		stateAuth = " AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
			" OR fact.scope_id = ANY(" + scopeArg + "::text[])" +
			" OR COALESCE(NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'repo_id'), ''), '') = ANY(" + repoArg + "::text[]))"
	}
	idRawExpr := cloudResourceIdentityRawIdentityExpr("fact.")
	ctes := []string{`target_arns AS (
  SELECT DISTINCT CASE
           WHEN lower(btrim(arn)) LIKE '/subscriptions/%' THEN lower(btrim(arn))
           ELSE btrim(arn)
         END AS arn
  FROM unnest(` + arnArg + `::text[]) AS t(arn)
  WHERE btrim(arn) <> ''
)`, `identity_raw_facts AS (
  SELECT DISTINCT ON (` + idRawExpr + `)
         'identity_raw'::text AS row_kind,
         ` + idRawExpr + ` AS match_key,
         COALESCE(NULLIF(BTRIM(fact.payload->>'management_origin'), ''), '') AS management_origin,
         COALESCE(NULLIF(BTRIM(fact.payload->>'owning_repo_id'), ''), '') AS owning_repo_id,
         COALESCE(NULLIF(BTRIM(fact.payload->>'terraform_state_address'), ''), '') AS terraform_state_address,
         ''::text AS drift_config_scope_id,
         ''::text AS state_backend_kind,
         ''::text AS state_locator_hash,
         COALESCE(fact.payload->'attributes', '{}'::jsonb) AS attributes
  ` + cloudResourceKeyedFactsFromAs("fact", "(SELECT arn AS key FROM target_arns)",
		"keyed.domain_family = 'reducer_derived' AND keyed.fact_kind = 'reducer_cloud_resource_identity' AND keyed.is_tombstone = FALSE"+
			" AND btrim(COALESCE(keyed.payload->>'raw_identity', '')) <> ''",
		cloudResourceIdentityRawIdentityExpr("keyed.")) + `
  WHERE fact.fact_kind = 'reducer_cloud_resource_identity'
    AND fact.is_tombstone = FALSE
    AND btrim(COALESCE(fact.payload->>'raw_identity', '')) <> ''
    AND ` + idRawExpr + ` = ANY(SELECT arn FROM target_arns)
    ` + cloudResourceActiveFactWhereAs("fact") + authFor("fact") + `
  ORDER BY ` + idRawExpr + `, fact.observed_at DESC, fact.fact_id DESC
)`, `state_matches AS (
  SELECT DISTINCT ON (s.arn)
         'state_match'::text, s.arn, ''::text, s.config_repo_id, s.address, ''::text,
         COALESCE(snap.backend_kind, ''),
         COALESCE(NULLIF(snap.locator_hash, ''), split_part(s.scope_id, ':', 3)),
         '{}'::jsonb
  FROM (
    SELECT target.arn, fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id,
           COALESCE(NULLIF(BTRIM(fact.payload->>'address'), ''), '') AS address,
           COALESCE(NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'repo_id'), ''), '') AS config_repo_id
    FROM (
      SELECT arn FROM target_arns
      WHERE NOT (arn LIKE '/subscriptions/%' OR arn LIKE '//%')
    ) AS target
    CROSS JOIN LATERAL (
      SELECT f.fact_id, f.scope_id, f.generation_id, f.observed_at, f.is_tombstone, f.payload
      FROM fact_records AS f
      WHERE f.domain_family = 'cloud_infra'
        AND f.fact_kind = 'terraform_state_resource'
        AND btrim(COALESCE(f.payload->'attributes'->>'arn', '')) <> ''
        AND f.payload->'attributes'->>'arn' = target.arn
      OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = fact.generation_id AND generation.status = 'active'
    WHERE fact.is_tombstone = FALSE
      AND COALESCE(NULLIF(BTRIM(fact.payload->>'mode'), ''), 'managed') = 'managed'` + stateAuth + `
    UNION ALL
    SELECT target.arn, fact.scope_id, fact.generation_id, fact.observed_at, fact.fact_id,
           COALESCE(NULLIF(BTRIM(fact.payload->>'address'), ''), '') AS address,
           COALESCE(NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'repo_id'), ''), '') AS config_repo_id
    FROM (
      SELECT arn FROM target_arns
      WHERE arn LIKE '/subscriptions/%' OR arn LIKE '//%'
    ) AS target
    CROSS JOIN LATERAL (
      SELECT f.fact_id, f.scope_id, f.generation_id, f.observed_at, f.is_tombstone, f.payload
      FROM fact_records AS f
      WHERE f.domain_family = 'cloud_infra'
        AND f.fact_kind = 'terraform_state_resource'
        AND f.is_tombstone = FALSE
        AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed'
        AND ` + cloudResourceTFStateMultiCloudPredicate("f") + `
        AND (` + cloudResourceTFStateIdentityExpr("f") + `) = target.arn
      OFFSET 0
    ) AS fact
    JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = fact.generation_id AND generation.status = 'active'
    WHERE TRUE` + stateAuth + `
  ) AS s
  LEFT JOIN LATERAL (
    SELECT COALESCE(NULLIF(BTRIM(sf.payload->>'backend_kind'), ''), '') AS backend_kind,
           COALESCE(NULLIF(BTRIM(sf.payload->>'scope_locator_hash'), ''), NULLIF(BTRIM(sf.payload->>'locator_hash'), ''), '') AS locator_hash
    FROM fact_records AS sf
    WHERE sf.domain_family = 'cloud_infra'
      AND sf.scope_id = s.scope_id AND sf.generation_id = s.generation_id
      AND sf.fact_kind = 'terraform_state_snapshot' AND sf.is_tombstone = FALSE
    ORDER BY sf.observed_at DESC, sf.fact_id DESC LIMIT 1
  ) AS snap ON TRUE
  ORDER BY s.arn, s.observed_at DESC, s.fact_id DESC
)`, `drift_aws_facts AS (
  SELECT DISTINCT ON (fact.payload->>'arn')
         'drift_arn'::text, fact.payload->>'arn', ''::text,
         COALESCE(NULLIF(BTRIM(fact.payload->>'owning_repo_id'), ''), NULLIF(BTRIM(fact.payload->>'config_repo_id'), ''), ''),
         COALESCE(NULLIF(BTRIM(fact.payload->>'matched_terraform_state_address'), ''), ''),
         COALESCE((
           SELECT NULLIF(BTRIM(ev->>'scope_id'), '')
           FROM jsonb_array_elements(COALESCE(fact.payload->'evidence', '[]'::jsonb)) AS ev
           WHERE ev->>'evidence_type' = 'terraform_config_resource'
             AND NULLIF(BTRIM(ev->>'scope_id'), '') IS NOT NULL
           LIMIT 1
         ), ''),
         ''::text, ''::text, '{}'::jsonb
  ` + cloudResourceKeyedFactsFromAs("fact", cloudResourceDistinctKeysFrom(arnArg), "keyed.domain_family = 'reducer_derived' AND keyed.fact_kind = 'reducer_aws_cloud_runtime_drift_finding' AND keyed.is_tombstone = FALSE", "keyed.payload->>'arn'") + `
  WHERE fact.fact_kind = 'reducer_aws_cloud_runtime_drift_finding'
    AND fact.is_tombstone = FALSE
    AND fact.payload->>'arn' = ANY(` + arnArg + `::text[])
    ` + cloudResourceActiveFactWhereAs("fact") + authFor("fact") + `
  ORDER BY fact.payload->>'arn', fact.observed_at DESC, fact.fact_id DESC
)`}
	return ctes, []string{"SELECT * FROM identity_raw_facts", "SELECT * FROM state_matches", "SELECT * FROM drift_aws_facts"}
}
