// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// buildCloudResourceOriginLateralJoins emits the four identity-first OFFSET 0
// fenced LATERAL probes (matching the #7666/#12219 fence pattern) so Postgres
// always probes fact_records by identity/ARN index rather than looping over
// active_generations.
func buildCloudResourceOriginLateralJoins(allScopes bool, repoArg, scopeArg string, originStamped bool) string {
	if originStamped {
		return buildStampedCloudResourceOriginLateralJoins(allScopes, repoArg, scopeArg)
	}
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
      AND NULLIF(btrim(f.payload->>'cloud_resource_uid'), '') = owner.uid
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

// stampedOriginActiveExists emits the active-generation + grant EXISTS
// filter for one origin-inputs row (alias inp). It is the JOIN form's
// equivalent (scope and generation match by primary key, so the joins
// never duplicated a candidate), written as EXISTS so the lateral can
// walk the (leg, match_key, observed_at DESC, fact_id DESC) match index
// in order and stop at LIMIT 1 without a sort. state selects the tfstate
// grant (with the precomputed config_repo_id arm) over the identity one.
func stampedOriginActiveExists(allScopes bool, repoArg, scopeArg string, state bool) string {
	grant := ""
	if !allScopes {
		grant = " AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[])) OR inp.scope_id = ANY(" + scopeArg + "::text[])"
		if state {
			grant += " OR inp.config_repo_id = ANY(" + repoArg + "::text[])"
		}
		grant += ")"
	}
	return `EXISTS (
    SELECT 1 FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.generation_id = inp.generation_id
     AND generation.status = 'active'
    WHERE scope.scope_id = inp.scope_id
      AND scope.active_generation_id = inp.generation_id` + grant + `
  )`
}

// stampedIdentityLateral emits one newest-wins identity leg probe. The
// grant/active EXISTS filters run before the ORDER BY ... LIMIT 1 pick,
// exactly as the legacy laterals filter before picking.
func stampedIdentityLateral(leg, matchKeyExpr, alias, guard string, allScopes bool, repoArg, scopeArg string) string {
	return `LEFT JOIN LATERAL (
  SELECT inp.management_origin
  FROM cloud_resource_origin_inputs AS inp
  WHERE ` + guard + `
    AND inp.leg = '` + leg + `'
    AND inp.match_key = ` + matchKeyExpr + `
    AND inp.is_tombstone = FALSE
    AND inp.management_origin IS NOT NULL
    AND ` + stampedOriginActiveExists(allScopes, repoArg, scopeArg, false) + `
  ORDER BY inp.observed_at DESC, inp.fact_id DESC
  LIMIT 1
) AS ` + alias + ` ON TRUE`
}

// stampedStateLateral emits one tfstate existence probe (selectCol is
// "1 AS matched" for the list legs or "inp.match_key AS state_key" for
// the group scan leg).
func stampedStateLateral(leg, matchKeyExpr, guard, selectCol, alias string, allScopes bool, repoArg, scopeArg string) string {
	return `LEFT JOIN LATERAL (
  SELECT ` + selectCol + `
  FROM cloud_resource_origin_inputs AS inp
  WHERE ` + guard + `
    AND inp.leg = '` + leg + `'
    AND inp.match_key = ` + matchKeyExpr + `
    AND inp.is_tombstone = FALSE
    AND ` + stampedOriginActiveExists(allScopes, repoArg, scopeArg, true) + `
  LIMIT 1
) AS ` + alias + ` ON TRUE`
}

// buildStampedCloudResourceOriginLateralJoins is the #12444 twin of the
// legacy list/summary laterals over cloud_resource_origin_inputs.
// Tfstate managed mode is a materialization-time filter (see the
// materializer); tombstone, active generation, and grants stay
// query-time.
func buildStampedCloudResourceOriginLateralJoins(allScopes bool, repoArg, scopeArg string) string {
	raw := cloudResourceOwnerRawIdentityExpr
	return stampedIdentityLateral("identity_uid", "owner.uid", "id_uid", "TRUE", allScopes, repoArg, scopeArg) + "\n" +
		stampedIdentityLateral("identity_raw", raw, "id_raw", "TRUE", allScopes, repoArg, scopeArg) + "\n" +
		stampedStateLateral("tfstate_arn", "btrim(owner.winning_row->>'arn')",
			"btrim(COALESCE(owner.winning_row->>'arn', '')) <> ''", "1 AS matched", "st_arn", allScopes, repoArg, scopeArg) + "\n" +
		stampedStateLateral("tfstate_mc", raw,
			"btrim(COALESCE(owner.winning_row->>'arn', '')) = '' AND (("+raw+") LIKE '/subscriptions/%' OR ("+raw+") LIKE '//%')",
			"1 AS matched", "st_mc", allScopes, repoArg, scopeArg)
}

// buildStampedGroupOriginCTEs emits the group-path leg reductions:
// the two identity legs reduced newest-wins per match_key plus the
// distinct tfstate_scan keys, preserving the legacy group path's
// scan-key match set. The reductions are MATERIALIZED (computed once)
// and use EXISTS active/grant filters rather than joining
// active_generations: the two-column (scope_id, generation_id) join
// estimate collapses to ~1 row under the planner independence
// assumption for those correlated columns, and a 1-row pick estimate
// makes the planner rescan the picks per owner instead of
// hash-joining them (measured 29.5s+ at 33k live owners). The picks
// therefore join owners inside their own MATERIALIZED fence
// (owner_origin), before the stamped-liveness joins can collapse the
// owner estimate again: inside the fence the owner side estimates at
// full cardinality and every pick hash-joins in one pass.
func buildStampedGroupOriginCTEs(allScopes bool, repoArg, scopeArg string) []string {
	identityLeg := func(leg, name string) string {
		return name + ` AS MATERIALIZED (
  SELECT DISTINCT ON (inp.match_key) inp.match_key, inp.management_origin
  FROM cloud_resource_origin_inputs AS inp
  WHERE inp.leg = '` + leg + `'
    AND inp.is_tombstone = FALSE
    AND inp.management_origin IS NOT NULL
    AND ` + stampedOriginActiveExists(allScopes, repoArg, scopeArg, false) + `
  ORDER BY inp.match_key, inp.observed_at DESC, inp.fact_id DESC
)`
	}
	ownerOrigin := `owner_origin AS MATERIALIZED (
  SELECT owner.uid AS o_uid,
         id_uid.management_origin AS uid_origin,
         id_raw.management_origin AS raw_origin,
         st.state_key AS state_key
  FROM graph_node_owner AS owner
  LEFT JOIN active_origin_by_uid AS id_uid ON id_uid.match_key = owner.uid
  LEFT JOIN active_origin_by_raw AS id_raw ON id_raw.match_key = ` + cloudResourceOwnerRawIdentityExpr + `
  LEFT JOIN active_origin_state AS st ON st.state_key = ` + cloudResourceOwnerRawIdentityExpr + `
  WHERE ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + `
)`
	return []string{
		identityLeg("identity_uid", "active_origin_by_uid"),
		identityLeg("identity_raw", "active_origin_by_raw"),
		`active_origin_state AS MATERIALIZED (
  SELECT DISTINCT inp.match_key AS state_key
  FROM cloud_resource_origin_inputs AS inp
  WHERE inp.leg = 'tfstate_scan'
    AND inp.is_tombstone = FALSE
    AND ` + stampedOriginActiveExists(allScopes, repoArg, scopeArg, true) + `
)`,
		ownerOrigin,
	}
}

// buildCloudResourceOriginListQueryWithMatches is the legacy list builder
// kept as the pre-marker fallback and differential oracle.
func buildCloudResourceOriginListQueryWithMatches(
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) (string, []any) {
	return buildCloudResourceOriginListQuery(filter, matches, false, false)
}

// buildCloudResourceOriginListQuery builds the origin-filtered list page.
// stamped switches owner liveness to the #12438 stamps; originStamped
// switches the origin legs to cloud_resource_origin_inputs. originStamped
// is only set together with stamped (dual-marker gate), so a fully stamped
// list query reads no fact_records.
func buildCloudResourceOriginListQuery(
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
	stamped bool,
	originStamped bool,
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
	if stamped && managedOrigin {
		// The non-managed branch proves these verdicts inside its
		// LIMIT 1 liveness lateral (see
		// cloudResourceOwningRepoLivenessLateral); repeating them as
		// outer equalities would crush the owner row estimate and
		// lose the page-index early stop.
		conditions = append(conditions,
			"owner.winning_row->>'source_is_tombstone' = 'false'",
			"owner.winning_row->>'source_payload_appsync_key' = 'false'")
		if !filter.AllScopes {
			// The managed branch joins live_scope directly; the
			// non-managed branch carries this grant inside its
			// LIMIT 1 liveness lateral instead.
			conditions = append(conditions, "((live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY("+repoArg+"::text[])) OR live_scope.scope_id = ANY("+scopeArg+"::text[]))")
		}
	}
	if managedOrigin && !stamped {
		conditions = append(conditions,
			"fact.is_tombstone = FALSE",
			"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
			"("+effectiveOriginExpr+") = "+originArg,
		)
	} else if managedOrigin {
		conditions = append(conditions, "("+effectiveOriginExpr+") = "+originArg)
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

	lateralJoins := buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg, originStamped)
	if managedOrigin {
		ctes := []string{cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg)}
		ctes = append(ctes, buildManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg, originStamped)...)
		q := "WITH " + strings.Join(ctes, ",\n") + `
SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM candidate_owners AS cand
JOIN graph_node_owner AS owner ON owner.uid = cand.uid
` + managedListLiveness(stamped) + `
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
	if stamped {
		// Bare liveness joins here lost the LIMIT 1 fence: the planner
		// hash-joined every live scope/generation before the page
		// LIMIT could early-stop. The lateral probe keeps the
		// (resource_type, uid) owner index order and carries the
		// scoped grant inside.
		q := `SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM graph_node_owner AS owner
` + cloudResourceOwningRepoLivenessLateral(filter.AllScopes, repoArg, scopeArg, true) + `
` + lateralJoins + `
WHERE ` + strings.Join(conditions, "\n  AND ") + `
ORDER BY owner.winning_row->>'resource_type', owner.uid
LIMIT ` + limitArg
		return q, args
	}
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

func managedListLiveness(stamped bool) string {
	if stamped {
		return cloudResourceStampedLivenessJoins
	}
	return `JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id`
}

func buildManagedOriginCandidateCTEs(origin string, allScopes bool, originArg, repoArg, scopeArg string, originStamped bool) []string {
	if originStamped {
		return buildStampedManagedOriginCandidateCTEs(origin, allScopes, originArg, repoArg, scopeArg)
	}
	ctes := []string{`origin_identity_matches AS MATERIALIZED (
  SELECT NULLIF(btrim(id_fact.payload->>'cloud_resource_uid'), '') AS uid,
         ` + cloudResourceIdentityRawIdentityExpr("id_fact.") + ` AS raw_identity
  FROM fact_records AS id_fact
  JOIN active_generations AS ag
    ON ag.scope_id = id_fact.scope_id
   AND ag.generation_id = id_fact.generation_id
  WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity'
    AND id_fact.is_tombstone = FALSE
    AND NULLIF(btrim(id_fact.payload->>'management_origin'), '') IN ('applied', 'declared')
    AND NULLIF(btrim(id_fact.payload->>'management_origin'), '') = ` + originArg + `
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
    AND NULLIF(BTRIM(owner.winning_row->>'management_origin'), '') IN ('applied', 'declared')
    AND NULLIF(BTRIM(owner.winning_row->>'management_origin'), '') = ` + originArg,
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
