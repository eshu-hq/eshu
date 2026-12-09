// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// Cloud-resource evidence loaders moved to deployment for #6060 (they back
// deployment-trace cloud evidence). The names below forward so root callers
// and staying tests keep working; the single home is deployment.

const (
	uncorrelatedCloudResourceCandidateLimit = deployment.UncorrelatedCloudResourceCandidateLimit
	serviceCloudResourceDependencyLimit     = deployment.ServiceCloudResourceDependencyLimit
	infraResourceFreeTextPredicate          = deployment.InfraResourceFreeTextPredicate
)

func loadUncorrelatedCloudResourceCandidates(
	ctx context.Context,
	graph GraphQuery,
	serviceName string,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadUncorrelatedCloudResourceCandidates(ctx, graph, serviceName, limit)
}

func loadUncorrelatedCloudResourceCandidatesBounded(
	ctx context.Context,
	graph GraphQuery,
	serviceName string,
	limit int,
) ([]map[string]any, bool, error) {
	return deployment.LoadUncorrelatedCloudResourceCandidatesBounded(ctx, graph, serviceName, limit)
}

func loadMaterializedServiceCloudResourceDependencies(
	ctx context.Context,
	graph GraphQuery,
	repoID string,
	workloadID string,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadMaterializedServiceCloudResourceDependencies(ctx, graph, repoID, workloadID, limit)
}

func loadConfigDerivedCloudResourceDependencies(
	ctx context.Context,
	graph GraphQuery,
	deploymentEvidence map[string]any,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadConfigDerivedCloudResourceDependencies(ctx, graph, deploymentEvidence, limit)
}

func loadConfigDerivedCloudResourceDependenciesBounded(
	ctx context.Context,
	graph GraphQuery,
	deploymentEvidence map[string]any,
	limit int,
) ([]map[string]any, bool, error) {
	return deployment.LoadConfigDerivedCloudResourceDependenciesBounded(ctx, graph, deploymentEvidence, limit)
}

func configReadCloudResourceAnchors(deploymentEvidence map[string]any) ([]string, bool) {
	return deployment.ConfigReadCloudResourceAnchors(deploymentEvidence)
}

const (
	cloudOriginOverrideBatchSize = 500
	cloudOriginMaxBatches        = 50
)

// ListCloudResourceIdentityPage returns the bounded identity page. When
// ManagementOrigin is set, it executes a single indexed set-based SQL query
// bridging graph_node_owner to active reducer_cloud_resource_identity (via
// cloud_resource_uid and raw_identity/arn) and active terraform_state_resource
// facts.
func (s *PostgresCloudResourceListStore) ListCloudResourceIdentityPage(
	ctx context.Context,
	filter CloudResourceListPageFilter,
) (CloudResourceListPageResult, error) {
	if s == nil || s.db == nil {
		return CloudResourceListPageResult{}, fmt.Errorf("cloud resource list database is required")
	}
	if filter.ManagementOrigin != "" {
		var matches cloudResourceFactMatches
		if filter.OwningRepoID != "" {
			var err error
			matches, err = s.loadCloudResourceRepoMatches(
				ctx, filter.OwningRepoID, filter.Provider, filter.ResourceType, filter.AccountID,
				filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
			)
			if err != nil {
				return CloudResourceListPageResult{}, err
			}
		}
		identities, scanTruncated, err := s.listCloudResourceIdentitiesByOriginPage(ctx, filter, matches)
		if err != nil {
			return CloudResourceListPageResult{}, err
		}
		return CloudResourceListPageResult{Identities: identities, ScanTruncated: scanTruncated}, nil
	}
	identities, err := s.ListCloudResourceIdentities(ctx, filter)
	if err != nil {
		return CloudResourceListPageResult{}, err
	}
	return CloudResourceListPageResult{Identities: identities}, nil
}

func (s *PostgresCloudResourceListStore) listCloudResourceIdentitiesByOrigin(
	ctx context.Context,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) ([]CloudResourceListIdentity, error) {
	identities, _, err := s.listCloudResourceIdentitiesByOriginPage(ctx, filter, matches)
	return identities, err
}

