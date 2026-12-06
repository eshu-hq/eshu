// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	cloudResourceSummaryDefaultLimit = 100
	cloudResourceSummaryMaxLimit     = 500
	cloudResourceSummaryDefaultGroup = "resource_type"
)

func isValidCloudResourceManagementOrigin(v string) bool {
	return v == "declared" || v == "applied" || v == "observed"
}

func isValidCloudResourceSummaryGroupBy(v string) bool {
	return v == "resource_type" || v == "account_id" || v == "region" || v == "management_origin"
}

// CloudResourceEnrichment holds bounded, allowlisted Postgres-derived metadata
// and IaC ownership fields for one CloudResource UID.
type CloudResourceEnrichment struct {
	ManagementOrigin      string
	OwningRepoID          string
	TerraformStateAddress string
	Attributes            map[string]any
}

// CloudResourceEnrichmentStore optionally hydrates allowlisted per-type
// attributes and IaC ownership metadata for an already-bounded page of UIDs.
type CloudResourceEnrichmentStore interface {
	EnrichCloudResources(
		ctx context.Context,
		identities []CloudResourceListIdentity,
		allScopes bool,
		allowedRepositoryIDs []string,
		allowedScopeIDs []string,
	) (map[string]CloudResourceEnrichment, error)
}

// CloudResourceSummaryFilter bounds the grouped cloud resource count query.
type CloudResourceSummaryFilter struct {
	GroupBy              string
	Provider             string
	ResourceType         string
	Region               string
	AccountID            string
	ServiceKind          string
	State                string
	ManagementOrigin     string
	OwningRepoID         string
	Query                string
	Limit                int
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// CloudResourceSummaryGroup is one grouped count bucket from /cloud/resources/summary.
type CloudResourceSummaryGroup struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// CloudResourceSummary holds the grouped counts and total for /cloud/resources/summary.
type CloudResourceSummary struct {
	Total     int64
	Groups    []CloudResourceSummaryGroup
	Truncated bool
}

// CloudResourceSummaryStore executes grouped cloud resource summaries against
// the same tenant-grant-enforced owner ledger as ListCloudResourceIdentities.
type CloudResourceSummaryStore interface {
	SummarizeCloudResources(context.Context, CloudResourceSummaryFilter) (CloudResourceSummary, error)
}

func parseCloudResourceListLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	return parseBoundedCloudLimit(w, r, cloudResourceListDefaultLimit, cloudResourceListMaxLimit)
}

func parseCloudResourceSummaryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	return parseBoundedCloudLimit(w, r, cloudResourceSummaryDefaultLimit, cloudResourceSummaryMaxLimit)
}

func parseBoundedCloudLimit(w http.ResponseWriter, r *http.Request, defaultLimit, maxLimit int) (int, bool) {
	raw := strings.TrimSpace(QueryParam(r, "limit"))
	if raw == "" {
		return defaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxLimit {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxLimit))
		return 0, false
	}
	return limit, true
}

func parseCloudResourceSummaryGroupBy(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(QueryParam(r, "group_by")))
	if raw == "" {
		return cloudResourceSummaryDefaultGroup, true
	}
	if !isValidCloudResourceSummaryGroupBy(raw) {
		WriteError(w, http.StatusBadRequest, "group_by must be one of: resource_type, account_id, region, management_origin")
		return "", false
	}
	return raw, true
}

func cloudResourceListFilterFromRequest(r *http.Request) cloudResourceListFilter {
	return cloudResourceListFilter{
		Provider:         strings.TrimSpace(QueryParam(r, "provider")),
		ResourceType:     strings.TrimSpace(QueryParam(r, "resource_type")),
		Region:           strings.TrimSpace(QueryParam(r, "region")),
		AccountID:        strings.TrimSpace(QueryParam(r, "account_id")),
		ServiceKind:      strings.TrimSpace(QueryParam(r, "service_kind")),
		State:            strings.TrimSpace(QueryParam(r, "state")),
		ManagementOrigin: strings.ToLower(strings.TrimSpace(QueryParam(r, "management_origin"))),
		OwningRepoID:     strings.TrimSpace(QueryParam(r, "owning_repo_id")),
		Query:            strings.TrimSpace(QueryParam(r, "q")),
	}
}

