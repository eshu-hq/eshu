// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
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
	return buildCloudResourceSummaryQuery(filter, matches, false)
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
	return buildCloudResourceSummaryQuery(filter, matches, true)
}

// cloudResourceStampedLivenessJoins proves an owner row's stamped generation
// is still its scope's active, status='active' generation. A blank or absent
// stamp matches nothing, so legacy rows fail closed until backfilled.
const cloudResourceStampedLivenessJoins = `JOIN ingestion_scopes AS live_scope ON live_scope.scope_id = owner.winning_row->>'scope_id' AND live_scope.active_generation_id = owner.winning_row->>'generation_id'
  JOIN scope_generations AS live_generation ON live_generation.scope_id = live_scope.scope_id AND live_generation.generation_id = live_scope.active_generation_id AND live_generation.status = 'active'`

func buildCloudResourceSummaryQuery(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches, stamped bool) (string, []any) {
	args := make([]any, 0, 12)
	bind := func(value any) string { args = append(args, value); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}
	conditions := []string{
		migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
	}
	if stamped {
		conditions = append(conditions,
			"owner.winning_row->>'source_is_tombstone' = 'false'",
			"owner.winning_row->>'source_payload_appsync_key' = 'false'")
		if !filter.AllScopes {
			conditions = append(conditions, "((live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY("+repoArg+"::text[])) OR live_scope.scope_id = ANY("+scopeArg+"::text[]))")
		}
	} else {
		conditions = append(conditions,
			"fact.is_tombstone = FALSE",
			"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'")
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
	fromClause := "FROM graph_node_owner AS owner"
	joins := `JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
  JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id`
	if stamped {
		joins = cloudResourceStampedLivenessJoins
	}
	effectiveOriginExpr := ""
	if needOrigin && (filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared") {
		originArg := bind(filter.ManagementOrigin)
		ctes = append(ctes, buildManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg)...)
		fromClause = "FROM candidate_owners AS cand\n  JOIN graph_node_owner AS owner ON owner.uid = cand.uid"
		joins += "\n" + buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg)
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
  SELECT NULLIF(btrim(id_fact.payload->>'cloud_resource_uid'), '') AS uid,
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
  WHERE uid IS NOT NULL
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
	return "WITH " + strings.Join(ctes, ",\n") + "\nSELECT group_key, group_count, SUM(group_count) OVER ()::bigint AS total_count FROM grouped ORDER BY group_count DESC, group_key ASC LIMIT " + limit, args
}