func (s *PostgresCloudResourceListStore) listCloudResourceIdentitiesByOriginPage(
	ctx context.Context,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) ([]CloudResourceListIdentity, bool, error) {
	q, args := buildCloudResourceOriginListQueryWithMatches(filter, matches)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false, fmt.Errorf("select cloud resource identity origin page: %w", err)
	}
	defer func() { _ = rows.Close() }()

	identities := make([]CloudResourceListIdentity, 0, min(filter.Limit, 64))
	for rows.Next() {
		var id CloudResourceListIdentity
		if err := rows.Scan(&id.UID, &id.ResourceType); err != nil {
			return nil, false, fmt.Errorf("scan cloud resource identity origin page: %w", err)
		}
		identities = append(identities, id)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate cloud resource identity origin page: %w", err)
	}
	return identities, false, nil
}

// buildCloudResourceOriginLateralJoins emits the four identity-first OFFSET 0
// fenced LATERAL probes (matching the #7666/#12219 fence pattern) so Postgres
// always probes fact_records by identity/ARN index rather than looping over
// active_generations.
func buildCloudResourceOriginLateralJoins(allScopes bool, repoArg, scopeArg string) string {
	factAuth := func(scopeAlias, factAlias string) string {
		if allScopes {
			return ""
		}
		return "\n    AND ((" + scopeAlias + ".scope_kind = 'repository' AND " + scopeAlias + ".source_key = ANY(" + repoArg + "::text[]))" +
			" OR " + factAlias + ".scope_id = ANY(" + scopeArg + "::text[]))"
	}
	stateAuth := ""
	if !allScopes {
		stateAuth = "\n    AND ((scope_s.scope_kind = 'repository' AND scope_s.source_key = ANY(" + repoArg + "::text[]))" +
			" OR st_f.scope_id = ANY(" + scopeArg + "::text[])" +
			" OR COALESCE(NULLIF(BTRIM(st_f.payload->>'config_repo_id'), ''), NULLIF(BTRIM(st_f.payload->>'repo_id'), ''), '') = ANY(" + repoArg + "::text[]))"
	}
	return `LEFT JOIN LATERAL (
  SELECT NULLIF(btrim(id_u.payload->>'management_origin'), '') AS management_origin
  FROM (
    SELECT f.scope_id, f.generation_id, f.observed_at, f.fact_id, f.payload
    FROM fact_records AS f
    WHERE f.fact_kind = 'reducer_cloud_resource_identity'
      AND f.is_tombstone = FALSE
      AND f.payload->>'cloud_resource_uid' = owner.uid
    OFFSET 0
  ) AS id_u
  JOIN ingestion_scopes AS sc_u
    ON sc_u.scope_id = id_u.scope_id
   AND sc_u.active_generation_id = id_u.generation_id
  JOIN scope_generations AS gen_u
    ON gen_u.scope_id = sc_u.scope_id
   AND gen_u.generation_id = id_u.generation_id
   AND gen_u.status = 'active'
  WHERE NULLIF(btrim(id_u.payload->>'management_origin'), '') IS NOT NULL` + factAuth("sc_u", "id_u") + `
  ORDER BY id_u.observed_at DESC, id_u.fact_id DESC
  LIMIT 1
) AS id_uid ON TRUE
LEFT JOIN LATERAL (
  SELECT NULLIF(btrim(id_r.payload->>'management_origin'), '') AS management_origin
  FROM (
    SELECT f.scope_id, f.generation_id, f.observed_at, f.fact_id, f.payload
    FROM fact_records AS f
    WHERE (` + cloudResourceOwnerRawIdentityExpr + `) IS NOT NULL
      AND f.fact_kind = 'reducer_cloud_resource_identity'
      AND f.is_tombstone = FALSE
      AND btrim(COALESCE(f.payload->>'raw_identity', '')) <> ''
      AND ` + cloudResourceIdentityRawIdentityExpr("f.") + ` = ` + cloudResourceOwnerRawIdentityExpr + `
    OFFSET 0
  ) AS id_r
  JOIN ingestion_scopes AS sc_r
    ON sc_r.scope_id = id_r.scope_id
   AND sc_r.active_generation_id = id_r.generation_id
  JOIN scope_generations AS gen_r
    ON gen_r.scope_id = sc_r.scope_id
   AND gen_r.generation_id = id_r.generation_id
   AND gen_r.status = 'active'
  WHERE NULLIF(btrim(id_r.payload->>'management_origin'), '') IS NOT NULL` + factAuth("sc_r", "id_r") + `
  ORDER BY id_r.observed_at DESC, id_r.fact_id DESC
  LIMIT 1
) AS id_raw ON TRUE
LEFT JOIN LATERAL (
  SELECT 1 AS matched
  FROM (
    SELECT f.scope_id, f.generation_id, f.is_tombstone, f.payload
    FROM fact_records AS f
    WHERE btrim(COALESCE(owner.winning_row->>'arn', '')) <> ''
      AND f.fact_kind = 'terraform_state_resource'
      AND btrim(COALESCE(f.payload->'attributes'->>'arn', '')) <> ''
      AND f.payload->'attributes'->>'arn' = btrim(owner.winning_row->>'arn')
    OFFSET 0
  ) AS st_f
  JOIN ingestion_scopes AS scope_s
    ON scope_s.scope_id = st_f.scope_id
   AND scope_s.active_generation_id = st_f.generation_id
  JOIN scope_generations AS gen_s
    ON gen_s.scope_id = scope_s.scope_id
   AND gen_s.generation_id = st_f.generation_id
   AND gen_s.status = 'active'
  WHERE st_f.is_tombstone = FALSE
    AND COALESCE(NULLIF(btrim(st_f.payload->>'mode'), ''), 'managed') = 'managed'` + stateAuth + `
  LIMIT 1
) AS st_arn ON TRUE
LEFT JOIN LATERAL (
  SELECT 1 AS matched
  FROM (
    SELECT f.scope_id, f.generation_id, f.payload
    FROM fact_records AS f
    WHERE btrim(COALESCE(owner.winning_row->>'arn', '')) = ''
      AND ((` + cloudResourceOwnerRawIdentityExpr + `) LIKE '/subscriptions/%' OR (` + cloudResourceOwnerRawIdentityExpr + `) LIKE '//%')
      AND f.fact_kind = 'terraform_state_resource'
      AND f.is_tombstone = FALSE
      AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed'
      AND ` + cloudResourceTFStateMultiCloudPredicate("f") + `
      AND (` + cloudResourceTFStateIdentityExpr("f") + `) = ` + cloudResourceOwnerRawIdentityExpr + `
    OFFSET 0
  ) AS st_f
  JOIN ingestion_scopes AS scope_s
    ON scope_s.scope_id = st_f.scope_id
   AND scope_s.active_generation_id = st_f.generation_id
  JOIN scope_generations AS gen_s
    ON gen_s.scope_id = scope_s.scope_id
   AND gen_s.generation_id = st_f.generation_id
   AND gen_s.status = 'active'
  WHERE TRUE` + stateAuth + `
  LIMIT 1
) AS st_mc ON TRUE`
}

