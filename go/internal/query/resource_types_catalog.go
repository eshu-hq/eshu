// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"sort"
	"strings"
	"time"

	cloudcatalog "github.com/eshu-hq/eshu/go/internal/query/cloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// mountCloudResourceRoutes registers the bounded cloud resource list routes
// on the infra handler. CloudResource nodes are the "cloud" infra category,
// so the routes live with the rest of the infra graph reads and reuse the
// same GraphQuery port. The list, summary, and resource-types routes share
// the platform_impact.cloud_resource_list capability and emit the explicit
// {data, truth, error} envelope.
func (h *InfraHandler) mountCloudResourceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/cloud/resources", h.listCloudResources)
	mux.HandleFunc("GET /api/v0/cloud/resources/summary", h.summarizeCloudResources)
	mux.HandleFunc("GET /api/v0/cloud/resource-types", h.listCloudResourceTypes)
}

// normalizeCatalogProviderFilter maps the endpoint provider filter onto the
// closed catalog provider set. Unknown providers match no catalog entry; an
// empty filter matches every catalog provider.
func normalizeCatalogProviderFilter(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "":
		return ""
	case "aws", "aws_cloud":
		return cloudcatalog.ProviderAWS
	case "cloudflare":
		return cloudcatalog.ProviderCloudflare
	default:
		return "\x00"
	}
}

