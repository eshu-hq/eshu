// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	cloudResourceListCapability   = "platform_impact.cloud_resource_list"
	cloudResourceListMaxLimit     = 200
	cloudResourceListDefaultLimit = 50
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
	ServiceKind      string
	State            string
	ManagementOrigin string
	OwningRepoID     string
	Query            string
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
			w,
			r,
			http.StatusNotImplemented,
			"cloud resource list requires the authoritative graph",
			ErrorCodeUnsupportedCapability,
			cloudResourceListCapability,
			h.profile(),
			querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}
	if h.Neo4j == nil || h.CloudResources == nil {
		WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"cloud resource list requires the authoritative graph",
			ErrorCodeBackendUnavailable,
			cloudResourceListCapability,
			h.profile(),
			querycontract.RequiredProfile(cloudResourceListCapability),
		)
		return
	}

	limit, ok := parseCloudResourceListLimit(w, r)
	if !ok {
		return
	}
	filter := cloudResourceListFilterFromRequest(r)
	if !validateCloudResourceFilter(w, filter) {
		return
	}
	cursor, ok := parseCloudResourceListCursor(w, r)
	if !ok {
		return
	}
	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceListResponse(w, r, h.profile(), filter, limit, nil, false)
		return
	}

	identities, err := h.CloudResources.ListCloudResourceIdentities(r.Context(), CloudResourceListPageFilter{
		Provider:             filter.Provider,
		ResourceType:         filter.ResourceType,
		Region:               filter.Region,
		AccountID:            filter.AccountID,
		ServiceKind:          filter.ServiceKind,
		State:                filter.State,
		ManagementOrigin:     filter.ManagementOrigin,
		OwningRepoID:         filter.OwningRepoID,
		Query:                filter.Query,
		AfterResourceType:    cursor.AfterResourceType,
		AfterID:              cursor.AfterID,
		Limit:                limit + 1,
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	})
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourcePageSelectionFailedMessage)
		return
	}

	selectedRows := len(identities)
	truncated := len(identities) > limit
	if truncated {
		identities = identities[:limit]
	}
	if len(identities) == 0 {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "ok")
		writeCloudResourceListResponse(w, r, h.profile(), filter, limit, nil, truncated)
		return
	}

	cypher, params := buildCloudResourceHydrationQuery(identities)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		// The "graph_error" outcome label is accurate regardless of the eventual
		// HTTP status (500 vs. the bounded-availability 503/504 below), so it
		// keeps recording before the guard runs.
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceGraphHydrationFailedMessage)
		return
	}
	var enrichment map[string]CloudResourceEnrichment
	if enricher, ok := h.CloudResources.(CloudResourceEnrichmentStore); ok {
		enrichment, err = enricher.EnrichCloudResources(
			r.Context(),
			identities,
			!access.Scoped(),
			access.GrantedRepositoryIDs(),
			access.GrantedScopeIDs(),
		)
		if err != nil {
			recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "store_error")
			writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourcePageSelectionFailedMessage)
			return
		}
	}
	results, err := hydrateCloudResourcePage(identities, rows, enrichment)
	if err != nil {
		recordCloudResourceList(r.Context(), start, selectedRows, 0, truncated, "parity_error")
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, cloudResourceGraphProjectionFailedMessage)
		return
	}
	recordCloudResourceList(r.Context(), start, selectedRows, len(results), truncated, "ok")
	writeCloudResourceListResponse(w, r, h.profile(), filter, limit, results, truncated)
}

// summarizeCloudResources serves grouped cloud resource counts from the same
// tenant-grant-enforced Postgres owner ledger backing GET /api/v0/cloud/resources.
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
	groupBy, ok := parseCloudResourceSummaryGroupBy(w, r)
	if !ok {
		return
	}
	limit, ok := parseCloudResourceSummaryLimit(w, r)
	if !ok {
		return
	}
	filter := cloudResourceListFilterFromRequest(r)
	if !validateCloudResourceFilter(w, filter) {
		return
	}
	start := time.Now()
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "ok")
		writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, CloudResourceSummary{})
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
		Query:                filter.Query,
		Limit:                limit,
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	})
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "store_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
		return
	}
	recordCloudResourceList(r.Context(), start, len(summary.Groups), len(summary.Groups), summary.Truncated, "ok")
	writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, summary)
}

func writeCloudResourceSummaryResponse(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	groupBy string,
	filter cloudResourceListFilter,
	limit int,
	summary CloudResourceSummary,
) {
	groups := summary.Groups
	if groups == nil {
		groups = []CloudResourceSummaryGroup{}
	}
	body := map[string]any{
		"group_by":  groupBy,
		"total":     summary.Total,
		"groups":    groups,
		"count":     len(groups),
		"limit":     limit,
		"truncated": summary.Truncated,
		"scope":     cloudResourceListScope(filter),
	}
	WriteSuccess(w, r, http.StatusOK, body, BuildTruthEnvelope(
		profile,
		cloudResourceListCapability,
		TruthBasisAuthoritativeGraph,
		"authorized and grouped from the current graph owner ledger and active cloud resource facts",
	))
}