func buildCloudResourceOriginListQueryWithMatches(
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) (string, []any) {
	args := make([]any, 0, 14)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}
	originArg := bind(filter.ManagementOrigin)

	managedOrigin := filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared"
	effectiveOriginExpr := cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", "(st_arn.matched IS NOT NULL OR st_mc.matched IS NOT NULL)", "''")
	conditions := []string{
		migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
	}
	if managedOrigin {
		conditions = append(conditions,
			"fact.is_tombstone = FALSE",
			"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
			"("+effectiveOriginExpr+") = "+originArg,
		)
	} else if filter.ManagementOrigin == "observed" {
		conditions = append(conditions,
			"st_arn.matched IS NULL",
			"st_mc.matched IS NULL",
			"(id_uid.management_origin = 'observed' OR (id_uid.management_origin IS NULL AND id_raw.management_origin = 'observed') OR (id_uid.management_origin IS NULL AND id_raw.management_origin IS NULL AND NULLIF(BTRIM(owner.winning_row->>'management_origin'), '') = "+originArg+"))",
		)
	} else {
		conditions = append(conditions, "("+effectiveOriginExpr+") = "+originArg)
	}
	if filter.Provider != "" {
		conditions = append(conditions, cloudResourceOwnerProviderCondition(filter.Provider, bind))
	}
	if filter.ResourceType != "" {
		conditions = append(conditions, "owner.winning_row->>'resource_type' = "+bind(filter.ResourceType))
	}
	if filter.Region != "" {
		conditions = append(conditions, "owner.winning_row->>'region' = "+bind(filter.Region))
	}
	if filter.AccountID != "" {
		conditions = append(conditions, "owner.winning_row->>'account_id' = "+bind(filter.AccountID))
	}
	noOriginFilter := filter
	noOriginFilter.ManagementOrigin = ""
	conditions = appendExtendedCloudResourceFilterConditions(conditions, noOriginFilter, matches, bind)
	if filter.AfterID != "" {
		conditions = append(conditions, "(owner.winning_row->>'resource_type', owner.uid) > ("+bind(filter.AfterResourceType)+", "+bind(filter.AfterID)+")")
	}
	limitArg := bind(filter.Limit)

	lateralJoins := buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg)
	if managedOrigin {
		ctes := []string{cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg)}
		ctes = append(ctes, buildManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg)...)
		q := "WITH " + strings.Join(ctes, ",\n") + `
SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM candidate_owners AS cand
JOIN graph_node_owner AS owner ON owner.uid = cand.uid
JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id
` + lateralJoins + `
WHERE ` + strings.Join(conditions, "\n  AND ") + `
ORDER BY owner.winning_row->>'resource_type', owner.uid
LIMIT ` + limitArg
		return q, args
	}

	// For management_origin=observed (and any non-managed origin), preserve
	// graph_node_owner's (resource_type, uid) index order by checking the active
	// source fact through a LIMIT 1 LATERAL probe instead of a Hash Join so
	// Postgres early-stops as soon as LIMIT rows match.
	srcAuth := ""
	if !filter.AllScopes {
		srcAuth = "\n    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
			" OR fact.scope_id = ANY(" + scopeArg + "::text[]))"
	}
	q := `SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM graph_node_owner AS owner
JOIN LATERAL (
  SELECT 1 AS matched
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = scope.scope_id
   AND generation.generation_id = fact.generation_id
   AND generation.status = 'active'
  WHERE fact.fact_id = owner.winning_row->>'source_fact_id'
    AND fact.is_tombstone = FALSE` + srcAuth + `
    AND fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key'
    AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'
  LIMIT 1
) AS src_ok ON TRUE
` + lateralJoins + `
WHERE ` + strings.Join(conditions, "\n  AND ") + `
ORDER BY owner.winning_row->>'resource_type', owner.uid
LIMIT ` + limitArg
	return q, args
}

