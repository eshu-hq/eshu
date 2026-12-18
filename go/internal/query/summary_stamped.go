// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// cloudResourceSummaryStamped reports whether the #12438 stamp backfill
// marker is recorded. The marker gates the stamped summary query per
// request (one primary-key probe, mirroring the infra read model's
// backfill-complete check): before it exists the summary keeps the legacy
// fact-join query; after it exists every CloudResource owner row either
// carries builder/backfill stamps or fails closed in the stamped join. A
// probe error is returned, never a silent path choice, so a degraded reader
// cannot quietly serve the slow legacy query or undercount.
func (s *PostgresCloudResourceListStore) cloudResourceSummaryStamped(ctx context.Context) (bool, error) {
	stamped, err := ownerstore.CloudResourceStampBackfillComplete(ctx, s.db)
	if err != nil {
		return false, fmt.Errorf("cloud resource summary stamp gate: %w", err)
	}
	return stamped, nil
}

// cloudResourceStampedPaths probes both #12438 and #12444 markers. The
// origin-inputs path requires BOTH markers: stamped liveness without
// materialized origin inputs (or the reverse) keeps the legacy origin
// legs. A probe error is returned, never a silent path choice.
func (s *PostgresCloudResourceListStore) cloudResourceStampedPaths(ctx context.Context) (stamped bool, originStamped bool, err error) {
	stamped, err = s.cloudResourceSummaryStamped(ctx)
	if err != nil || !stamped {
		return stamped, false, err
	}
	originComplete, err := ownerstore.CloudResourceOriginInputsComplete(ctx, s.db)
	if err != nil {
		return false, false, fmt.Errorf("cloud resource origin inputs gate: %w", err)
	}
	return true, originComplete, nil
}

// buildCloudResourceSummaryForRequest picks the stamped or legacy summary
// builder for one request by the stamp backfill marker and logs the choice
// at debug level, so an operator can confirm which path serves
// count_cloud_resources without a per-request info log.
func (s *PostgresCloudResourceListStore) buildCloudResourceSummaryForRequest(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
) (string, []any, error) {
	stamped, originStamped, err := s.cloudResourceStampedPaths(ctx)
	if err != nil {
		return "", nil, err
	}
	path := "legacy_fact_join"
	if stamped {
		path = "stamped_owner_liveness"
	}
	originPath := "legacy_fact_origin"
	if originStamped {
		originPath = "stamped_origin_inputs"
	}
	slog.DebugContext(ctx, "cloud resource summary query path",
		"event_name", "cloud_resource_summary.query_path",
		"query_path", path,
		"origin_path", originPath,
	)
	if originStamped {
		query, args := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, matches)
		return query, args, nil
	}
	if stamped {
		query, args := buildCloudResourceSummaryStampedQueryWithMatches(filter, matches)
		return query, args, nil
	}
	query, args := buildCloudResourceSummaryQueryWithMatches(filter, matches)
	return query, args, nil
}

// buildOwningRepoSummaryBatchForPath picks the stamped or legacy owning-repo
// candidate batch builder for a path chosen once per summary request.
func buildOwningRepoSummaryBatchForPath(
	stamped bool,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) (string, []any) {
	if stamped {
		return buildCloudResourceOwningRepoSummaryStampedBatchQuery(filter, matches, afterResourceType, afterID, batchLimit)
	}
	return buildCloudResourceOwningRepoSummaryBatchQuery(filter, matches, afterResourceType, afterID, batchLimit)
}

// stampedOriginStampKeyExpr returns a bijective length-prefixed key for one
// (scope_id, generation_id) stamp so JSONB map lookups cannot collide across
// arbitrary scope or generation identifiers.
func stampedOriginStampKeyExpr(alias string) string {
	return "length(" + alias + ".scope_id)::text || ':' || " + alias + ".scope_id || ':' || " + alias + ".generation_id"
}

// buildStampedLiveOriginStampsCTE resolves active (scope_id, generation_id)
// pairs present in cloud_resource_origin_inputs once per query into a single
// JSONB map (~340 distinct stamps in production vs 100k+ satellite rows,
// #12554). Standard joins let PostgreSQL pick primary-key probes when distinct
// stamps are small and a bounded Hash Join when overestimated, keeping total
// plan cost below jit_above_cost. When !allScopes each entry stores whether
// the scope itself is directly granted; state legs also admit rows matching
// inp.config_repo_id = ANY(repoArg).
func buildStampedLiveOriginStampsCTE(allScopes bool, repoArg, scopeArg string) string {
	valExpr := "true"
	if !allScopes {
		valExpr = "((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[])) OR s.scope_id = ANY(" + scopeArg + "::text[]))"
	}
	return `live_origin_stamps AS MATERIALIZED (
  SELECT COALESCE(jsonb_object_agg(` + stampedOriginStampKeyExpr("s") + `, ` + valExpr + `), '{}'::jsonb) AS stamps
  FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM cloud_resource_origin_inputs
    WHERE is_tombstone = FALSE
  ) AS s
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = s.scope_id
   AND scope.active_generation_id = s.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = scope.scope_id
   AND generation.generation_id = s.generation_id
   AND generation.status = 'active'
)`
}

