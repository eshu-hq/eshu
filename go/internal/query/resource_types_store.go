// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// cloudResourceTypeSummaryMaxGroups bounds the full observed triple-group
// fetch behind GET /api/v0/cloud/resource-types. The handler merges catalog
// zero-count entries and pages AFTER this fetch, so the bound only ever
// truncates pathologically large observed group sets; truncation is surfaced
// honestly instead of silently dropping groups before the merge.
const cloudResourceTypeSummaryMaxGroups = 10000

// CloudResourceTypeSummaryFilter bounds the triple-grouped cloud resource
// type count query. Only the endpoint's allowlisted filters appear here:
// provider, service_kind, account_id (+project/subscription aliases resolved
// before construction), region, and management_origin.
type CloudResourceTypeSummaryFilter struct {
	Provider             string
	ServiceKind          string
	AccountID            string
	Region               string
	ManagementOrigin     string
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// CloudResourceTypeGroup is one observed (provider, service_kind,
// resource_type) count bucket.
type CloudResourceTypeGroup struct {
	Provider     string
	ServiceKind  string
	ResourceType string
	Count        int64
}

// CloudResourceTypeSummary holds the full observed triple-grouped counts and
// the shared total. Paging happens after the catalog merge, so no page
// fields live here; ScanTruncated reports an internal-cap stop.
type CloudResourceTypeSummary struct {
	Total         int64
	Groups        []CloudResourceTypeGroup
	ScanTruncated bool
}

// CloudResourceTypeSummaryStore executes the triple-grouped cloud resource
// type summary against the same tenant-grant-enforced owner ledger as
// SummarizeCloudResources. It is a separate optional interface (like
// CloudResourceListPageStore) so existing CloudResourceListStore fakes keep
// compiling.
type CloudResourceTypeSummaryStore interface {
	SummarizeCloudResourceTypes(context.Context, CloudResourceTypeSummaryFilter) (CloudResourceTypeSummary, error)
}

// SummarizeCloudResourceTypes returns every observed (provider,
// service_kind, resource_type) group for the caller's grant, up to the
// internal cap. The caller merges catalog zero-count entries and pages after
// this call, never before a store LIMIT.
func (s *PostgresCloudResourceListStore) SummarizeCloudResourceTypes(
	ctx context.Context,
	filter CloudResourceTypeSummaryFilter,
) (CloudResourceTypeSummary, error) {
	if s == nil || s.db == nil {
		return CloudResourceTypeSummary{}, fmt.Errorf("cloud resource list database is required")
	}
	stamped, originStamped, err := s.cloudResourceStampedPaths(ctx)
	if err != nil {
		return CloudResourceTypeSummary{}, err
	}
	query, args := buildCloudResourceTypeSummaryQuery(filter, stamped, originStamped)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return CloudResourceTypeSummary{}, fmt.Errorf("summarize cloud resource types: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var summary CloudResourceTypeSummary
	for rows.Next() {
		var group CloudResourceTypeGroup
		var total int64
		if err := rows.Scan(&group.Provider, &group.ServiceKind, &group.ResourceType, &group.Count, &total); err != nil {
			return CloudResourceTypeSummary{}, fmt.Errorf("scan cloud resource type summary: %w", err)
		}
		summary.Total = total
		summary.Groups = append(summary.Groups, group)
	}
	if err := rows.Err(); err != nil {
		return CloudResourceTypeSummary{}, fmt.Errorf("iterate cloud resource type summary: %w", err)
	}
	if len(summary.Groups) > cloudResourceTypeSummaryMaxGroups {
		summary.ScanTruncated = true
		summary.Groups = summary.Groups[:cloudResourceTypeSummaryMaxGroups]
	}
	return summary, nil
}

// cloudResourceTypeServiceKindGroupExpr buckets the owner service kind,
// matching the service_kind summary dimension.
const cloudResourceTypeServiceKindGroupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'service_kind'), ''), 'unknown')"

// cloudResourceTypeResourceTypeGroupExpr buckets the owner resource type.
const cloudResourceTypeResourceTypeGroupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'resource_type'), ''), 'unknown')"