func validateCloudResourceFilter(w http.ResponseWriter, filter cloudResourceListFilter) bool {
	if filter.ManagementOrigin == "" {
		return true
	}
	if !isValidCloudResourceManagementOrigin(filter.ManagementOrigin) {
		WriteError(w, http.StatusBadRequest, "management_origin must be one of: declared, applied, observed")
		return false
	}
	return true
}

func parseCloudResourceListCursor(w http.ResponseWriter, r *http.Request) (cloudResourceListCursor, bool) {
	values := r.URL.Query()
	hasResourceType := values.Has("after_resource_type")
	hasID := values.Has("after_id")
	if hasResourceType != hasID {
		WriteError(w, http.StatusBadRequest, "after_resource_type and after_id must be provided together")
		return cloudResourceListCursor{}, false
	}
	if !hasResourceType {
		return cloudResourceListCursor{}, true
	}
	afterResourceType := strings.TrimSpace(QueryParam(r, "after_resource_type"))
	afterID := strings.TrimSpace(QueryParam(r, "after_id"))
	if afterID == "" {
		WriteError(w, http.StatusBadRequest, "after_id must not be empty")
		return cloudResourceListCursor{}, false
	}
	return cloudResourceListCursor{AfterResourceType: afterResourceType, AfterID: afterID}, true
}

func cloudResourceListScope(filter cloudResourceListFilter) map[string]string {
	out := map[string]string{}
	for _, kv := range [][2]string{
		{"provider", filter.Provider},
		{"resource_type", filter.ResourceType},
		{"region", filter.Region},
		{"account_id", filter.AccountID},
		{"service_kind", filter.ServiceKind},
		{"state", filter.State},
		{"management_origin", filter.ManagementOrigin},
		{"owning_repo_id", filter.OwningRepoID},
		{"q", filter.Query},
	} {
		if kv[1] != "" {
			out[kv[0]] = kv[1]
		}
	}
	return out
}

func hasExtendedCloudResourceFilters(filter CloudResourceListPageFilter) bool {
	return filter.ServiceKind != "" || filter.State != "" ||
		filter.ManagementOrigin != "" || filter.OwningRepoID != "" || filter.Query != ""
}

type cloudResourceFactMatches struct {
	originUIDs     []string
	repoUIDs       []string
	repoARNs       []string
	overrideUIDs   []string
	overrideOrigin []string
}

func cloudResourceActiveFactJoinAs(alias string) string {
	return "FROM fact_records AS " + alias +
		" JOIN ingestion_scopes AS scope ON scope.scope_id = " + alias + ".scope_id" +
		" JOIN scope_generations AS generation ON generation.generation_id = " + alias + ".generation_id"
}

func cloudResourceActiveFactWhereAs(alias string) string {
	return "AND scope.active_generation_id = " + alias + ".generation_id" +
		" AND generation.scope_id = scope.scope_id AND generation.status = 'active'" +
		" AND " + alias + ".is_tombstone = FALSE"
}

func cloudResourceActiveFactAuth(allScopes bool, allowedRepositoryIDs, allowedScopeIDs []string, bind func(any) string) string {
	if allScopes {
		return ""
	}
	repositories := bind(allowedRepositoryIDs)
	scopes := bind(allowedScopeIDs)
	return "\n          AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repositories + "::text[]))" +
		" OR fact.scope_id = ANY(" + scopes + "::text[]))"
}