// stampedLiveOriginPredicate filters one cloud_resource_origin_inputs row
// against the materialized live_origin_stamps InitPlan JSONB map, eliminating
// per-row correlated EXISTS(SubPlan) scope probes (#12554).
func stampedLiveOriginPredicate(alias string, allScopes bool, repoArg string, state bool) string {
	key := stampedOriginStampKeyExpr(alias)
	if allScopes {
		return "(SELECT stamps FROM live_origin_stamps) ? (" + key + ")"
	}
	if !state {
		return "((SELECT stamps FROM live_origin_stamps) ->> (" + key + ")) = 'true'"
	}
	return "((SELECT stamps FROM live_origin_stamps) ? (" + key + ")) AND (((SELECT stamps FROM live_origin_stamps) ->> (" + key + ")) = 'true' OR " + alias + ".config_repo_id = ANY(" + repoArg + "::text[]))"
}

// stampedOriginRowFilter chooses between the materialized live_origin_stamps
// JSONB predicate (summary and managed-origin list paths) and the per-row
// EXISTS probe (early-stop observed list path, which never builds the map).
func stampedOriginRowFilter(allScopes bool, repoArg, scopeArg string, state, useLiveStampMap bool) string {
	if useLiveStampMap {
		return stampedLiveOriginPredicate("inp", allScopes, repoArg, state)
	}
	return stampedOriginActiveExists(allScopes, repoArg, scopeArg, state)
}

// stampedGroupedFromTallyCTE filters owner_tally against active owner scopes
// via standard liveness joins so PostgreSQL picks a bounded Hash Join instead
// of a cost-inflating LATERAL loop (keeping total cost below jit_above_cost).
func stampedGroupedFromTallyCTE(liveGrant string) string {
	whereClause := ""
	if liveGrant != "" {
		whereClause = "\n  WHERE " + liveGrant
	}
	return `grouped AS (
  SELECT tally.group_key, SUM(tally.owner_count)::bigint AS group_count
  FROM owner_tally AS tally
  ` + cloudResourceStampedLivenessJoinsOn("tally.scope_id", "tally.generation_id") + whereClause + `
  GROUP BY 1
)`
}

// stampedEstimatedLiveOriginPredicate is stampedLiveOriginPredicate wrapped
// in COALESCE(..., FALSE) for the managed summary leg CTEs (#12565). The
// planner has no statistics for the JSONB map lookups: it gives the `?`
// probe a 0.01 default and the granted `->> = 'true'` check 0.005, so a
// scoped tfstate leg of 1,650 live keys estimated 1 row and the tally
// nested-looped over its CTE scan (5.4M join-filter rows, 2.2 s). Wrapped,
// the planner uses its 0.5 boolean default. WHERE drops NULL and FALSE
// alike, so the wrapper changes no row.
func stampedEstimatedLiveOriginPredicate(allScopes bool, repoArg string, state bool) string {
	return "COALESCE(" + stampedLiveOriginPredicate("inp", allScopes, repoArg, state) + ", FALSE)"
}