func buildManagedOriginCandidateCTEs(origin string, allScopes bool, originArg, repoArg, scopeArg string) []string {
	ctes := []string{`origin_identity_matches AS MATERIALIZED (
  SELECT NULLIF(btrim(id_fact.payload->>'cloud_resource_uid'), '') AS uid,
         ` + cloudResourceIdentityRawIdentityExpr("id_fact.") + ` AS raw_identity
  FROM fact_records AS id_fact
  JOIN active_generations AS ag
    ON ag.scope_id = id_fact.scope_id
   AND ag.generation_id = id_fact.generation_id
  WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity'
    AND id_fact.is_tombstone = FALSE
    AND id_fact.payload->>'management_origin' IN ('applied', 'declared')
    AND id_fact.payload->>'management_origin' = ` + originArg + `
)`}
	candArms := []string{
		`  SELECT owner.uid
  FROM origin_identity_matches AS m
  JOIN graph_node_owner AS owner ON owner.uid = m.uid
  WHERE m.uid IS NOT NULL
    AND ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		`  SELECT owner.uid
  FROM origin_identity_matches AS m
  JOIN graph_node_owner AS owner
    ON ` + cloudResourceOwnerRawIdentityExpr + ` = m.raw_identity
  WHERE m.raw_identity IS NOT NULL
    AND ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + `
    AND (` + cloudResourceOwnerRawIdentityExpr + `) IS NOT NULL`,
		`  SELECT owner.uid
  FROM graph_node_owner AS owner
  WHERE ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + `
    AND owner.winning_row->>'management_origin' IN ('applied', 'declared')
    AND owner.winning_row->>'management_origin' = ` + originArg,
	}
	if origin == "applied" {
		candStateFrom := `FROM active_generations AS ag_st
  JOIN fact_records AS st_cand ON st_cand.scope_id = ag_st.scope_id AND st_cand.generation_id = ag_st.generation_id
  WHERE st_cand.fact_kind = 'terraform_state_resource'`
		if !allScopes {
			candStateFrom = `FROM ingestion_scopes AS sc_st
  JOIN scope_generations AS gen_st ON gen_st.scope_id = sc_st.scope_id AND gen_st.generation_id = sc_st.active_generation_id AND gen_st.status = 'active'
  JOIN fact_records AS st_cand ON st_cand.scope_id = sc_st.scope_id AND st_cand.generation_id = sc_st.active_generation_id
  WHERE st_cand.fact_kind = 'terraform_state_resource'
    AND ((sc_st.scope_kind = 'repository' AND sc_st.source_key = ANY(` + repoArg + `::text[])) OR st_cand.scope_id = ANY(` + scopeArg + `::text[]) OR COALESCE(NULLIF(BTRIM(st_cand.payload->>'config_repo_id'), ''), NULLIF(BTRIM(st_cand.payload->>'repo_id'), ''), '') = ANY(` + repoArg + `::text[]))`
		}
		ctes = append(ctes, `active_state_candidates AS (
  SELECT DISTINCT state_key
  FROM (
    SELECT `+cloudResourceTFStateScanKeyExpr("st_cand")+` AS state_key
    `+candStateFrom+`
      AND st_cand.is_tombstone = FALSE
      AND COALESCE(NULLIF(btrim(st_cand.payload->>'mode'), ''), 'managed') = 'managed'
  ) AS tf_keys
  WHERE state_key IS NOT NULL
)`)
		candArms = append(candArms, `  SELECT owner.uid
  FROM active_state_candidates AS sc
  JOIN graph_node_owner AS owner
    ON `+cloudResourceOwnerRawIdentityExpr+` = sc.state_key
  WHERE `+migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.")+`
    AND (`+cloudResourceOwnerRawIdentityExpr+`) IS NOT NULL`)
	}
	ctes = append(ctes, "candidate_owners AS (\n"+strings.Join(candArms, "\n  UNION\n")+"\n)")
	return ctes
}

func cloudResourceSummaryGroupExpr(groupBy, effectiveOriginExpr string) string {
	switch groupBy {
	case "provider":
		return cloudResourceProviderGroupExpr
	case "account_id":
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'account_id'), ''), 'unknown')"
	case "region":
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'region'), ''), 'unknown')"
	case "management_origin":
		if effectiveOriginExpr != "" {
			return effectiveOriginExpr
		}
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown')"
	default:
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'resource_type'), ''), 'unknown')"
	}
}

func cloudResourceActiveGenerationsCTE(allScopes bool, repoArg, scopeArg string) string {
	auth := ""
	if !allScopes {
		auth = "\n    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
			" OR scope.scope_id = ANY(" + scopeArg + "::text[]))"
	}
	return `active_generations AS NOT MATERIALIZED (
  SELECT scope.scope_id, scope.active_generation_id AS generation_id
  FROM ingestion_scopes AS scope
  JOIN scope_generations AS generation
    ON generation.scope_id = scope.scope_id
   AND generation.generation_id = scope.active_generation_id
  WHERE generation.status = 'active'` + auth + `
)`
}

func cloudResourceEffectiveOriginSQL(idUIDCol, idRawCol, stateMatchCond, emptyFallback string) string {
	idOrigin := "COALESCE(" + idUIDCol + ", " + idRawCol + ")"
	ownerOrigin := "NULLIF(BTRIM(owner.winning_row->>'management_origin'), '')"
	return "CASE" +
		" WHEN " + idOrigin + " = 'declared' THEN 'declared'" +
		" WHEN " + idOrigin + " = 'applied' THEN 'applied'" +
		" WHEN " + idOrigin + " IS NULL AND " + ownerOrigin + " = 'declared' THEN 'declared'" +
		" WHEN " + stateMatchCond + " THEN 'applied'" +
		" WHEN " + idOrigin + " IS NOT NULL THEN " + idOrigin +
		" ELSE COALESCE(" + ownerOrigin + ", " + emptyFallback + ") END"
}
