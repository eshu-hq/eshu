// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"go.opentelemetry.io/otel"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// PostgresMultiCloudRuntimeDriftStore adapts active reducer-materialized
// runtime drift facts to the query package's stable readback contract. It is
// the Postgres-backed implementation of MultiCloudRuntimeDriftStore,
// aggregating BOTH reducer_multi_cloud_runtime_drift_finding (gcp, azure) and
// reducer_aws_cloud_runtime_drift_finding (aws) rows via
// postgres.MultiCloudRuntimeDriftFindingStore.ListActiveFindingsAcrossProviders
// / CountActiveFindingsAcrossProviders (#5759 follow-up) -- one bounded,
// globally ordered SQL query per call, not a per-provider fan-out.
type PostgresMultiCloudRuntimeDriftStore struct {
	store postgres.MultiCloudRuntimeDriftFindingStore
}

// NewPostgresMultiCloudRuntimeDriftStore creates a query adapter over
// runtime drift reducer facts in Postgres, instrumenting the underlying
// database so the readback inherits the shared store telemetry.
func NewPostgresMultiCloudRuntimeDriftStore(db *sql.DB) *PostgresMultiCloudRuntimeDriftStore {
	storeDB := &postgres.InstrumentedDB{
		Inner:     postgres.SQLDB{DB: db},
		Tracer:    otel.Tracer(telemetry.DefaultSignalName),
		StoreName: "multi_cloud_runtime_drift",
	}
	return &PostgresMultiCloudRuntimeDriftStore{
		store: postgres.NewMultiCloudRuntimeDriftFindingStore(storeDB),
	}
}

// NewPostgresMultiCloudRuntimeDriftStoreWithReadStore creates the runtime
// drift adapter over a guarded query-only connection. It keeps the same
// Postgres query telemetry as the legacy constructor.
func NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(reader db.Queryer) *PostgresMultiCloudRuntimeDriftStore {
	instrumented := &postgres.InstrumentedQueryer{
		Inner:     reader,
		Tracer:    otel.Tracer(telemetry.DefaultSignalName),
		StoreName: "multi_cloud_runtime_drift",
	}
	return &PostgresMultiCloudRuntimeDriftStore{
		store: postgres.NewMultiCloudRuntimeDriftFindingReader(instrumented),
	}
}

// ListActiveMultiCloudRuntimeDriftFindings returns one bounded, globally
// ordered page of active runtime drift findings for the caller's scope,
// aggregated across the provider-neutral (gcp, azure) and AWS-specific fact
// kinds (#5759 follow-up) via postgres.ListActiveFindingsAcrossProviders.
func (s *PostgresMultiCloudRuntimeDriftStore) ListActiveMultiCloudRuntimeDriftFindings(
	ctx context.Context,
	filter MultiCloudRuntimeDriftFilter,
) ([]MultiCloudRuntimeDriftFindingRow, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.store.ListActiveFindingsAcrossProviders(ctx, cloudRuntimeDriftAggregateFilterToStore(filter))
	if err != nil {
		return nil, err
	}
	out := make([]MultiCloudRuntimeDriftFindingRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, cloudRuntimeDriftAggregateRowFromStore(row))
	}
	return out, nil
}

// CountActiveMultiCloudRuntimeDriftFindings returns the total active finding
// count for the same bounded, provider-aggregated filters used by the list
// path.
func (s *PostgresMultiCloudRuntimeDriftStore) CountActiveMultiCloudRuntimeDriftFindings(
	ctx context.Context,
	filter MultiCloudRuntimeDriftFilter,
) (int, error) {
	if s == nil {
		return 0, nil
	}
	return s.store.CountActiveFindingsAcrossProviders(ctx, cloudRuntimeDriftAggregateFilterToStore(filter))
}

