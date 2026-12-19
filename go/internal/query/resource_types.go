// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const (
	cloudResourceTypeListDefaultLimit = 100
	cloudResourceTypeListMaxLimit     = 500
)

// cloudResourceTypeRow is one merged (provider, service_kind, resource_type)
// bucket: the observed active count plus whether the type is catalog-listed.
type cloudResourceTypeRow struct {
	Provider     string
	ServiceKind  string
	ResourceType string
	Count        int64
	Supported    bool
}

// cloudResourceTypeCursor is the keyset anchor for the merged catalog page,
// pairing the full triple key of the last returned row.
type cloudResourceTypeCursor struct {
	AfterProvider     string
	AfterServiceKind  string
	AfterResourceType string
}

// parseCloudResourceTypeListLimit parses the resource-types page size
// (default 100, max 500).
func parseCloudResourceTypeListLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	return parseBoundedCloudLimit(w, r, cloudResourceTypeListDefaultLimit, cloudResourceTypeListMaxLimit)
}

// parseIncludeCatalog parses the include_catalog boolean (default true for
// the resource-types endpoint; the summary endpoint passes its own default).
func parseIncludeCatalog(w http.ResponseWriter, r *http.Request, param string, defaultValue bool) (bool, bool) {
	raw := strings.TrimSpace(QueryParam(r, param))
	if raw == "" {
		return defaultValue, true
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		WriteError(w, http.StatusBadRequest, param+" must be a boolean (true or false)")
		return false, false
	}
	return val, true
}

// parseCloudResourceTypeCursor parses the triple keyset cursor; the three
// anchors must be provided together.
func parseCloudResourceTypeCursor(w http.ResponseWriter, r *http.Request) (cloudResourceTypeCursor, bool) {
	values := r.URL.Query()
	hasProvider := values.Has("after_provider")
	hasServiceKind := values.Has("after_service_kind")
	hasResourceType := values.Has("after_resource_type")
	if !hasProvider && !hasServiceKind && !hasResourceType {
		return cloudResourceTypeCursor{}, true
	}
	if !hasProvider || !hasServiceKind || !hasResourceType {
		WriteError(w, http.StatusBadRequest, "after_provider, after_service_kind and after_resource_type must be provided together")
		return cloudResourceTypeCursor{}, false
	}
	cursor := cloudResourceTypeCursor{
		AfterProvider:     strings.TrimSpace(QueryParam(r, "after_provider")),
		AfterServiceKind:  strings.TrimSpace(QueryParam(r, "after_service_kind")),
		AfterResourceType: strings.TrimSpace(QueryParam(r, "after_resource_type")),
	}
	if cursor.AfterProvider == "" || cursor.AfterServiceKind == "" || cursor.AfterResourceType == "" {
		WriteError(w, http.StatusBadRequest, "after_provider, after_service_kind and after_resource_type must not be empty")
		return cloudResourceTypeCursor{}, false
	}
	return cursor, true
}

// pageCloudResourceTypeRows applies the triple keyset cursor and page limit
// over the merged, canonically ordered rows.
func pageCloudResourceTypeRows(
	rows []cloudResourceTypeRow,
	cursor cloudResourceTypeCursor,
	limit int,
) (page []cloudResourceTypeRow, truncated bool) {
	start := 0
	if cursor.AfterProvider != "" {
		for i, row := range rows {
			if row.Provider > cursor.AfterProvider ||
				(row.Provider == cursor.AfterProvider && row.ServiceKind > cursor.AfterServiceKind) ||
				(row.Provider == cursor.AfterProvider && row.ServiceKind == cursor.AfterServiceKind && row.ResourceType > cursor.AfterResourceType) {
				start = i
				break
			}
			start = i + 1
		}
	}
	if start > len(rows) {
		start = len(rows)
	}
	rows = rows[start:]
	if len(rows) > limit {
		return rows[:limit], true
	}
	return rows, false
}