func (s *PostgresCloudResourceListStore) loadCloudResourceFactMatches(
	ctx context.Context,
	managementOrigin string,
	owningRepoID string,
	needOriginOverrides bool,
	allScopes bool,
	allowedRepositoryIDs []string,
	allowedScopeIDs []string,
) (cloudResourceFactMatches, error) {
	var matches cloudResourceFactMatches
	if managementOrigin != "" {
		q, args := buildCloudResourceOriginMatchesQuery(managementOrigin, allScopes, allowedRepositoryIDs, allowedScopeIDs)
		uids, _, err := s.queryCloudResourceFactPairs(ctx, q, args)
		if err != nil {
			return cloudResourceFactMatches{}, fmt.Errorf("select cloud resources by management origin: %w", err)
		}
		matches.originUIDs = uids
	}
	if owningRepoID != "" {
		q, args := buildCloudResourceRepoMatchesQuery(owningRepoID, allScopes, allowedRepositoryIDs, allowedScopeIDs)
		uids, arns, err := s.queryCloudResourceFactPairs(ctx, q, args)
		if err != nil {
			return cloudResourceFactMatches{}, fmt.Errorf("select cloud resources by owning repo: %w", err)
		}
		matches.repoUIDs, matches.repoARNs = uids, arns
	}
	if needOriginOverrides {
		q, args := buildCloudResourceOriginOverridesQuery(allScopes, allowedRepositoryIDs, allowedScopeIDs)
		uids, origins, err := s.queryCloudResourceFactPairs(ctx, q, args)
		if err != nil {
			return cloudResourceFactMatches{}, fmt.Errorf("select cloud resource management origin overrides: %w", err)
		}
		matches.overrideUIDs, matches.overrideOrigin = uids, origins
	}
	return matches, nil
}

func (s *PostgresCloudResourceListStore) queryCloudResourceFactPairs(ctx context.Context, query string, args []any) ([]string, []string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var first, second []string
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, nil, err
		}
		if a != "" {
			first = append(first, a)
		}
		if b != "" {
			second = append(second, b)
		}
	}
	return first, second, rows.Err()
}

func buildCloudResourceOriginMatchesQuery(origin string, allScopes bool, allowedRepoIDs, allowedScopeIDs []string) (string, []any) {
	args := make([]any, 0, 3)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	originArg := bind(origin)
	auth := cloudResourceActiveFactAuth(allScopes, allowedRepoIDs, allowedScopeIDs, bind)
	return "SELECT DISTINCT fact.payload->>'cloud_resource_uid', '' " + cloudResourceActiveFactJoinAs("fact") +
		" WHERE fact.fact_kind = 'reducer_cloud_resource_identity' AND fact.payload->>'management_origin' = " + originArg +
		" AND NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), '') IS NOT NULL " + cloudResourceActiveFactWhereAs("fact") + auth, args
}

func buildCloudResourceRepoMatchesQuery(repoID string, allScopes bool, allowedRepoIDs, allowedScopeIDs []string) (string, []any) {
	args := make([]any, 0, 3)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	repoArg := bind(repoID)
	auth := cloudResourceActiveFactAuth(allScopes, allowedRepoIDs, allowedScopeIDs, bind)
	return "SELECT DISTINCT COALESCE(NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), ''), ''), COALESCE(NULLIF(BTRIM(fact.payload->>'arn'), ''), '') " +
		cloudResourceActiveFactJoinAs("fact") +
		" WHERE fact.fact_kind IN ('reducer_cloud_resource_identity', 'reducer_aws_cloud_runtime_drift_finding', 'reducer_multi_cloud_runtime_drift_finding')" +
		" AND (fact.payload->>'owning_repo_id' = " + repoArg + " OR fact.payload->>'config_repo_id' = " + repoArg + ") " +
		cloudResourceActiveFactWhereAs("fact") + auth, args
}

func buildCloudResourceOriginOverridesQuery(allScopes bool, allowedRepoIDs, allowedScopeIDs []string) (string, []any) {
	args := make([]any, 0, 2)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	auth := cloudResourceActiveFactAuth(allScopes, allowedRepoIDs, allowedScopeIDs, bind)
	return "SELECT DISTINCT ON (fact.payload->>'cloud_resource_uid') fact.payload->>'cloud_resource_uid', BTRIM(fact.payload->>'management_origin') " +
		cloudResourceActiveFactJoinAs("fact") +
		" WHERE fact.fact_kind = 'reducer_cloud_resource_identity'" +
		" AND NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), '') IS NOT NULL" +
		" AND NULLIF(BTRIM(fact.payload->>'management_origin'), '') IS NOT NULL " +
		cloudResourceActiveFactWhereAs("fact") + auth +
		" ORDER BY fact.payload->>'cloud_resource_uid', fact.observed_at DESC, fact.fact_id DESC", args
}