func multiCloudRuntimeDriftRowFromStore(
	row postgres.MultiCloudRuntimeDriftFindingRow,
) MultiCloudRuntimeDriftFindingRow {
	return MultiCloudRuntimeDriftFindingRow{
		FactID:                       row.FactID,
		ScopeID:                      row.ScopeID,
		GenerationID:                 row.GenerationID,
		SourceSystem:                 row.SourceSystem,
		Provider:                     row.Provider,
		CloudResourceUID:             row.CloudResourceUID,
		RawIdentity:                  row.RawIdentity,
		FindingKind:                  row.FindingKind,
		ManagementStatus:             row.ManagementStatus,
		Confidence:                   row.Confidence,
		MatchedTerraformStateAddress: row.MatchedTerraformStateAddress,
		MissingEvidence:              row.MissingEvidence,
		WarningFlags:                 row.WarningFlags,
		RecommendedAction:            row.RecommendedAction,
		DriftedAttributes:            driftedAttributesFromEvidence(row.Evidence),
	}
}

var cloudResourceOwnerRawIdentityExpr = migrations.CloudResourceOwnerRawIdentitySQL("owner.")

func cloudResourceIdentityRawIdentityExpr(tablePrefix string) string {
	return migrations.CloudResourceIdentityRawIdentitySQL(tablePrefix)
}

const cloudResourceProviderGroupExpr = `CASE lower(BTRIM(COALESCE(owner.winning_row->>'collector_kind', '')))
  WHEN 'aws' THEN 'aws'
  WHEN 'aws_cloud' THEN 'aws'
  WHEN 'gcp' THEN 'gcp'
  WHEN 'gcp_cloud' THEN 'gcp'
  WHEN 'azure' THEN 'azure'
  WHEN 'azure_cloud' THEN 'azure'
  WHEN 'cloudflare' THEN 'cloudflare'
  ELSE COALESCE(NULLIF(lower(BTRIM(owner.winning_row->>'collector_kind')), ''), 'unknown')
END`

// buildCloudResourceSummaryQueryWithMatches builds the legacy summary query:
// owner liveness is proved by joining fact_records on the winning
// source_fact_id plus the active_generations CTE. It stays shipped as the
// pre-marker fallback and as the differential test's old-query source
// (#12438); buildCloudResourceSummaryStampedQueryWithMatches is the same
// builder with the stamped liveness leg.
func buildCloudResourceSummaryQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
	return buildCloudResourceSummaryQuery(filter, matches, false, false)
}

// buildCloudResourceSummaryStampedQueryWithMatches builds the #12438 stamped
// summary query: owner liveness is proved by joining ingestion_scopes and
// scope_generations on the winning_row scope_id/generation stamps (written
// by every CloudResource row builder and the stamp backfill), re-checking at
// query time that the stamped generation is still the scope's active
// generation, still status='active', and still inside the caller's
// repository/scope grant — the same grant predicate the legacy
// active_generations CTE enforced. The tombstone and AppSync-key payload
// predicates read the verdicts stamped at row-build time; unstamped rows
// match no scope/generation pair and stay uncounted. Management-origin
// branches keep their kind-filtered identity/tfstate fact reads. Known
// limit: a stamped row whose winning fact is later deleted while its
// generation stays active stays counted here, whereas the legacy fact join
// would drop it; no production deleter does this today.
func buildCloudResourceSummaryStampedQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
	return buildCloudResourceSummaryQuery(filter, matches, true, false)
}

// buildCloudResourceSummaryOriginStampedQueryWithMatches is the fully
// stamped #12444 summary: stamped liveness plus origin legs over
// cloud_resource_origin_inputs, so the SQL reads no fact_records at all.
// The dual-marker gate in summary_stamped.go selects it only when both
// the stamp and origin-inputs markers exist.
func buildCloudResourceSummaryOriginStampedQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
	return buildCloudResourceSummaryQuery(filter, matches, true, true)
}

// cloudResourceStampedLivenessJoins proves an owner row's stamped generation
// is still its scope's active, status='active' generation. A blank or absent
// stamp matches nothing, so legacy rows fail closed until backfilled.
var cloudResourceStampedLivenessJoins = cloudResourceStampedLivenessJoinsOn(
	"owner.winning_row->>'scope_id'", "owner.winning_row->>'generation_id'")