// buildStampedManagedSummaryCTEs tallies candidate-driven applied/declared
// summaries through owner_tally (#12554). The inner OFFSET 0 fence computes
// raw_identity once per candidate owner, and the outer keyed OFFSET 0 fence
// keeps the group keys plain columns so the HashAggregate stays hashed and
// unspilled (#12553).
//
// The origin legs resolve once each into materialized per-key CTEs that the
// candidates hash-join (#12565). They return what the list path's
// per-owner LIMIT 1 laterals return: the identity legs keep the newest live
// row per key, and a tfstate key is present exactly when a live row matches
// it. The laterals cost about 4.5 per candidate each. At the scale fixture
// that came to about 128k of a 148k plan, over jit_above_cost, so every
// request compiled JIT code. The origin predicate is COALESCE-wrapped as in
// buildStampedGroupSummaryCTEs: bare, it gets the 0.005 default selectivity
// and the tally sorts under a GroupAggregate. The origin expression ends in
// 'unknown', never NULL, so the wrapper changes no row.
//
// withState joins the two tfstate legs. Only applied needs them: a tfstate
// match only ever yields 'applied' in cloudResourceEffectiveOriginSQL, and
// both of its 'declared' arms come before it, so the legs cannot change
// whether an owner is declared.
func buildStampedManagedSummaryCTEs(groupExpr, effectiveOriginExpr, originArg string, ownerConditions []string, liveGrant string, allScopes bool, repoArg string, withState bool) []string {
	innerWhere := append([]string{migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.")}, ownerConditions...)
	ctes := []string{
		stampedIdentityLegCTE("identity_uid", "active_origin_by_uid", stampedEstimatedLiveOriginPredicate(allScopes, repoArg, false)),
		stampedIdentityLegCTE("identity_raw", "active_origin_by_raw", stampedEstimatedLiveOriginPredicate(allScopes, repoArg, false)),
	}
	stateJoins := ""
	if withState {
		ctes = append(ctes,
			stampedStateKeysCTE("tfstate_arn", "active_origin_state_arn", "match_key", stampedEstimatedLiveOriginPredicate(allScopes, repoArg, true)),
			stampedStateKeysCTE("tfstate_mc", "active_origin_state_mc", "match_key", stampedEstimatedLiveOriginPredicate(allScopes, repoArg, true)))
		stateJoins = `
  LEFT JOIN active_origin_state_arn AS st_arn
    ON st_arn.match_key = ` + stampedStateARNKeyExpr + `
   AND ` + stampedStateARNGuard + `
  LEFT JOIN active_origin_state_mc AS st_mc
    ON st_mc.match_key = owner.raw_identity
   AND ` + stampedStateMultiCloudGuard("owner.raw_identity")
	}
	return append(ctes,
		`owner_tally AS MATERIALIZED (
  SELECT keyed.group_key, keyed.scope_id, keyed.generation_id, COUNT(*)::bigint AS owner_count
  FROM (
  SELECT `+groupExpr+` AS group_key,
         owner.winning_row->>'scope_id' AS scope_id,
         owner.winning_row->>'generation_id' AS generation_id
  FROM (
    SELECT owner.uid, owner.winning_row, `+cloudResourceOwnerRawIdentityExpr+` AS raw_identity
    FROM candidate_owners AS cand
    JOIN graph_node_owner AS owner ON owner.uid = cand.uid
    WHERE `+strings.Join(innerWhere, "\n      AND ")+`
    OFFSET 0
  ) AS owner
  LEFT JOIN active_origin_by_uid AS id_uid ON id_uid.match_key = owner.uid
  LEFT JOIN active_origin_by_raw AS id_raw ON id_raw.match_key = owner.raw_identity`+stateJoins+`
  WHERE COALESCE((`+effectiveOriginExpr+`) = `+originArg+`, FALSE)
  OFFSET 0
  ) AS keyed
  GROUP BY 1, 2, 3
)`,
		stampedGroupedFromTallyCTE(liveGrant),
	)
}

// buildStampedOriginSummaryBranch emits the stamped tally summary query for
// either the set-based group_by=management_origin / observed path or the
// candidate-driven applied / declared path (#12554).
func buildStampedOriginSummaryBranch(
	filter CloudResourceSummaryFilter,
	groupBranch bool,
	callerFilterStart int,
	conditions []string,
	liveGrant, repoArg, scopeArg string,
	ctes []string,
	bind func(any) string,
) string {
	if groupBranch {
		originExpr := cloudResourceEffectiveOriginSQL("owner.uid_origin", "owner.raw_origin", "owner.state_key IS NOT NULL", "'unknown'")
		hoistedAttrFilters := appendCloudResourceAttributeFilterConditions(nil, filter.Attributes, filter.AttributePrefix, bind)
		callerFilters := slices.Clone(conditions[callerFilterStart:])
		ownerConds := conditions[:callerFilterStart]
		if filter.ManagementOrigin != "" {
			ownerConds = append(ownerConds, "COALESCE(("+originExpr+") = "+bind(filter.ManagementOrigin)+", FALSE)")
		}
		ctes = append(ctes, buildStampedGroupOriginCTEs(filter.AllScopes, repoArg, scopeArg)...)
		ctes = append(ctes, buildStampedGroupSummaryCTEs(cloudResourceSummaryGroupExpr(filter.GroupBy, originExpr), hoistedAttrFilters, callerFilters, ownerConds, liveGrant)...)
		limit := bind(filter.Limit)
		offset := ""
		if filter.Offset > 0 {
			offset = bind(filter.Offset)
		}
		return cloudResourceSummarySelect(ctes, limit, offset)
	}
	originArg := bind(filter.ManagementOrigin)
	ctes = append(ctes, buildStampedManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg)...)
	withState := filter.ManagementOrigin == "applied"
	stateMatch := "FALSE"
	if withState {
		stateMatch = "(st_arn.match_key IS NOT NULL OR st_mc.match_key IS NOT NULL)"
	}
	effectiveOriginExpr := cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", stateMatch, "'unknown'")
	ctes = append(ctes, buildStampedManagedSummaryCTEs(cloudResourceSummaryGroupExpr(filter.GroupBy, effectiveOriginExpr), effectiveOriginExpr, originArg, conditions, liveGrant, filter.AllScopes, repoArg, withState)...)
	limit := bind(filter.Limit)
	offset := ""
	if filter.Offset > 0 {
		offset = bind(filter.Offset)
	}
	return cloudResourceSummarySelect(ctes, limit, offset)
}

// stampedStateProbeFrom emits the FROM/WHERE of one tfstate existence probe
// over cloud_resource_origin_inputs. The LEFT JOIN LATERAL probes
// (stampedStateLateral) and the observed-list anti-join
// (stampedStateAbsent) share it, so both match the same rows.
func stampedStateProbeFrom(leg, matchKeyExpr, guard string, allScopes bool, repoArg, scopeArg string, useLiveStampMap bool) string {
	return `FROM cloud_resource_origin_inputs AS inp
  WHERE ` + guard + `
    AND inp.leg = '` + leg + `'
    AND inp.match_key = ` + matchKeyExpr + `
    AND inp.is_tombstone = FALSE
    AND ` + stampedOriginRowFilter(allScopes, repoArg, scopeArg, true, useLiveStampMap)
}

// stampedStateAbsent emits a NOT EXISTS predicate that is true when no live
// tfstate row of the leg matches the owner: the row set a
// stampedStateLateral with the same arguments would find empty.
//
// The observed list uses this instead of filtering a LEFT JOIN LATERAL's
// constant column with IS NULL (#12563). The planner gives that IS NULL its
// default 0.005 selectivity once per probe, so 43,343 estimated owners fell
// to 217 and then 1. With LIMIT 51 the plan cost could not scale down and
// priced as a full scan (3.48M), so every request paid ~470 ms of JIT for a
// sub-millisecond early-stopping execution. As an anti join the estimate
// stays at the owner count and the plan keeps the owner page index order.
func stampedStateAbsent(leg, matchKeyExpr, guard string, allScopes bool, repoArg, scopeArg string) string {
	return `NOT EXISTS (
  SELECT 1
  ` + stampedStateProbeFrom(leg, matchKeyExpr, guard, allScopes, repoArg, scopeArg, false) + `
)`
}

// buildStampedIdentityLateralJoins emits the two identity-leg probes. The
// full stamped lateral set builds on it, and the observed list uses it
// alone because it tests the tfstate legs with stampedStateAbsent.
func buildStampedIdentityLateralJoins(allScopes bool, repoArg, scopeArg string, useLiveStampMap bool, raw string) string {
	return stampedIdentityLateral("identity_uid", "owner.uid", "id_uid", "TRUE", allScopes, repoArg, scopeArg, useLiveStampMap) + "\n" +
		stampedIdentityLateral("identity_raw", raw, "id_raw", "TRUE", allScopes, repoArg, scopeArg, useLiveStampMap)
}

// observedListOriginConditions returns the management_origin=observed list
// predicates over the id_uid/id_raw probes: no live managed tfstate row, and
// the identity-then-owner origin precedence resolves to the requested value.
// originStamped selects the #12563 anti-join form of the tfstate test; the
// legacy fact_records path still filters its lateral probes.
func observedListOriginConditions(originStamped, allScopes bool, repoArg, scopeArg, originArg string) []string {
	var state []string
	if originStamped {
		state = []string{
			stampedStateAbsent("tfstate_arn", stampedStateARNKeyExpr, stampedStateARNGuard, allScopes, repoArg, scopeArg),
			stampedStateAbsent("tfstate_mc", cloudResourceOwnerRawIdentityExpr, stampedStateMultiCloudGuard(cloudResourceOwnerRawIdentityExpr), allScopes, repoArg, scopeArg),
		}
	} else {
		state = []string{"st_arn.matched IS NULL", "st_mc.matched IS NULL"}
	}
	return append(state,
		"(id_uid.management_origin = 'observed' OR (id_uid.management_origin IS NULL AND id_raw.management_origin = 'observed') OR (id_uid.management_origin IS NULL AND id_raw.management_origin IS NULL AND NULLIF(BTRIM(owner.winning_row->>'management_origin'), '') = "+originArg+"))")
}
