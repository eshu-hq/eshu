// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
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

const cloudResourceOwnerStateKeyExpr = `CASE
  WHEN NULLIF(btrim(owner.winning_row->>'arn'), '') IS NOT NULL THEN btrim(owner.winning_row->>'arn')
  WHEN lower(COALESCE(btrim(owner.winning_row->>'resource_id'), '')) LIKE '/subscriptions/%' THEN lower(btrim(owner.winning_row->>'resource_id'))
  ELSE NULLIF(btrim(owner.winning_row->>'resource_id'), '')
END`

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

func cloudResourceTFStateIdentityExpr(alias string) string {
	attr := alias + ".payload->'attributes'"
	raw := "COALESCE(NULLIF(btrim(" + attr + "->>'self_link'), ''), NULLIF(btrim(" + attr + "->>'id'), ''), '')"
	return `CASE
  WHEN btrim(COALESCE(` + attr + `->>'arn', '')) <> '' THEN btrim(` + attr + `->>'arn')
  WHEN lower(` + raw + `) LIKE '/subscriptions/%' THEN lower(` + raw + `)
  ELSE NULLIF(regexp_replace(
    regexp_replace(` + raw + `, '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'),
    '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'
  ), '')
END`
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

func buildCloudResourceSummaryQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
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
		"fact.is_tombstone = FALSE",
		"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
	}
	if filter.Provider != "" {
		conditions = append(conditions, "owner.winning_row->>'collector_kind' = "+bind(filter.Provider))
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

	ctes := []string{cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg)}
	joins := `JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'
  JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id`
	effectiveOriginExpr := ""
	if needOrigin {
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
			`active_identity_by_uid AS (
  SELECT DISTINCT ON (id_fact.payload->>'cloud_resource_uid')
         id_fact.payload->>'cloud_resource_uid' AS uid,
         NULLIF(btrim(id_fact.payload->>'management_origin'), '') AS management_origin
  FROM active_generations AS ag
  JOIN fact_records AS id_fact ON id_fact.scope_id = ag.scope_id AND id_fact.generation_id = ag.generation_id
  WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity'
    AND id_fact.is_tombstone = FALSE
    AND NULLIF(btrim(id_fact.payload->>'cloud_resource_uid'), '') IS NOT NULL
    AND NULLIF(btrim(id_fact.payload->>'management_origin'), '') IS NOT NULL
  ORDER BY id_fact.payload->>'cloud_resource_uid', id_fact.observed_at DESC, id_fact.fact_id DESC
)`,
			`active_identity_by_raw AS (
  SELECT DISTINCT ON (id_fact.payload->>'raw_identity')
         id_fact.payload->>'raw_identity' AS raw_identity,
         NULLIF(btrim(id_fact.payload->>'management_origin'), '') AS management_origin
  FROM active_generations AS ag
  JOIN fact_records AS id_fact ON id_fact.scope_id = ag.scope_id AND id_fact.generation_id = ag.generation_id
  WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity'
    AND id_fact.is_tombstone = FALSE
    AND btrim(COALESCE(id_fact.payload->>'raw_identity', '')) <> ''
    AND NULLIF(btrim(id_fact.payload->>'management_origin'), '') IS NOT NULL
  ORDER BY id_fact.payload->>'raw_identity', id_fact.observed_at DESC, id_fact.fact_id DESC
)`,
			`active_tfstate_identities AS (
  SELECT DISTINCT `+cloudResourceTFStateIdentityExpr("st_fact")+` AS state_key
  `+stateFrom+`
    AND st_fact.is_tombstone = FALSE
    AND COALESCE(NULLIF(btrim(st_fact.payload->>'mode'), ''), 'managed') = 'managed'
    AND (`+cloudResourceTFStateIdentityExpr("st_fact")+`) IS NOT NULL
)`,
		)
		joins += `
  LEFT JOIN active_identity_by_uid AS id_uid ON id_uid.uid = owner.uid
  LEFT JOIN active_identity_by_raw AS id_raw ON id_raw.raw_identity = ` + cloudResourceOwnerRawIdentityExpr + `
  LEFT JOIN active_tfstate_identities AS st ON st.state_key = ` + cloudResourceOwnerStateKeyExpr
		effectiveOriginExpr = cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", "st.state_key IS NOT NULL", "'unknown'")
		if filter.ManagementOrigin != "" {
			conditions = append(conditions, "("+effectiveOriginExpr+") = "+bind(filter.ManagementOrigin))
		}
	}

	groupExpr := cloudResourceSummaryGroupExpr(filter.GroupBy, effectiveOriginExpr)
	ctes = append(ctes, "grouped AS (\n  SELECT "+groupExpr+" AS group_key, COUNT(*)::bigint AS group_count\n  FROM graph_node_owner AS owner\n  "+joins+"\n  WHERE "+strings.Join(conditions, "\n    AND ")+"\n  GROUP BY 1\n)")
	limit := bind(filter.Limit)
	return "WITH " + strings.Join(ctes, ",\n") + "\nSELECT group_key, group_count, SUM(group_count) OVER ()::bigint AS total_count FROM grouped ORDER BY group_count DESC, group_key ASC LIMIT " + limit, args
}

type cloudResourceOwningRepoCandidate struct {
	uid          string
	resourceType string
	ownerOrigin  string
	groupKey     string
}