// cloudResourceStampedLivenessJoinsOn is the stamp liveness check over any
// pair of stamp expressions: per owner row, or per tallied stamp (#12517).
func cloudResourceStampedLivenessJoinsOn(scopeIDExpr, generationIDExpr string) string {
	return `JOIN ingestion_scopes AS live_scope ON live_scope.scope_id = ` + scopeIDExpr + ` AND live_scope.active_generation_id = ` + generationIDExpr + `
  JOIN scope_generations AS live_generation ON live_generation.scope_id = live_scope.scope_id AND live_generation.generation_id = live_scope.active_generation_id AND live_generation.status = 'active'`
}

func buildCloudResourceSummaryQuery(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches, stamped bool, originStamped bool) (string, []any) {
	args := make([]any, 0, 12)
	bind := func(value any) string { args = append(args, value); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}
	managedSummary := filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared"
	needOriginEarly := filter.ManagementOrigin != "" || filter.GroupBy == "management_origin"
	stampedGroupBranch := stamped && originStamped && needOriginEarly && !managedSummary
	// The stamped group path applies the partial-index predicate inside its
	// own owner scan and checks the grant on tallied stamps (liveGrant).
	var conditions []string
	if !stampedGroupBranch {
		conditions = append(conditions, migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."))
	}
	conditions = append(conditions, "owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'")
	liveGrant := ""
	if stamped {
		if stampedGroupBranch {
			// IS DISTINCT FROM 'true' is equivalent here: stamps are
			// written atomically (one jsonb merge in every builder and
			// the backfill), so a row passing the stamped liveness
			// join always carries both verdicts, and an unstamped row
			// fails that join on its missing scope stamp. The
			// equality form crushes the planner owner estimate to ~1
			// row (default jsonb equality selectivity, squared),
			// which suppresses hash and parallel plans.
			conditions = append(conditions,
				"owner.winning_row->>'source_is_tombstone' IS DISTINCT FROM 'true'",
				"owner.winning_row->>'source_payload_appsync_key' IS DISTINCT FROM 'true'")
		} else {
			conditions = append(conditions,
				"owner.winning_row->>'source_is_tombstone' = 'false'",
				"owner.winning_row->>'source_payload_appsync_key' = 'false'")
		}
		if !filter.AllScopes {
			liveGrant = "((live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY(" + repoArg + "::text[])) OR live_scope.scope_id = ANY(" + scopeArg + "::text[]))"
			if !stampedGroupBranch {
				conditions = append(conditions, liveGrant)
			}
		}
	} else {
		conditions = append(conditions,
			"fact.is_tombstone = FALSE",
			"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'")
	}
	// Conditions from here on are caller filters over owner columns only.
	callerFilterStart := len(conditions)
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
	needOrigin := filter.ManagementOrigin != "" || filter.GroupBy == "management_origin"
	conditions = appendExtendedCloudResourceFilterConditions(conditions, CloudResourceListPageFilter{
		ServiceKind: filter.ServiceKind, State: filter.State,
		OwningRepoID: filter.OwningRepoID, ExtraOwningRepoUIDs: filter.ExtraOwningRepoUIDs, Query: filter.Query,
		AllScopes: filter.AllScopes, AllowedRepositoryIDs: filter.AllowedRepositoryIDs, AllowedScopeIDs: filter.AllowedScopeIDs,
	}, matches, bind)

	var ctes []string
	if !stamped || needOrigin {
		// The legacy liveness leg and the kind-filtered origin branches ride
		// active_generations; a stamped query without an origin branch needs
		// no CTE beyond grouped and never touches fact_records.
		ctes = append(ctes, cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg))
	}
	if stampedGroupBranch {
		// Set-based leg reductions: per-owner lateral probes over the same
		// legs measured ~480ms at 33k live owners in the scale proof.
		originExpr := cloudResourceEffectiveOriginSQL("owner.uid_origin", "owner.raw_origin", "owner.state_key IS NOT NULL", "'unknown'")
		callerFilters := slices.Clone(conditions[callerFilterStart:])
		conditions = conditions[:callerFilterStart]
		if filter.ManagementOrigin != "" {
			conditions = append(conditions, "COALESCE(("+originExpr+") = "+bind(filter.ManagementOrigin)+", FALSE)")
		}
		ctes = append(ctes, buildStampedGroupOriginCTEs(filter.AllScopes, repoArg, scopeArg)...)
		ctes = append(ctes, buildStampedGroupSummaryCTEs(cloudResourceSummaryGroupExpr(filter.GroupBy, originExpr), callerFilters, conditions, liveGrant)...)
		limit := bind(filter.Limit)
		return cloudResourceSummarySelect(ctes, limit), args
	}
	fromClause := "FROM graph_node_owner AS owner"
	joins := `JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
  JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id`
	if stamped {
		joins = cloudResourceStampedLivenessJoins
	}
	effectiveOriginExpr := ""
	if needOrigin && (filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared") {
		originArg := bind(filter.ManagementOrigin)
		ctes = append(ctes, buildManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg, originStamped)...)
		fromClause = "FROM candidate_owners AS cand\n  JOIN graph_node_owner AS owner ON owner.uid = cand.uid"
		joins += "\n" + buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg, originStamped)
		effectiveOriginExpr = cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", "(st_arn.matched IS NOT NULL OR st_mc.matched IS NOT NULL)", "'unknown'")
		conditions = append(conditions, "("+effectiveOriginExpr+") = "+originArg)
	} else if needOrigin {
		stateFrom := `FROM active_generations AS ag
  JOIN fact_records AS st_fact ON st_fact.scope_id = ag.scope_id AND st_fact.generation_id = ag.generation_id
  WHERE st_fact.fact_kind = 'terraform_state_resource'`
		if !filter.AllScopes {
			stateFrom = `FROM ingestion_scopes AS scope
  JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id AND generation.status = 'active'
  JOIN fact_records AS st_fact ON st_fact.scope_id = scope.scope_id AND st_fact.generation_id = scope.active_generation_id
  WHERE st_fact.fact_kind = 'terraform_state_resource'
    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(` + repoArg + `::text[])) OR st_fact.scope_id = ANY(` + scopeArg + `::text[]) OR COALESCE(NULLIF(BTRIM(st_fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(st_fact.payload->>'repo_id'), ''), '') = ANY(` + repoArg + `::text[]))`
		}
		ctes = append(ctes,
			`active_identity_facts AS MATERIALIZED (
  SELECT id_fact.payload->>'cloud_resource_uid' AS uid,
         `+cloudResourceIdentityRawIdentityExpr("id_fact.")+` AS raw_identity,
         NULLIF(btrim(id_fact.payload->>'management_origin'), '') AS management_origin,
         id_fact.observed_at,
         id_fact.fact_id
  FROM active_generations AS ag
  JOIN fact_records AS id_fact ON id_fact.scope_id = ag.scope_id AND id_fact.generation_id = ag.generation_id
  WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity'
    AND id_fact.is_tombstone = FALSE
    AND NULLIF(btrim(id_fact.payload->>'management_origin'), '') IS NOT NULL
)`,
			`active_identity_by_uid AS (
  SELECT DISTINCT ON (uid) uid, management_origin
  FROM active_identity_facts
  WHERE NULLIF(btrim(uid), '') IS NOT NULL
  ORDER BY uid, observed_at DESC, fact_id DESC
)`,
			`active_identity_by_raw AS (
  SELECT DISTINCT ON (raw_identity) raw_identity, management_origin
  FROM active_identity_facts
  WHERE raw_identity IS NOT NULL
  ORDER BY raw_identity, observed_at DESC, fact_id DESC
)`,
			`active_tfstate_identities AS (
  SELECT DISTINCT state_key
  FROM (
    SELECT `+cloudResourceTFStateScanKeyExpr("st_fact")+` AS state_key
    `+stateFrom+`
      AND st_fact.is_tombstone = FALSE
      AND COALESCE(NULLIF(btrim(st_fact.payload->>'mode'), ''), 'managed') = 'managed'
  ) AS tf_keys
  WHERE state_key IS NOT NULL
)`,
		)
		joins += `
  LEFT JOIN active_identity_by_uid AS id_uid ON id_uid.uid = owner.uid
  LEFT JOIN active_identity_by_raw AS id_raw ON id_raw.raw_identity = ` + cloudResourceOwnerRawIdentityExpr + `
  LEFT JOIN active_tfstate_identities AS st ON st.state_key = ` + cloudResourceOwnerRawIdentityExpr
		effectiveOriginExpr = cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", "st.state_key IS NOT NULL", "'unknown'")
		if filter.ManagementOrigin != "" {
			conditions = append(conditions, "("+effectiveOriginExpr+") = "+bind(filter.ManagementOrigin))
		}
	}

	groupExpr := cloudResourceSummaryGroupExpr(filter.GroupBy, effectiveOriginExpr)
	ctes = append(ctes, cloudResourceSummaryGroupedCTE(groupExpr, fromClause, joins, conditions))
	limit := bind(filter.Limit)
	return cloudResourceSummarySelect(ctes, limit), args
}

