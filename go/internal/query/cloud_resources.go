// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	cloudResourceListCapability    = "platform_impact.cloud_resource_list"
	cloudResourceListMaxLimit      = 200
	cloudResourceListDefaultLimit  = 50
	cloudResourceGraphOwnershipCap = 1000
)

// Fixed bodies of the three failure steps on GET /api/v0/cloud/resources
// (#7674): the owner-ledger page selection (PostgreSQL, through the guarded
// reader), the graph hydration read, and the parity check between the two.
// No error text reaches the body; each error goes on the handler span.
const (
	cloudResourcePageSelectionFailedMessage   = "cloud resource page selection failed"
	cloudResourceGraphHydrationFailedMessage  = "cloud resource graph hydration failed"
	cloudResourceGraphProjectionFailedMessage = "cloud resource graph projection is inconsistent"
	cloudResourceSummaryFailedMessage         = "cloud resource summary query failed"
)

// CloudResourceRow is one bounded cloud-provider resource projected from a
// CloudResource graph node and enriched with allowlisted per-type attributes
// and IaC ownership metadata from active Postgres facts. Empty optional fields
// are omitted from the wire payload.
type CloudResourceRow struct {
	ID                    string         `json:"id"`
	ResourceType          string         `json:"resource_type,omitempty"`
	Name                  string         `json:"name,omitempty"`
	Provider              string         `json:"provider,omitempty"`
	Region                string         `json:"region,omitempty"`
	AccountID             string         `json:"account_id,omitempty"`
	ARN                   string         `json:"arn,omitempty"`
	ServiceName           string         `json:"service_name,omitempty"`
	ServiceKind           string         `json:"service_kind,omitempty"`
	State                 string         `json:"state,omitempty"`
	ManagementOrigin      string         `json:"management_origin,omitempty"`
	OwningRepoID          string         `json:"owning_repo_id,omitempty"`
	TerraformStateAddress string         `json:"terraform_state_address,omitempty"`
	Attributes            map[string]any `json:"attributes,omitempty"`
}

// cloudResourceListFilter holds the optional, bounded filters for the cloud
// resource list and summary queries.
type cloudResourceListFilter struct {
	Provider         string
	ResourceType     string
	Region           string
	AccountID        string
	ProjectID        string
	SubscriptionID   string
	ServiceKind      string
	State            string
	ManagementOrigin string
	OwningRepoID     string
	Query            string
	Attributes       map[string]any
	AttributePrefix  map[string]string
}

// cloudResourceListCursor is the keyset anchor for the next page. It pairs the
// resource_type and id of the last returned row, matching the ORDER BY so the
// next page resumes deterministically without a deep SKIP scan.
type cloudResourceListCursor struct {
	AfterResourceType string
	AfterID           string
}

// mountCloudResourceRoutes registers the bounded cloud resource list route on
// the infra handler. CloudResource nodes are the "cloud" infra category, so the
// route lives with the rest of the infra graph reads and reuses the same
// GraphQuery port.
func (h *InfraHandler) mountCloudResourceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/cloud/resources", h.listCloudResources)
	mux.HandleFunc("GET /api/v0/cloud/resources/summary", h.summarizeCloudResources)
}