// listCloudResourceTypes serves the bounded, filterable, keyset-paged
// supported cloud resource-type catalog merged with live observed active
// counts.
//
// GET /api/v0/cloud/resource-types?provider=&service_kind=&account_id=&region=&management_origin=&include_catalog=&limit=
func (h *InfraHandler) listCloudResourceTypes(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudResourceList,
		"GET /api/v0/cloud/resource-types",
		cloudResourceListCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), cloudResourceListCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"cloud resource types require the authoritative graph",
			ErrorCodeUnsupportedCapability, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}
	limit, ok := parseCloudResourceTypeListLimit(w, r)
	if !ok {
		return
	}
	includeCatalog, ok := parseIncludeCatalog(w, r, "include_catalog", true)
	if !ok {
		return
	}
	cursor, ok := parseCloudResourceTypeCursor(w, r)
	if !ok {
		return
	}
	filter := cloudResourceTypeFilterFromRequest(r)
	if !validateCloudResourceTypeFilter(w, &filter) {
		return
	}
	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceTypeResponse(w, r, h.profile(), filter, includeCatalog, limit, nil, nil, false, false)
		return
	}

	var observed []CloudResourceTypeGroup
	var scanTruncated bool
	source := "postgres"
	if canUseNeo4jCloudResourceTypes(h.Neo4j, access, filter) {
		source = "neo4j"
		groups, truncated, err := h.fetchCloudResourceTypesFromNeo4j(r, filter)
		if err != nil {
			recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
			writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
			return
		}
		observed, scanTruncated = groups, truncated
	} else {
		typeStore, ok := h.CloudResources.(CloudResourceTypeSummaryStore)
		if !ok || h.CloudResources == nil {
			WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"cloud resource types require the cloud resource owner-ledger store",
				ErrorCodeBackendUnavailable, cloudResourceListCapability,
				h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
			)
			return
		}
		summary, err := typeStore.SummarizeCloudResourceTypes(r.Context(), CloudResourceTypeSummaryFilter{
			Provider:             filter.Provider,
			ServiceKind:          filter.ServiceKind,
			AccountID:            filter.AccountID,
			Region:               filter.Region,
			ManagementOrigin:     filter.ManagementOrigin,
			AllScopes:            !access.Scoped(),
			AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
			AllowedScopeIDs:      access.GrantedScopeIDs(),
		})
		if err != nil {
			recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
			writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
			return
		}
		observed, scanTruncated = summary.Groups, summary.ScanTruncated
	}

	span.SetAttributes(
		attribute.String("eshu.cloud_resource_summary.source", source),
		attribute.Bool("eshu.cloud_resource_summary.include_catalog", includeCatalog),
	)
	merged := mergeCloudResourceTypeCatalog(observed, filter.Provider, filter.ServiceKind, includeCatalog)
	page, pageTruncated := pageCloudResourceTypeRows(merged, cursor, limit)
	recordCloudResourceList(r.Context(), start, len(observed), len(page), pageTruncated || scanTruncated, "ok")
	writeCloudResourceTypeResponse(w, r, h.profile(), filter, includeCatalog, limit, merged, page, pageTruncated, scanTruncated)
}

// canUseNeo4jCloudResourceTypes mirrors canUseNeo4jCloudResourceSummary for
// the triple-grouped types read: unscoped callers without Postgres-only
// predicates aggregate directly from projected :CloudResource nodes.
func canUseNeo4jCloudResourceTypes(
	graph GraphQuery,
	access querycontract.RepositoryAccessFilter,
	filter cloudResourceListFilter,
) bool {
	return graph != nil &&
		!access.Scoped() &&
		filter.ManagementOrigin == ""
}

// fetchCloudResourceTypesFromNeo4j aggregates observed (provider,
// service_kind, resource_type) counts directly from projected
// :CloudResource nodes for unscoped callers.
func (h *InfraHandler) fetchCloudResourceTypesFromNeo4j(
	r *http.Request,
	filter cloudResourceListFilter,
) ([]CloudResourceTypeGroup, bool, error) {
	cypher, params := buildCloudResourceTypesNeo4jQuery(filter)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		return nil, false, err
	}
	groups := make([]CloudResourceTypeGroup, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, CloudResourceTypeGroup{
			Provider:     normalizeCloudResourceTypeDim(StringVal(row, "provider")),
			ServiceKind:  normalizeCloudResourceTypeDim(StringVal(row, "service_kind")),
			ResourceType: normalizeCloudResourceTypeDim(StringVal(row, "resource_type")),
			Count:        int64(IntVal(row, "count")),
		})
	}
	truncated := len(groups) > cloudResourceTypeSummaryMaxGroups
	if truncated {
		groups = groups[:cloudResourceTypeSummaryMaxGroups]
	}
	return groups, truncated, nil
}