// cloudResourceSummarySelect ranks the grouped CTE and totals every group
// before the page limit.
func cloudResourceSummarySelect(ctes []string, limit string) string {
	return "WITH " + strings.Join(ctes, ",\n") + "\nSELECT group_key, group_count, SUM(group_count) OVER ()::bigint AS total_count FROM grouped ORDER BY group_count DESC, group_key ASC LIMIT " + limit
}

// buildStampedGroupSummaryCTEs counts the stamped origin groups with one pass
// over the owner ledger (#12517); the leg CTEs of buildStampedGroupOriginCTEs
// must precede it.
//
//   - callerFilters run inside the owner scan, so unmatched owners cost no leg
//     join. COALESCE(..., FALSE) rejects the same rows as the bare predicates.
//     The planner has no statistics for these expressions, so it gives a bare
//     equality the 0.005 default (215 of 42,911 estimated rows in the scale
//     proof) and the wrapped boolean 0.5 (21,455). Bare equalities shrank the
//     estimate until the leg joins became disk-spilling merges.
//   - The origin predicate in ownerConditions is wrapped the same way. Bare, it
//     gets 0.005 too, and owner_tally sorts under a GroupAggregate, which
//     spills. The origin expression always ends in 'unknown', never NULL, so
//     the wrapper changes no row.
//   - The inner OFFSET 0 fence evaluates the raw-identity CASE once per owner;
//     both raw-keyed leg joins read that value.
//   - The outer OFFSET 0 fence keeps ownerConditions (visibility and origin)
//     above the leg joins. Without it, the two verdict predicates written as
//     equalities (as the sibling stamped path writes them) drop the owner
//     estimate to 1 row and the leg joins become nested loops: 46.7s against
//     192ms at 44,000 owners.
//   - The keyed OFFSET 0 fence makes the group keys plain columns. Without it
//     the planner sees keys read from winning_row, which is distinct per owner,
//     and estimates one group per input row; at 60,000 owners the unfiltered
//     shapes then sorted and spilled. Behind the fence it estimates a tenth of
//     the input.
//   - owner_tally counts owners per (group_key, scope_id, generation_id), so
//     liveness and the caller grant are checked once per stamp. Both depend on
//     the stamp alone, so summing live tallies equals counting live owners.
func buildStampedGroupSummaryCTEs(groupExpr string, callerFilters, ownerConditions []string, liveGrant string) []string {
	scanFilter := ""
	if len(callerFilters) > 0 {
		scanFilter = "\n        AND COALESCE((" + strings.Join(callerFilters, "\n          AND ") + "), FALSE)"
	}
	liveFilter := ""
	if liveGrant != "" {
		liveFilter = "\n  WHERE " + liveGrant
	}
	return []string{
		`owner_tally AS MATERIALIZED (
  SELECT keyed.group_key, keyed.scope_id, keyed.generation_id, COUNT(*)::bigint AS owner_count
  FROM (
  SELECT ` + groupExpr + ` AS group_key,
         owner.winning_row->>'scope_id' AS scope_id,
         owner.winning_row->>'generation_id' AS generation_id
  FROM (
    SELECT owner.uid, owner.winning_row,
           id_uid.management_origin AS uid_origin,
           id_raw.management_origin AS raw_origin,
           st.state_key AS state_key
    FROM (
      SELECT owner.uid, owner.winning_row, ` + cloudResourceOwnerRawIdentityExpr + ` AS raw_identity
      FROM graph_node_owner AS owner
      WHERE ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + scanFilter + `
      OFFSET 0
    ) AS owner
    LEFT JOIN active_origin_by_uid AS id_uid ON id_uid.match_key = owner.uid
    LEFT JOIN active_origin_by_raw AS id_raw ON id_raw.match_key = owner.raw_identity
    LEFT JOIN active_origin_state AS st ON st.state_key = owner.raw_identity
    OFFSET 0
  ) AS owner
  WHERE ` + strings.Join(ownerConditions, "\n    AND ") + `
  OFFSET 0
  ) AS keyed
  GROUP BY 1, 2, 3
)`,
		`grouped AS (
  SELECT tally.group_key, SUM(tally.owner_count)::bigint AS group_count
  FROM owner_tally AS tally
  ` + cloudResourceStampedLivenessJoinsOn("tally.scope_id", "tally.generation_id") + liveFilter + `
  GROUP BY 1
)`,
	}
}

// buildStampedManagedOriginCandidateCTEs is the #12444 twin of the legacy
// candidate CTEs. Identity candidates come from the identity_uid and
// identity_raw legs (managed partial index), tfstate candidates from
// tfstate_scan with the precomputed config_repo_id grant arm. Candidates
// only seed the owner set; the laterals re-prove origin per owner.
func buildStampedManagedOriginCandidateCTEs(origin string, allScopes bool, originArg, repoArg, scopeArg string) []string {
	// Arms join the inputs table directly to owners (no intermediate
	// matches CTE): a MATERIALIZED matches CTE is estimated at ~4 rows
	// and collapses the raw-identity arm into a per-owner CTE rescan
	// (measured 302M join-filter rows in the scale proof).
	idFrom := `FROM cloud_resource_origin_inputs AS inp
  JOIN active_generations AS ag ON ag.scope_id = inp.scope_id AND ag.generation_id = inp.generation_id
  JOIN graph_node_owner AS owner ON `
	candArms := []string{
		`  SELECT owner.uid
  ` + idFrom + `owner.uid = inp.match_key
  WHERE inp.leg = 'identity_uid'
    AND inp.is_tombstone = FALSE
    AND inp.management_origin IN ('applied', 'declared')
    AND inp.management_origin = ` + originArg + `
    AND ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		`  SELECT owner.uid
  ` + idFrom + cloudResourceOwnerRawIdentityExpr + ` = inp.match_key
  WHERE inp.leg = 'identity_raw'
    AND inp.is_tombstone = FALSE
    AND inp.management_origin IN ('applied', 'declared')
    AND inp.management_origin = ` + originArg + `
    AND ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + `
    AND (` + cloudResourceOwnerRawIdentityExpr + `) IS NOT NULL`,
		`  SELECT owner.uid
  FROM graph_node_owner AS owner
  WHERE ` + migrations.CloudResourceOwnerSearchPartialWhereSQL("owner.") + `
    AND owner.winning_row->>'management_origin' IN ('applied', 'declared')
    AND owner.winning_row->>'management_origin' = ` + originArg,
	}
	ctes := []string{}
	if origin == "applied" {
		candStateFrom := `FROM active_generations AS ag_st
  JOIN cloud_resource_origin_inputs AS st_cand ON st_cand.scope_id = ag_st.scope_id AND st_cand.generation_id = ag_st.generation_id
  WHERE st_cand.leg = 'tfstate_scan'`
		if !allScopes {
			candStateFrom = `FROM ingestion_scopes AS sc_st
  JOIN scope_generations AS gen_st ON gen_st.scope_id = sc_st.scope_id AND gen_st.generation_id = sc_st.active_generation_id AND gen_st.status = 'active'
  JOIN cloud_resource_origin_inputs AS st_cand ON st_cand.scope_id = sc_st.scope_id AND st_cand.generation_id = sc_st.active_generation_id
  WHERE st_cand.leg = 'tfstate_scan'
    AND ((sc_st.scope_kind = 'repository' AND sc_st.source_key = ANY(` + repoArg + `::text[])) OR st_cand.scope_id = ANY(` + scopeArg + `::text[]) OR st_cand.config_repo_id = ANY(` + repoArg + `::text[]))`
		}
		ctes = append(ctes, `active_state_candidates AS (
  SELECT DISTINCT match_key AS state_key
  `+candStateFrom+`
    AND st_cand.is_tombstone = FALSE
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