// listCloudResources serves a bounded, filterable, keyset-paged list of cloud
// provider resources from the authoritative graph.
//
// GET /api/v0/cloud/resources?provider=&resource_type=&region=&account_id=&limit=&after_resource_type=&after_id=
func (h *InfraHandler) listCloudResources(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudResourceList,
		"GET /api/v0/cloud/resources",
		cloudResourceListCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), cloudResourceListCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"cloud resource list requires the authoritative graph",
			ErrorCodeUnsupportedCapability, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}
	if h.Neo4j == nil || h.CloudResources == nil {
		WriteContractError(
			w, r, http.StatusServiceUnavailable,
			"cloud resource list requires the authoritative graph",
			ErrorCodeBackendUnavailable, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}

	limit, ok := parseCloudResourceListLimit(w, r)
	if !ok {
		return
	}
	filter := cloudResourceListFilterFromRequest(r)
	if !validateCloudResourceFilter(w, &filter) || !parseCloudResourceAttributeFilters(w, r, &filter) {
		return
	}
	cursor, ok := parseCloudResourceListCursor(w, r)
	if !ok {
		return
	}
	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() || (filter.OwningRepoID != "" && access.Scoped() && !access.AllowsRepositoryID(filter.OwningRepoID)) {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceListResponse(w, r, h.profile(), filter, limit, nil, false, false, nil)
		return
	}

	extraOwningRepoUIDs, graphTruncated, ok := h.resolveOwningRepoGraphUIDs(w, r, start, filter.OwningRepoID, access)
	if !ok {
		return
	}

	pageFilter := CloudResourceListPageFilter{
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
		AfterResourceType:    cursor.AfterResourceType,
		AfterID:              cursor.AfterID,
		Limit:                limit + 1,
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	}
	var (
		identities    []CloudResourceListIdentity
		scanTruncated bool
		err           error
	)
	pageStart := time.Now()
	if pageStore, ok := h.CloudResources.(CloudResourceListPageStore); ok {
		page, pageErr := pageStore.ListCloudResourceIdentityPage(r.Context(), pageFilter)
		identities, scanTruncated, err = page.Identities, page.ScanTruncated, pageErr
	} else {
		identities, err = h.CloudResources.ListCloudResourceIdentities(r.Context(), pageFilter)
	}
	span.SetAttributes(attribute.Float64(cloudResourceListPageSelectionSecondsAttr, time.Since(pageStart).Seconds()))
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourcePageSelectionFailedMessage)
		return
	}

	selectedRows := len(identities)
	observedMore := len(identities) > limit
	truncated := observedMore || scanTruncated || graphTruncated
	if observedMore {
		identities = identities[:limit]
	}
	if len(identities) == 0 {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "ok")
		writeCloudResourceListResponse(w, r, h.profile(), filter, limit, nil, truncated, false, nil)
		return
	}

	// Graph hydration and Postgres enrichment overlap (#12489); a graph
	// failure takes precedence and cancels the enrichment.
	hydration := h.hydrateCloudResourcePage(r.Context(), identities, access)
	recordCloudResourceHydrationStages(span, hydration)
	if hydration.graphErr != nil {
		// The "graph_error" outcome label is accurate regardless of the eventual
		// HTTP status (500 vs. the bounded-availability 503/504 below), so it
		// keeps recording before the guard runs.
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "graph_error")
		writeReadFailure(w, r, hydration.graphErr, cloudResourceListCapability, cloudResourceGraphHydrationFailedMessage)
		return
	}
	if hydration.enrichErr != nil {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "store_error")
		writeReadFailure(w, r, hydration.enrichErr, cloudResourceListCapability, cloudResourcePageSelectionFailedMessage)
		return
	}
	results, err := hydrateCloudResourcePageWithAccess(identities, hydration.rows, hydration.enrichment, access)
	if err != nil {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "parity_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, cloudResourceGraphProjectionFailedMessage)
		return
	}
	ownershipStart := time.Now()
	err = hydrateCloudResourceGraphOwnership(r.Context(), h.Neo4j, results, access)
	span.SetAttributes(attribute.Float64(cloudResourceListGraphOwnershipSecondsAttr, time.Since(ownershipStart).Seconds()))
	if err != nil {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceGraphHydrationFailedMessage)
		return
	}
	if filter.OwningRepoID != "" {
		matched := make([]CloudResourceRow, 0, len(results))
		for _, row := range results {
			if row.OwningRepoID == filter.OwningRepoID {
				matched = append(matched, row)
			}
		}
		results = matched
	}
	recordCloudResourceList(r.Context(), start, selectedRows, len(results), truncated, "ok")
	writeCloudResourceListResponse(w, r, h.profile(), filter, limit, results, truncated, observedMore, &identities[len(identities)-1])
}