// buildCloudResourceTypeSummaryQuery builds the triple-grouped observed type
// summary. Liveness and grant predicates mirror buildCloudResourceSummaryQuery
// exactly (legacy fact join vs stamped liveness; managed vs observed origin
// legs over reducer identity/tfstate inputs or cloud_resource_origin_inputs
// via the originStamped switch); only the GROUP BY and the uncapped select
// differ. There is intentionally no LIMIT/OFFSET: the handler merges catalog
// zero-count rows and pages after this fetch.
func buildCloudResourceTypeSummaryQuery(
	filter CloudResourceTypeSummaryFilter,
	stamped bool,
	originStamped bool,
) (string, []any) {
	args := make([]any, 0, 10)
	bind := func(value any) string { args = append(args, value); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}

	var ctes []string
	if !stamped || (!originStamped && (filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared")) {
		ctes = append(ctes, cloudResourceActiveGenerationsCTE(filter.AllScopes, repoArg, scopeArg))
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
			conditions = append(conditions,
				"((live_scope.scope_kind = 'repository' AND live_scope.source_key = ANY("+repoArg+"::text[])) OR live_scope.scope_id = ANY("+scopeArg+"::text[]))")
		}
	} else {
		conditions = append(conditions,
			"fact.is_tombstone = FALSE",
			"fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'")
	}
	if filter.Provider != "" {
		conditions = append(conditions, cloudResourceOwnerProviderCondition(filter.Provider, bind))
	}
	if filter.ServiceKind != "" {
		conditions = append(conditions, "owner.winning_row->>'service_kind' = "+bind(filter.ServiceKind))
	}
	if filter.Region != "" {
		conditions = append(conditions, "owner.winning_row->>'region' = "+bind(filter.Region))
	}
	if filter.AccountID != "" {
		conditions = append(conditions, "owner.winning_row->>'account_id' = "+bind(filter.AccountID))
	}

	fromClause := "FROM graph_node_owner AS owner"
	joins := `JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id' AND fact.domain_family = 'cloud_infra'
  JOIN active_generations AS ag ON ag.scope_id = fact.scope_id AND ag.generation_id = fact.generation_id`
	if stamped {
		joins = cloudResourceStampedLivenessJoins
	}
	if filter.ManagementOrigin != "" {
		originArg := bind(filter.ManagementOrigin)
		if filter.ManagementOrigin == "applied" || filter.ManagementOrigin == "declared" {
			ctes = append(ctes, buildManagedOriginCandidateCTEs(filter.ManagementOrigin, filter.AllScopes, originArg, repoArg, scopeArg, originStamped)...)
			fromClause = "FROM candidate_owners AS cand\n  JOIN graph_node_owner AS owner ON owner.uid = cand.uid"
			joins += "\n" + buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg, originStamped, false)
			effectiveOrigin := cloudResourceEffectiveOriginSQL("id_uid.management_origin", "id_raw.management_origin", "(st_arn.matched IS NOT NULL OR st_mc.matched IS NOT NULL)", "'unknown'")
			conditions = append(conditions, "("+effectiveOrigin+") = "+originArg)
		} else {
			if originStamped && filter.ManagementOrigin == "observed" {
				joins += "\n" + buildStampedIdentityLateralJoins(filter.AllScopes, repoArg, scopeArg, false, cloudResourceOwnerRawIdentityExpr)
			} else {
				joins += "\n" + buildCloudResourceOriginLateralJoins(filter.AllScopes, repoArg, scopeArg, originStamped, false)
			}
			conditions = append(conditions, observedListOriginConditions(originStamped, filter.AllScopes, repoArg, scopeArg, originArg)...)
		}
	}

	groupSelect := cloudResourceProviderGroupExpr + " AS provider, " +
		cloudResourceTypeServiceKindGroupExpr + " AS service_kind, " +
		cloudResourceTypeResourceTypeGroupExpr + " AS resource_type"
	limit := bind(cloudResourceTypeSummaryMaxGroups + 1)
	withClause := ""
	if len(ctes) > 0 {
		withClause = "WITH " + strings.Join(ctes, ",\n") + "\n"
	}
	q := withClause + "SELECT " + groupSelect +
		", COUNT(*)::bigint AS group_count, SUM(COUNT(*)) OVER ()::bigint AS total_count" +
		"\n" + fromClause + "\n" + joins +
		"\nWHERE " + strings.Join(conditions, "\n  AND ") +
		"\nGROUP BY 1, 2, 3\nORDER BY 1, 2, 3\nLIMIT " + limit
	return q, args
}