func normalizeCloudResourceTypeDim(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "unknown"
	}
	return trimmed
}

// buildCloudResourceTypesNeo4jQuery groups observed CloudResource nodes by
// the normalized (provider, service_kind, resource_type) triple. Provider
// normalization matches cloudResourceProviderGroupExpr so Neo4j and Postgres
// paths emit identical group keys.
func buildCloudResourceTypesNeo4jQuery(filter cloudResourceListFilter) (string, map[string]any) {
	predicates := []string{
		"coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'",
	}
	params := map[string]any{}
	if filter.Provider != "" {
		predicates = append(predicates, "n.collector_kind IN $provider_collector_kinds")
		params["provider_collector_kinds"] = cloudResourceProviderCollectorKinds(filter.Provider)
	}
	if filter.ServiceKind != "" {
		predicates = append(predicates, "n.service_kind = $service_kind")
		params["service_kind"] = filter.ServiceKind
	}
	if filter.Region != "" {
		predicates = append(predicates, "n.region = $region")
		params["region"] = filter.Region
	}
	if filter.AccountID != "" {
		predicates = append(predicates, "n.account_id = $account_id")
		params["account_id"] = filter.AccountID
	}
	providerExpr := cloudResourceNeo4jSummaryGroupExpr("provider")
	serviceExpr := cloudResourceNeo4jSummaryGroupExpr("service_kind")
	typeExpr := cloudResourceNeo4jSummaryGroupExpr("resource_type")
	params["limit"] = cloudResourceTypeSummaryMaxGroups + 1
	cypher := "MATCH (n:CloudResource)\n" +
		"WHERE " + strings.Join(predicates, "\n  AND ") + "\n" +
		"WITH " + providerExpr + " AS provider, " + serviceExpr + " AS service_kind, " + typeExpr + " AS resource_type, count(n) AS count\n" +
		"RETURN provider, service_kind, resource_type, count\n" +
		"ORDER BY provider, service_kind, resource_type\nLIMIT $limit"
	return cypher, params
}

func writeCloudResourceTypeResponse(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	filter cloudResourceListFilter,
	includeCatalog bool,
	limit int,
	merged []cloudResourceTypeRow,
	page []cloudResourceTypeRow,
	pageTruncated bool,
	scanTruncated bool,
) {
	truncated := pageTruncated || scanTruncated
	if page == nil {
		page = []cloudResourceTypeRow{}
	}
	entries := make([]map[string]any, 0, len(page))
	for _, row := range page {
		entries = append(entries, map[string]any{
			"provider":      row.Provider,
			"service_kind":  row.ServiceKind,
			"resource_type": row.ResourceType,
			"count":         row.Count,
			"supported":     row.Supported,
		})
	}
	// Totals and rollups run over the full merged set so they stay stable
	// across keyset pages; only resource_types is the page slice.
	var total int64
	type providerServiceKindKey struct {
		Provider    string
		ServiceKind string
	}
	providerTotals := map[string]int64{}
	serviceKindTotals := map[providerServiceKindKey]int64{}
	for _, row := range merged {
		total += row.Count
		providerTotals[row.Provider] += row.Count
		serviceKindTotals[providerServiceKindKey{Provider: row.Provider, ServiceKind: row.ServiceKind}] += row.Count
	}
	groupedByProvider := make([]map[string]any, 0, len(providerTotals))
	for provider, count := range providerTotals {
		groupedByProvider = append(groupedByProvider, map[string]any{"provider": provider, "count": count})
	}
	sort.Slice(groupedByProvider, func(i, j int) bool {
		return groupedByProvider[i]["provider"].(string) < groupedByProvider[j]["provider"].(string)
	})
	groupedByServiceKind := make([]map[string]any, 0, len(serviceKindTotals))
	for key, count := range serviceKindTotals {
		groupedByServiceKind = append(groupedByServiceKind, map[string]any{
			"provider": key.Provider, "service_kind": key.ServiceKind, "count": count,
		})
	}
	sort.Slice(groupedByServiceKind, func(i, j int) bool {
		pi, si := groupedByServiceKind[i]["provider"].(string), groupedByServiceKind[i]["service_kind"].(string)
		pj, sj := groupedByServiceKind[j]["provider"].(string), groupedByServiceKind[j]["service_kind"].(string)
		if pi != pj {
			return pi < pj
		}
		return si < sj
	})
	hasCursor := querycontract.QueryParam(r, "after_provider") != "" ||
		querycontract.QueryParam(r, "after_service_kind") != "" ||
		querycontract.QueryParam(r, "after_resource_type") != ""
	var nextArgs map[string]any
	body := map[string]any{
		"resource_types":          entries,
		"grouped_by_provider":     groupedByProvider,
		"grouped_by_service_kind": groupedByServiceKind,
		"count":                   len(page),
		"limit":                   limit,
		"total":                   total,
		"total_types":             len(merged),
		"truncated":               truncated,
		"scope":                   cloudResourceTypeScope(filter, includeCatalog),
		"include_catalog":         includeCatalog,
	}
	if pageTruncated && len(page) > 0 {
		last := page[len(page)-1]
		body["next_cursor"] = map[string]string{
			"after_provider":      last.Provider,
			"after_service_kind":  last.ServiceKind,
			"after_resource_type": last.ResourceType,
		}
		nextArgs = map[string]any{
			"after_provider":      last.Provider,
			"after_service_kind":  last.ServiceKind,
			"after_resource_type": last.ResourceType,
		}
	}
	body["pagination"] = pagination.CursorLowerBoundScan(len(page), limit, hasCursor, pageTruncated, pageTruncated, nextArgs, "count_cloud_resources")

	WriteSuccess(w, r, http.StatusOK, body, BuildTruthEnvelope(
		profile,
		cloudResourceListCapability,
		TruthBasisAuthoritativeGraph,
		"authorized triple-grouped cloud resource type counts merged with the supported-type catalog, keyset-paged in provider, service_kind, resource_type order",
	))
}