func appendExtendedCloudResourceFilterConditions(
	conditions []string,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
	bind func(any) string,
) []string {
	if filter.ServiceKind != "" {
		conditions = append(conditions, "owner.winning_row->>'service_kind' = "+bind(filter.ServiceKind))
	}
	if filter.State != "" {
		conditions = append(conditions, "owner.winning_row->>'state' = "+bind(filter.State))
	}
	if filter.Query != "" {
		q := bind(filter.Query)
		conditions = append(conditions, "(strpos(lower(COALESCE(owner.winning_row->>'name', '')), lower("+q+")) > 0"+
			" OR strpos(lower(owner.uid), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'arn', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'resource_type', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'service_name', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'service_kind', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'region', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'account_id', '')), lower("+q+")) > 0"+
			" OR strpos(lower(COALESCE(owner.winning_row->>'state', '')), lower("+q+")) > 0)")
	}
	if filter.ManagementOrigin != "" {
		clauses := []string{"owner.winning_row->>'management_origin' = " + bind(filter.ManagementOrigin)}
		if len(matches.originUIDs) > 0 {
			clauses = append(clauses, "owner.uid = ANY("+bind(matches.originUIDs)+"::text[])")
		}
		conditions = append(conditions, "("+strings.Join(clauses, " OR ")+")")
	}
	if filter.OwningRepoID != "" {
		clauses := []string{"owner.winning_row->>'owning_repo_id' = " + bind(filter.OwningRepoID)}
		if len(matches.repoUIDs) > 0 {
			clauses = append(clauses, "owner.uid = ANY("+bind(matches.repoUIDs)+"::text[])")
		}
		if len(matches.repoARNs) > 0 {
			clauses = append(clauses, "owner.winning_row->>'arn' = ANY("+bind(matches.repoARNs)+"::text[])")
		}
		conditions = append(conditions, "("+strings.Join(clauses, " OR ")+")")
	}
	return conditions
}

func buildCloudResourceSummaryQueryWithMatches(filter CloudResourceSummaryFilter, matches cloudResourceFactMatches) (string, []any) {
	args := make([]any, 0, 12)
	bind := func(value any) string { args = append(args, value); return fmt.Sprintf("$%d", len(args)) }
	authorization := cloudResourceActiveFactAuth(filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs, bind)
	conditions := []string{
		"owner.winning_row->>'resource_type' IS NOT NULL",
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
		"COALESCE((SELECT TRUE " + cloudResourceActiveFactJoinAs("fact") +
			" WHERE fact.fact_id = owner.winning_row->>'source_fact_id' " + cloudResourceActiveFactWhereAs("fact") + authorization +
			" AND fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key' LIMIT 1 ), FALSE)",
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
	conditions = appendExtendedCloudResourceFilterConditions(conditions, CloudResourceListPageFilter{
		ServiceKind: filter.ServiceKind, State: filter.State, ManagementOrigin: filter.ManagementOrigin,
		OwningRepoID: filter.OwningRepoID, Query: filter.Query,
	}, matches, bind)

	fromClause := "FROM graph_node_owner AS owner"
	var groupExpr string
	switch filter.GroupBy {
	case "account_id":
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'account_id'), ''), 'unknown')"
	case "region":
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'region'), ''), 'unknown')"
	case "management_origin":
		if len(matches.overrideUIDs) > 0 && len(matches.overrideUIDs) == len(matches.overrideOrigin) {
			fromClause += " LEFT JOIN unnest(" + bind(matches.overrideUIDs) + "::text[], " + bind(matches.overrideOrigin) + "::text[]) AS origin_override(uid, management_origin) ON origin_override.uid = owner.uid"
			groupExpr = "COALESCE(NULLIF(BTRIM(origin_override.management_origin), ''), NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown')"
		} else {
			groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown')"
		}
	default:
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'resource_type'), ''), 'unknown')"
	}
	limit := bind(filter.Limit)
	return "WITH grouped AS (SELECT " + groupExpr + " AS group_key, COUNT(*)::bigint AS group_count " + fromClause + " WHERE " +
		strings.Join(conditions, "\n  AND ") +
		" GROUP BY 1) SELECT group_key, group_count, SUM(group_count) OVER ()::bigint AS total_count FROM grouped ORDER BY group_count DESC, group_key ASC LIMIT " + limit, args
}