// summarizeCloudResourcesForOwningRepo computes grouped counts using the same
// canonical owner and management-origin precedence as listCloudResources
// (EnrichCloudResources + WorkloadInstance USES fallback via ExtraOwningRepoUIDs),
// so /summary and /resources agree whenever multiple ownership sources exist.
func (s *PostgresCloudResourceListStore) summarizeCloudResourcesForOwningRepo(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	fetchLimit int,
) (CloudResourceSummary, error) {
	if !filter.AllScopes && !slices.Contains(filter.AllowedRepositoryIDs, filter.OwningRepoID) {
		return CloudResourceSummary{}, nil
	}
	matches, err := s.loadCloudResourceRepoMatches(
		ctx, filter.OwningRepoID, filter.Provider, filter.ResourceType, filter.AccountID,
		filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
	)
	if err != nil {
		return CloudResourceSummary{}, err
	}
	extraUIDSet := make(map[string]struct{}, len(filter.ExtraOwningRepoUIDs))
	for _, uid := range filter.ExtraOwningRepoUIDs {
		if trimmed := strings.TrimSpace(uid); trimmed != "" {
			extraUIDSet[trimmed] = struct{}{}
		}
	}

	counts := make(map[string]int64)
	var total int64
	afterResourceType, afterID := "", ""
	exhausted := false

	for b := 0; b < cloudOriginMaxBatches; b++ {
		batch, err := s.queryCloudResourceOwningRepoSummaryBatch(
			ctx, filter, matches, afterResourceType, afterID, cloudOriginOverrideBatchSize,
		)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		if len(batch) == 0 {
			exhausted = true
			break
		}
		identities := make([]CloudResourceListIdentity, 0, len(batch))
		for _, item := range batch {
			identities = append(identities, CloudResourceListIdentity{
				UID:          item.uid,
				ResourceType: item.resourceType,
			})
		}
		enrichment, err := s.EnrichCloudResources(
			ctx, identities, filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
		)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		for _, item := range batch {
			enr := enrichment[item.uid]
			effectiveOwner := strings.TrimSpace(enr.OwningRepoID)
			if effectiveOwner == "" {
				if _, ok := extraUIDSet[item.uid]; ok {
					effectiveOwner = filter.OwningRepoID
				}
			}
			if effectiveOwner != filter.OwningRepoID {
				continue
			}
			effectiveOrigin := strings.TrimSpace(enr.ManagementOrigin)
			if effectiveOrigin == "" {
				effectiveOrigin = item.ownerOrigin
			}
			if filter.ManagementOrigin != "" && effectiveOrigin != filter.ManagementOrigin {
				continue
			}
			bucketKey := item.groupKey
			if filter.GroupBy == "management_origin" {
				bucketKey = effectiveOrigin
				if bucketKey == "" {
					bucketKey = "unknown"
				}
			}
			counts[bucketKey]++
			total++
		}
		if len(batch) < cloudOriginOverrideBatchSize {
			exhausted = true
			break
		}
		last := batch[len(batch)-1]
		afterResourceType = last.resourceType
		afterID = last.uid
	}

	groups := make([]CloudResourceSummaryGroup, 0, len(counts))
	for key, count := range counts {
		if count <= 0 {
			continue
		}
		groups = append(groups, CloudResourceSummaryGroup{Key: key, Count: count})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Key < groups[j].Key
	})
	truncated := len(groups) > fetchLimit || !exhausted
	if len(groups) > fetchLimit {
		groups = groups[:fetchLimit]
	}
	return CloudResourceSummary{Total: total, Groups: groups, Truncated: truncated}, nil
}

func buildCloudResourceOwningRepoSummaryBatchQuery(
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) (string, []any) {
	args := make([]any, 0, 14)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}
	conditions := []string{
		migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
		"fact.is_tombstone = FALSE",
		"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
	}
	if filter.Provider != "" {
		conditions = append(conditions, "owner.winning_row->>'collector_kind' = "+bind(filter.Provider))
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
	// Omit ManagementOrigin from the candidate scan SQL: active
	// reducer_cloud_resource_identity and terraform_state_resource facts can
	// override the ledger origin and are enforced after EnrichCloudResources.
	conditions = appendExtendedCloudResourceFilterConditions(conditions, CloudResourceListPageFilter{
		ServiceKind: filter.ServiceKind, State: filter.State, OwningRepoID: filter.OwningRepoID,
		ExtraOwningRepoUIDs: filter.ExtraOwningRepoUIDs, Query: filter.Query,
		AllScopes: filter.AllScopes, AllowedRepositoryIDs: filter.AllowedRepositoryIDs, AllowedScopeIDs: filter.AllowedScopeIDs,
	}, matches, bind)
	if afterID != "" {
		conditions = append(conditions,
			"(owner.winning_row->>'resource_type', owner.uid) > ("+bind(afterResourceType)+", "+bind(afterID)+")")
	}

	groupExpr := cloudResourceSummaryGroupExpr(filter.GroupBy, "")
	limitArg := bind(batchLimit)
	q := "WITH " + cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg) +
		"\nSELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type," +
		" COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), '') AS owner_origin," +
		" " + groupExpr + " AS group_key" +
		"\nFROM graph_node_owner AS owner" +
		"\nJOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'" +
		"\nJOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id" +
		"\nWHERE " + strings.Join(conditions, "\n  AND ") +
		"\nORDER BY owner.winning_row->>'resource_type', owner.uid\nLIMIT " + limitArg
	return q, args
}

func (s *PostgresCloudResourceListStore) queryCloudResourceOwningRepoSummaryBatch(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) ([]cloudResourceOwningRepoCandidate, error) {
	q, args := buildCloudResourceOwningRepoSummaryBatchQuery(
		filter, matches, afterResourceType, afterID, batchLimit,
	)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("scan cloud resource owning repo summary batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]cloudResourceOwningRepoCandidate, 0, min(batchLimit, 64))
	for rows.Next() {
		var item cloudResourceOwningRepoCandidate
		if err := rows.Scan(&item.uid, &item.resourceType, &item.ownerOrigin, &item.groupKey); err != nil {
			return nil, fmt.Errorf("scan cloud resource owning repo summary row: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