func cloudResourceTypeScope(filter cloudResourceListFilter, includeCatalog bool) map[string]string {
	scope := map[string]string{}
	for _, kv := range [][2]string{
		{"provider", filter.Provider},
		{"service_kind", filter.ServiceKind},
		{"region", filter.Region},
		{"account_id", filter.AccountID},
		{"project_id", filter.ProjectID},
		{"subscription_id", filter.SubscriptionID},
		{"management_origin", filter.ManagementOrigin},
	} {
		if kv[1] != "" {
			scope[kv[0]] = kv[1]
		}
	}
	scope["include_catalog"] = fmt.Sprintf("%t", includeCatalog)
	return scope
}

// cloudResourceTypeFilterFromRequest parses only the allowlisted
// GET /api/v0/cloud/resource-types filters. Unused list filters (q,
// resource_type, state, owning_repo_id, attributes) are intentionally not
// parsed here so they can neither widen nor error this endpoint.
func cloudResourceTypeFilterFromRequest(r *http.Request) cloudResourceListFilter {
	return cloudResourceListFilter{
		Provider:         strings.TrimSpace(QueryParam(r, "provider")),
		Region:           strings.TrimSpace(QueryParam(r, "region")),
		AccountID:        strings.TrimSpace(QueryParam(r, "account_id")),
		ProjectID:        strings.TrimSpace(QueryParam(r, "project_id")),
		SubscriptionID:   strings.TrimSpace(QueryParam(r, "subscription_id")),
		ServiceKind:      strings.TrimSpace(QueryParam(r, "service_kind")),
		ManagementOrigin: strings.ToLower(strings.TrimSpace(QueryParam(r, "management_origin"))),
	}
}

// validateCloudResourceTypeFilter validates only the allowlisted
// resource-types fields (alias normalization plus management_origin).
func validateCloudResourceTypeFilter(w http.ResponseWriter, filter *cloudResourceListFilter) bool {
	if !normalizeCloudResourceAliasFilters(w, filter) {
		return false
	}
	if filter.ManagementOrigin != "" && !isValidCloudResourceManagementOrigin(filter.ManagementOrigin) {
		WriteError(w, http.StatusBadRequest, "management_origin must be one of: declared, applied, observed")
		return false
	}
	return true
}