func buildCloudResourceEnrichmentQuery(uids []string, allScopes bool, allowedRepositoryIDs, allowedScopeIDs []string) (string, []any) {
	args := make([]any, 0, 3)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	uidSet := bind(uids)
	var repoArg, scopeArg string
	if !allScopes {
		repoArg = bind(allowedRepositoryIDs)
		scopeArg = bind(allowedScopeIDs)
	}
	authFor := func(alias string) string {
		if allScopes {
			return ""
		}
		return " AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[])) OR " + alias + ".scope_id = ANY(" + scopeArg + "::text[]))"
	}
	return `WITH target_owners AS (
  SELECT owner.uid, COALESCE(owner.winning_row->>'resource_type', '') AS resource_type, COALESCE(owner.winning_row->>'source_fact_id', '') AS source_fact_id,
         COALESCE(owner.winning_row->>'arn', '') AS arn, COALESCE(owner.winning_row->>'management_origin', '') AS owner_management_origin,
         COALESCE(owner.winning_row->>'owning_repo_id', '') AS owner_owning_repo_id, COALESCE(owner.winning_row->>'terraform_state_address', '') AS owner_state_address
  FROM graph_node_owner AS owner WHERE owner.uid = ANY(` + uidSet + `::text[])
)
SELECT target.uid, target.resource_type,
       COALESCE(NULLIF(BTRIM(identity_fact.payload->>'management_origin'), ''), NULLIF(BTRIM(target.owner_management_origin), ''), '') AS management_origin,
       COALESCE(NULLIF(BTRIM(identity_fact.payload->>'owning_repo_id'), ''), NULLIF(BTRIM(drift_fact.payload->>'owning_repo_id'), ''), NULLIF(BTRIM(drift_fact.payload->>'config_repo_id'), ''), NULLIF(BTRIM(target.owner_owning_repo_id), ''), '') AS owning_repo_id,
       COALESCE(NULLIF(BTRIM(identity_fact.payload->>'terraform_state_address'), ''), NULLIF(BTRIM(drift_fact.payload->>'matched_terraform_state_address'), ''), NULLIF(BTRIM(target.owner_state_address), ''), '') AS terraform_state_address,
       COALESCE(source_fact.payload->'attributes', identity_fact.payload->'attributes', '{}'::jsonb) AS attributes
FROM target_owners AS target
LEFT JOIN LATERAL (SELECT src_fact.payload ` + cloudResourceActiveFactJoinAs("src_fact") + ` WHERE src_fact.fact_kind IN ('aws_resource', 'ec2_instance_posture', 's3_bucket_posture', 'rds_instance_posture') AND src_fact.fact_id = target.source_fact_id ` + cloudResourceActiveFactWhereAs("src_fact") + authFor("src_fact") + ` LIMIT 1) AS source_fact ON TRUE
LEFT JOIN LATERAL (SELECT id_fact.payload ` + cloudResourceActiveFactJoinAs("id_fact") + ` WHERE id_fact.fact_kind = 'reducer_cloud_resource_identity' AND id_fact.payload->>'cloud_resource_uid' = target.uid ` + cloudResourceActiveFactWhereAs("id_fact") + authFor("id_fact") + ` ORDER BY id_fact.observed_at DESC, id_fact.fact_id DESC LIMIT 1) AS identity_fact ON TRUE
LEFT JOIN LATERAL (SELECT dr_fact.payload ` + cloudResourceActiveFactJoinAs("dr_fact") + ` WHERE dr_fact.fact_kind IN ('reducer_aws_cloud_runtime_drift_finding', 'reducer_multi_cloud_runtime_drift_finding') AND (dr_fact.payload->>'cloud_resource_uid' = target.uid OR (target.arn <> '' AND dr_fact.payload->>'arn' = target.arn)) ` + cloudResourceActiveFactWhereAs("dr_fact") + authFor("dr_fact") + ` ORDER BY dr_fact.observed_at DESC, dr_fact.fact_id DESC LIMIT 1) AS drift_fact ON TRUE`, args
}