// summarizeCloudResources serves grouped cloud resource counts. Unscoped
// requests that do not require IaC management_origin, owning_repo_id, or free-
// text query predicates aggregate directly against Neo4j :CloudResource nodes;
// scoped callers and Postgres-only predicates stay on the fail-closed
// graph_node_owner store.
func (h *InfraHandler) summarizeCloudResources(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryCloudResourceList,
		"GET /api/v0/cloud/resources/summary",
		cloudResourceListCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), cloudResourceListCapability) {
		WriteContractError(
			w, r, http.StatusNotImplemented,
			"cloud resource summary requires the authoritative graph",
			ErrorCodeUnsupportedCapability, cloudResourceListCapability,
			h.profile(), querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}
	groupBy, ok := parseCloudResourceSummaryGroupBy(w, r)
	if !ok {
		return
	}
	limit, ok := parseCloudResourceSummaryLimit(w, r)
	if !ok {
		return
	}
	offset, ok := parseCloudResourceSummaryOffset(w, r)
	if !ok {
		return
	}
	filter := cloudResourceListFilterFromRequest(r)
	if !validateCloudResourceFilter(w, &filter) || !parseCloudResourceAttributeFilters(w, r, &filter) {
		return
	}
	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() || (filter.OwningRepoID != "" && access.Scoped() && !access.AllowsRepositoryID(filter.OwningRepoID)) {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, offset, CloudResourceSummary{HasTotalGroups: true}, cloudResourceSummaryPostgresReason)
		return
	}

	if canUseNeo4jCloudResourceSummary(h.Neo4j, access, groupBy, filter) {
		span.SetAttributes(attribute.String("eshu.cloud_resource_summary.source", "neo4j"))
		h.summarizeCloudResourcesFromNeo4j(w, r, start, groupBy, filter, limit, offset)
		return
	}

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
	span.SetAttributes(attribute.String("eshu.cloud_resource_summary.source", "postgres"))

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
		Limit:                limit,
		Offset:               offset,
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	})
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
		return
	}
	if graphTruncated {
		summary.Truncated = true
		summary.HasTotalGroups = false
	}
	recordCloudResourceList(r.Context(), start, len(summary.Groups), len(summary.Groups), summary.Truncated, "ok")
	writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, offset, summary, cloudResourceSummaryPostgresReason)
}

func writeCloudResourceListResponse(
	w http.ResponseWriter, r *http.Request, profile QueryProfile, filter cloudResourceListFilter,
	limit int, results []CloudResourceRow, truncated, observedMore bool, lastIdentity *CloudResourceListIdentity,
) {
	if results == nil {
		results = []CloudResourceRow{}
	}
	hasCursor := querycontract.QueryParam(r, "after_resource_type") != "" || querycontract.QueryParam(r, "after_id") != ""
	var nextArgs map[string]any
	body := map[string]any{
		"resources": results,
		"count":     len(results),
		"limit":     limit,
		"truncated": truncated,
		"scope":     cloudResourceListScope(filter),
	}
	if truncated && lastIdentity != nil {
		body["next_cursor"] = map[string]string{"after_resource_type": lastIdentity.ResourceType, "after_id": lastIdentity.UID}
		nextArgs = map[string]any{"after_resource_type": lastIdentity.ResourceType, "after_id": lastIdentity.UID}
	}
	body["pagination"] = pagination.CursorLowerBoundScan(len(results), limit, hasCursor, truncated, observedMore, nextArgs, "count_cloud_resources")

	WriteSuccess(w, r, http.StatusOK, body, BuildTruthEnvelope(
		profile,
		cloudResourceListCapability,
		TruthBasisAuthoritativeGraph,
		"authorized and keyset-paged from the current graph owner ledger, then hydrated from the authoritative cloud resource graph",
	))
}