func writeCloudResourceListResponse(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	filter cloudResourceListFilter,
	limit int,
	results []CloudResourceRow,
	truncated bool,
) {
	if results == nil {
		results = []CloudResourceRow{}
	}
	body := map[string]any{
		"resources": results,
		"count":     len(results),
		"limit":     limit,
		"truncated": truncated,
		"scope":     cloudResourceListScope(filter),
	}
	if truncated && len(results) > 0 {
		last := results[len(results)-1]
		body["next_cursor"] = map[string]string{
			"after_resource_type": last.ResourceType,
			"after_id":            last.ID,
		}
	}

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
		       n.rds_engine AS rds_engine,
		       n.rds_multi_az AS rds_multi_az,
		       n.running_image_ref AS running_image_ref,
		       n.management_origin AS management_origin,
		       n.owning_repo_id AS owning_repo_id,
		       n.terraform_state_address AS terraform_state_address
	`
	return cypher, map[string]any{"uids": uids}
}

func hydrateCloudResourcePage(
	identities []CloudResourceListIdentity,
	rows []map[string]any,
	enrichment map[string]CloudResourceEnrichment,
) ([]CloudResourceRow, error) {
	want := make(map[string]CloudResourceListIdentity, len(identities))
	for _, identity := range identities {
		if identity.UID == "" || identity.ResourceType == "" {
			return nil, fmt.Errorf("invalid owner-ledger identity")
		}
		if _, duplicate := want[identity.UID]; duplicate {
			return nil, fmt.Errorf("duplicate owner-ledger identity")
		}
		want[identity.UID] = identity
	}
	byUID := make(map[string]CloudResourceRow, len(rows))
	for _, graphRow := range rows {
		uid := StringVal(graphRow, "uid")
		identity, expected := want[uid]
		if !expected {
			return nil, fmt.Errorf("unexpected graph identity")
		}
		if _, duplicate := byUID[uid]; duplicate {
			return nil, fmt.Errorf("duplicate graph identity")
		}
		row := cloudResourceRowFromGraph(graphRow, enrichment[uid])
		if row.ID != uid || row.ResourceType != identity.ResourceType {
			return nil, fmt.Errorf("graph identity differs from owner ledger")
		}
		byUID[uid] = row
	}
	results := make([]CloudResourceRow, 0, len(identities))
	for _, identity := range identities {
		row, ok := byUID[identity.UID]
		if !ok {
			return nil, fmt.Errorf("graph identity is missing")
		}
		results = append(results, row)
	}
	return results, nil
}

// cloudResourceRowFromGraph converts a graph result row into the wire shape.
// service_name carries a known collector placeholder ("row.service_name") for
// some nodes; that placeholder is dropped so the API never surfaces it.
//
// Rollout-window mask, not a permanent fixture: issue #5714/#5055 fixed the
// writer (go/internal/storage/cypher/cloud/resource/node_writer.go) so no
// FUTURE write can produce this literal, but a node written before that fix
// deployed only self-heals on its next materialization (see this repo's
// (#5714), "Data
// repair"). Removal trigger: safe to delete once every AWS/Azure scope has
// re-materialized at least once post-deploy (the normal case within one
// collector sync cycle) — at that point no node can still carry the literal,
// and this mask silently absorbing it would only hide a real regression
// instead of surfacing it. Do not remove opportunistically; confirm a full
// re-sync has actually happened first.
func cloudResourceRowFromGraph(row map[string]any, enrichment CloudResourceEnrichment) CloudResourceRow {
	serviceName := StringVal(row, "service_name")
	if serviceName == "row.service_name" {
		serviceName = ""
	}
	resourceType := StringVal(row, "resource_type")
	managementOrigin := enrichment.ManagementOrigin
	if managementOrigin == "" {
		managementOrigin = StringVal(row, "management_origin")
	}
	owningRepoID := enrichment.OwningRepoID
	if owningRepoID == "" {
		owningRepoID = StringVal(row, "owning_repo_id")
	}
	stateAddress := enrichment.TerraformStateAddress
	if stateAddress == "" {
		stateAddress = StringVal(row, "terraform_state_address")
	}
	return CloudResourceRow{
		ID:                    StringVal(row, "id"),
		ResourceType:          resourceType,
		Name:                  StringVal(row, "name"),
		Provider:              StringVal(row, "provider"),
		Region:                StringVal(row, "region"),
		AccountID:             StringVal(row, "account_id"),
		ARN:                   StringVal(row, "arn"),
		ServiceName:           serviceName,
		ServiceKind:           StringVal(row, "service_kind"),
		State:                 StringVal(row, "state"),
		ManagementOrigin:      managementOrigin,
		OwningRepoID:          owningRepoID,
		TerraformStateAddress: stateAddress,
		Attributes:            mergeGraphCloudResourceAttributes(resourceType, row, enrichment.Attributes),
	}
}