// mergeCloudResourceTypeCatalog overlays the canonical catalog entries onto
// the observed triple-grouped counts. Entries already observed keep their
// grant-enforced count and are marked supported; catalog entries absent from
// the observed set become zero-count rows. The merge is scoped by the
// provider/service_kind filters (the catalog identity dimensions), never by
// account/region/origin: a missing triple is genuinely zero under those
// count-scoping filters. Catalog rows carry no tenant data, so they never
// widen a scoped grant.
func mergeCloudResourceTypeCatalog(
	observed []CloudResourceTypeGroup,
	providerFilter, serviceKindFilter string,
	includeCatalog bool,
) []cloudResourceTypeRow {
	rows := make([]cloudResourceTypeRow, 0, len(observed))
	seen := make(map[cloudResourceTypeKey]bool, len(observed))
	catalog := make(map[cloudResourceTypeKey]bool)
	for _, entry := range cloudcatalog.AllEntries() {
		catalog[cloudResourceTypeKey{Provider: entry.Provider, ServiceKind: entry.ServiceKind, ResourceType: entry.ResourceType}] = true
	}
	for _, group := range observed {
		row := cloudResourceTypeRow{
			Provider:     group.Provider,
			ServiceKind:  group.ServiceKind,
			ResourceType: group.ResourceType,
			Count:        group.Count,
		}
		row.Supported = catalog[rowKey(row)]
		rows = append(rows, row)
		seen[rowKey(row)] = true
	}
	if includeCatalog {
		wantProvider := normalizeCatalogProviderFilter(providerFilter)
		for _, entry := range cloudcatalog.AllEntries() {
			if wantProvider != "" && entry.Provider != wantProvider {
				continue
			}
			if serviceKindFilter != "" && entry.ServiceKind != serviceKindFilter {
				continue
			}
			key := cloudResourceTypeKey{Provider: entry.Provider, ServiceKind: entry.ServiceKind, ResourceType: entry.ResourceType}
			if seen[key] {
				continue
			}
			seen[key] = true
			rows = append(rows, cloudResourceTypeRow{
				Provider:     entry.Provider,
				ServiceKind:  entry.ServiceKind,
				ResourceType: entry.ResourceType,
				Supported:    true,
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Provider != rows[j].Provider {
			return rows[i].Provider < rows[j].Provider
		}
		if rows[i].ServiceKind != rows[j].ServiceKind {
			return rows[i].ServiceKind < rows[j].ServiceKind
		}
		return rows[i].ResourceType < rows[j].ResourceType
	})
	return rows
}

// cloudResourceTypeKey is the identity of a merged row: the catalog
// dimensions without the observed count, so zero-count catalog rows and
// observed rows key identically.
type cloudResourceTypeKey struct {
	Provider     string
	ServiceKind  string
	ResourceType string
}

func rowKey(row cloudResourceTypeRow) cloudResourceTypeKey {
	return cloudResourceTypeKey{Provider: row.Provider, ServiceKind: row.ServiceKind, ResourceType: row.ResourceType}
}

// catalogAppliesToSummaryGroupBy reports whether include_catalog merges
// zero-count catalog entries for a summary grouping. Only the catalog
// identity dimensions (resource_type, service_kind, provider) merge;
// account_id, region, and management_origin summaries stay observed-only.
func catalogAppliesToSummaryGroupBy(groupBy string) bool {
	return groupBy == "resource_type" || groupBy == "service_kind" || groupBy == "provider"
}

// mergeCatalogIntoSummaryGroups overlays catalog zero-count entries onto the
// FULL observed summary groups for the catalog identity dimensions, scoped
// by the provider/service_kind filters. Sorting matches the observed decode
// (count descending, key ascending) so zero-count rows sink deterministically
// behind observed buckets.
func mergeCatalogIntoSummaryGroups(
	observed []CloudResourceSummaryGroup,
	groupBy, providerFilter, serviceKindFilter, resourceTypeFilter string,
) []CloudResourceSummaryGroup {
	seen := make(map[string]bool, len(observed))
	for _, group := range observed {
		seen[group.Key] = true
	}
	wantProvider := normalizeCatalogProviderFilter(providerFilter)
	var zeroKeys []string
	switch groupBy {
	case "resource_type":
		for _, entry := range cloudcatalog.AllEntries() {
			if resourceTypeFilter != "" && entry.ResourceType != resourceTypeFilter {
				continue
			}
			if wantProvider != "" && entry.Provider != wantProvider {
				continue
			}
			if serviceKindFilter != "" && entry.ServiceKind != serviceKindFilter {
				continue
			}
			if !seen[entry.ResourceType] {
				seen[entry.ResourceType] = true
				zeroKeys = append(zeroKeys, entry.ResourceType)
			}
		}
	case "service_kind":
		for _, entry := range cloudcatalog.AllEntries() {
			if resourceTypeFilter != "" && entry.ResourceType != resourceTypeFilter {
				continue
			}
			if wantProvider != "" && entry.Provider != wantProvider {
				continue
			}
			if serviceKindFilter != "" && entry.ServiceKind != serviceKindFilter {
				continue
			}
			if !seen[entry.ServiceKind] {
				seen[entry.ServiceKind] = true
				zeroKeys = append(zeroKeys, entry.ServiceKind)
			}
		}
	case "provider":
		for _, entry := range cloudcatalog.AllEntries() {
			if resourceTypeFilter != "" && entry.ResourceType != resourceTypeFilter {
				continue
			}
			if wantProvider != "" && entry.Provider != wantProvider {
				continue
			}
			if serviceKindFilter != "" && entry.ServiceKind != serviceKindFilter {
				continue
			}
			if !seen[entry.Provider] {
				seen[entry.Provider] = true
				zeroKeys = append(zeroKeys, entry.Provider)
			}
		}
	default:
		return observed
	}
	merged := append([]CloudResourceSummaryGroup(nil), observed...)
	for _, key := range zeroKeys {
		merged = append(merged, CloudResourceSummaryGroup{Key: key})
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Count != merged[j].Count {
			return merged[i].Count > merged[j].Count
		}
		return merged[i].Key < merged[j].Key
	})
	return merged
}

// summarizeCloudResourcesWithCatalog serves the include_catalog summary
// path: it fetches the FULL observed group set first (internally capped,
// honoring truncation), merges catalog zero-count entries, then sorts and
// pages. The merge never happens after a store LIMIT.
func (h *InfraHandler) summarizeCloudResourcesWithCatalog(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	access querycontract.RepositoryAccessFilter,
	groupBy string,
	filter cloudResourceListFilter,
	limit int,
	offset int,
) {
	var observed []CloudResourceSummaryGroup
	var total int64
	var capped bool
	var reason string
	source := "postgres"
	if canUseNeo4jCloudResourceSummary(h.Neo4j, access, groupBy, filter) {
		source = "neo4j"
		cypher, params := buildCloudResourceNeo4jSummaryQuery(groupBy, filter)
		rows, err := h.Neo4j.Run(r.Context(), cypher, params)
		if err != nil {
			recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
			writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
			return
		}
		full := decodeCloudResourceNeo4jSummary(rows, cloudResourceTypeSummaryMaxGroups+1, 0)
		observed, total = full.Groups, full.Total
		capped = full.Truncated
		reason = cloudResourceSummaryNeo4jReason
	} else {
		summaryStore, ok := h.CloudResources.(CloudResourceSummaryStore)
		if !ok || h.CloudResources == nil {
			WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"cloud resource summary requires the cloud resource owner-ledger store",
				ErrorCodeBackendUnavailable, cloudResourceListCapability,
				h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
			)
			return
		}
		extraOwningRepoUIDs, graphTruncated, ok := h.resolveOwningRepoGraphUIDs(w, r, start, filter.OwningRepoID, access)
		if !ok {
			return
		}
		summary, err := summaryStore.SummarizeCloudResources(r.Context(), CloudResourceSummaryFilter{
			GroupBy:              groupBy,
			Provider:             filter.Provider,
			ResourceType:         filter.ResourceType,
			Region:               filter.Region,
			AccountID:            filter.AccountID,
			ServiceKind:          filter.ServiceKind,
			State:                filter.State,
			ManagementOrigin:     filter.ManagementOrigin,
			OwningRepoID:         filter.OwningRepoID,
			ExtraOwningRepoUIDs:  extraOwningRepoUIDs,
			Query:                filter.Query,
			Attributes:           filter.Attributes,
			AttributePrefix:      filter.AttributePrefix,
			Limit:                cloudResourceTypeSummaryMaxGroups + 1,
			Offset:               0,
			AllScopes:            !access.Scoped(),
			AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
			AllowedScopeIDs:      access.GrantedScopeIDs(),
		})
		if err != nil {
			recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
			writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
			return
		}
		observed, total = summary.Groups, summary.Total
		capped = summary.Truncated || graphTruncated
		reason = cloudResourceSummaryPostgresReason
	}
	if len(observed) > cloudResourceTypeSummaryMaxGroups {
		observed = observed[:cloudResourceTypeSummaryMaxGroups]
		capped = true
	}
	merged := mergeCatalogIntoSummaryGroups(observed, groupBy, filter.Provider, filter.ServiceKind, filter.ResourceType)
	paged := merged
	if offset < len(paged) {
		paged = paged[offset:]
	} else {
		paged = nil
	}
	pageTruncated := false
	if len(paged) > limit {
		paged = paged[:limit]
		pageTruncated = true
	}
	if paged == nil {
		paged = []CloudResourceSummaryGroup{}
	}
	truncated := pageTruncated || capped
	trace.SpanFromContext(r.Context()).SetAttributes(
		attribute.String("eshu.cloud_resource_summary.source", source),
		attribute.Bool("eshu.cloud_resource_summary.include_catalog", true),
	)
	summary := CloudResourceSummary{
		Total:          total,
		Groups:         paged,
		TotalGroups:    len(merged),
		HasTotalGroups: !capped,
		Truncated:      pageTruncated,
		ScanTruncated:  capped,
		IncludeCatalog: true,
	}
	recordCloudResourceList(r.Context(), start, len(observed), len(paged), truncated, "ok")
	writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, offset, summary, reason)
}

func cloudResourceProviderCollectorKinds(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "aws_cloud":
		return []string{"aws", "aws_cloud"}
	case "gcp", "gcp_cloud":
		return []string{"gcp", "gcp_cloud"}
	case "azure", "azure_cloud":
		return []string{"azure", "azure_cloud"}
	case "cloudflare":
		return []string{"cloudflare"}
	default:
		return []string{provider}
	}
}

func cloudResourceOwnerProviderCondition(provider string, bind func(any) string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "aws_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['aws', 'aws_cloud'])"
	case "gcp", "gcp_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['gcp', 'gcp_cloud'])"
	case "azure", "azure_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['azure', 'azure_cloud'])"
	case "cloudflare":
		return "owner.winning_row->>'collector_kind' = 'cloudflare'"
	default:
		return "owner.winning_row->>'collector_kind' = " + bind(provider)
	}
}