// buildCloudResourceHydrationQuery fetches only the page identities already
// selected, authorized, filtered, and ordered by Postgres.
func buildCloudResourceHydrationQuery(identities []CloudResourceListIdentity) (string, map[string]any) {
	uids := make([]string, 0, len(identities))
	for _, identity := range identities {
		uids = append(uids, identity.UID)
	}
	cypher := `
		MATCH (n:CloudResource)
		WHERE n.uid IN $uids
		RETURN n.uid AS uid,
		       n.id AS id,
		       n.resource_type AS resource_type,
		       n.name AS name,
		       n.collector_kind AS provider,
		       n.region AS region,
		       n.account_id AS account_id,
		       n.arn AS arn,
		       n.service_name AS service_name,
		       n.service_kind AS service_kind,
		       n.state AS state,
		       n.ami_id AS ami_id,
		       n.display_name AS display_name,
		       n.launch_template_id AS launch_template_id,
		       n.autoscaling_group_name AS autoscaling_group_name,
		       n.rds_engine AS rds_engine,
		       n.rds_multi_az AS rds_multi_az,
		       n.running_image_ref AS running_image_ref,
		       n.management_origin AS management_origin,
		       n.owning_repo_id AS owning_repo_id,
		       n.terraform_state_address AS terraform_state_address
	`
	return cypher, map[string]any{"uids": uids}
}

// queryWorkloadOwnedCloudResourceUIDs resolves CloudResource UIDs whose
// canonical WorkloadInstance USES owner is repoID, matching min(wi.repo_id) in
// hydrateCloudResourceGraphOwnership. It anchors on the indexed
// WorkloadInstance.repo_id property (workload_instance_repo_id), excludes any
// resource with a strictly smaller non-empty (and, when scoped, granted)
// WorkloadInstance repo_id via OPTIONAL MATCH ... WHERE other IS NULL, and
// bounds output to cap+1 so truncation is detected without a second count query.
func queryWorkloadOwnedCloudResourceUIDs(
	ctx context.Context, graph GraphQuery, repoID string, cap int, access querycontract.RepositoryAccessFilter,
) ([]string, bool, error) {
	if graph == nil || strings.TrimSpace(repoID) == "" {
		return nil, false, nil
	}
	if cap <= 0 {
		cap = cloudResourceGraphOwnershipCap
	}
	params := map[string]any{"repo_id": repoID, "limit": cap + 1}
	scopedPredicate := ""
	if access.Scoped() {
		allowedRepoIDs := access.GrantedRepositoryIDs()
		if len(allowedRepoIDs) == 0 {
			return nil, false, nil
		}
		scopedPredicate = " AND other.repo_id IN $allowed_repo_ids"
		params["allowed_repo_ids"] = allowedRepoIDs
	}
	cypher := `
		MATCH (wi:WorkloadInstance {repo_id: $repo_id})-[:USES]->(n:CloudResource)
		WHERE n.uid IS NOT NULL AND n.uid <> ''
		WITH DISTINCT n
		OPTIONAL MATCH (other:WorkloadInstance)-[:USES]->(n)
		WHERE other.repo_id IS NOT NULL AND other.repo_id <> '' AND other.repo_id < $repo_id` + scopedPredicate + `
		WITH DISTINCT n, other
		WHERE other IS NULL
		RETURN n.uid AS uid
		ORDER BY uid
		LIMIT $limit
	`
	rows, err := graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, false, err
	}
	seen := make(map[string]struct{}, len(rows))
	uids := make([]string, 0, len(rows))
	for _, row := range rows {
		uid := strings.TrimSpace(StringVal(row, "uid"))
		if uid == "" {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		uids = append(uids, uid)
	}
	truncated := len(rows) > cap || len(uids) > cap
	if len(uids) > cap {
		uids = uids[:cap]
	}
	return uids, truncated, nil
}

func (h *InfraHandler) resolveOwningRepoGraphUIDs(
	w http.ResponseWriter, r *http.Request, start time.Time, owningRepoID string, access querycontract.RepositoryAccessFilter,
) ([]string, bool, bool) {
	if owningRepoID == "" || h.Neo4j == nil {
		return nil, false, true
	}
	uids, truncated, err := queryWorkloadOwnedCloudResourceUIDs(
		r.Context(), h.Neo4j, owningRepoID, cloudResourceGraphOwnershipCap, access,
	)
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceGraphHydrationFailedMessage)
		return nil, false, false
	}
	return uids, truncated, true
}
