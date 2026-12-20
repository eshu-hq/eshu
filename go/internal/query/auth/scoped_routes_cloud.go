// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"strings"
)

// This file holds the scoped-token route predicates for the #5167 F-6 W6
// cloud/aws/kubernetes/observability/ecosystem/misc family: every route in
// this family now binds its reads to AllowedRepositoryIDs/AllowedScopeIDs
// (empty-grant short-circuit, redacted or withheld cross-tenant identifiers),
// so each is safe to move off the PendingRowFilteringRoutes ledger
// (auth_scoped_routes_pending_row_filtering.go) and onto this allowlist. Each
// predicate's doc comment cites the handler file that proves the binding.

// scopedCloudFamilyRoute reports whether the request targets one of this
// file's #5167 F-6 W6 cloud/aws/kubernetes/observability/ecosystem/misc
// family routes. Bundled into one predicate (rather than one `if` per route
// in scopedHTTPRouteSupportsTenantFilter, auth_scoped_routes.go) to keep that
// dispatcher under the repository's 500-line file cap.
func scopedCloudFamilyRoute(r *http.Request) bool {
	switch {
	case scopedCloudDNSRecordsRoute(r),
		scopedCloudInventoryRoute(r),
		scopedSSMHostInventoryRoute(r),
		scopedCloudResourceListRoute(r),
		scopedCloudResourceSummaryRoute(r),
		scopedCloudResourceTypesRoute(r),
		scopedCloudResourceRelationshipsRoute(r),
		scopedCloudRuntimeDriftFindingsRoute(r),
		scopedAWSRuntimeDriftFindingsRoute(r),
		scopedTerraformConfigStateDriftFindingsRoute(r),
		scopedTerraformCatalogRoute(r),
		scopedKubernetesCorrelationsRoute(r),
		scopedKubernetesLiveResourcesRoute(r),
		scopedKubernetesTopologyRoute(r),
		scopedObservabilityCoverageCorrelationsRoute(r),
		scopedObservabilityAssetsRoute(r),
		scopedEcosystemOverviewRoute(r),
		scopedEcosystemDependencyGraphRoute(r),
		scopedGraphSummaryPacketRoute(r),
		scopedRelationshipEvidenceRoute(r),
		scopedRelationshipEdgesRoute(r),
		scopedRepositoriesByLanguageRoute(r),
		scopedRepositoryLanguageInventoryRoute(r):
		return true
	default:
		return false
	}
}

// scopedCloudResourceListRoute reports whether the request targets the
// graph-backed cloud resource browse page. listCloudResources selects only
// owner-ledger identities whose active source fact is within the caller's
// repository/scope grant before LIMIT, and short-circuits an empty grant.
func scopedCloudResourceListRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/cloud/resources"
}

// scopedCloudResourceSummaryRoute reports whether the request targets the
// tenant-grant-enforced grouped cloud resource summary endpoint.
func scopedCloudResourceSummaryRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/cloud/resources/summary"
}

// scopedCloudResourceTypesRoute reports whether the request targets the
// tenant-grant-enforced supported cloud resource-type catalog endpoint.
// listCloudResourceTypes selects only owner-ledger identities whose active
// source fact is within the caller's repository/scope grant before the
// catalog merge and keyset page, and short-circuits an empty grant. Merged
// catalog zero-count rows carry no tenant data, so they never widen the grant.
func scopedCloudResourceTypesRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/cloud/resource-types"
}

// scopedCloudResourceRelationshipsRoute reports whether the request targets
// one cloud resource's 1-hop relationship traversal endpoint.
// listCloudResourceRelationships (resource_relationships.go) 404-masks missing
// or out-of-grant anchors, short-circuits empty grants with zero Neo4j calls,
// and binds neighbor edges/nodes to AllowedScopeIDs/AllowedRepositoryIDs.
func scopedCloudResourceRelationshipsRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	const (
		prefix = "/api/v0/cloud/resources/"
		suffix = "/relationships"
	)
	path := r.URL.EscapedPath()
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	return id != "" && !strings.Contains(id, "/")
}

// scopedCloudDNSRecordsRoute reports whether the request targets the
// materialized multi-cloud DNS records readback. listDNSRecords
// (query/cloud/dns/handler.go) propagates AllowedScopeIDs and
// AllowedRepositoryIDs into pgclouddns.Reader and returns an empty page with
// TruthBasisNoBackendRead and zero SQL queries for empty grants.
func scopedCloudDNSRecordsRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/cloud/dns-records"
}

// scopedCloudInventoryRoute reports whether the request targets the canonical
// multi-cloud resource inventory readback. cloudInventoryReadback.go binds
// fact_records.scope_id to AllowedRepositoryIDs/AllowedScopeIDs when scoped
// and returns an empty page without a query for an empty-grant scoped caller
// (listInventory, cloud_inventory_readback.go).
func scopedCloudInventoryRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/cloud/inventory"
}

// scopedSSMHostInventoryRoute reports whether the request targets the SSM
// host inventory readback. listHostInventory (ssm_host_inventory_handler.go)
// binds fact_records.scope_id and graph scope_id to
// AllowedRepositoryIDs/AllowedScopeIDs when scoped and returns an empty page
// without a query for an empty-grant scoped caller.
func scopedSSMHostInventoryRoute(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		(r.URL.Path == "/api/v0/cloud/ssm-host-inventory" || r.URL.Path == "/api/v0/cloud/ssm-host-inventory/summary")
}

// scopedCloudRuntimeDriftFindingsRoute reports whether the request targets
// the provider-neutral multi-cloud runtime drift readback. MultiCloudRuntimeDriftStore
// is shared with GET /api/v0/investigations/drift/packet (a different #5167
// workstream's route), so the fix is a caller-side precheck on the required
// filter.ScopeID rather than a store/filter change: listFindings
// (cloud_runtime_drift.go) never calls the store for an empty-grant or
// out-of-grant scoped caller, rendering the same zero-finding page a real
// empty result would.
func scopedCloudRuntimeDriftFindingsRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v0/cloud/runtime-drift/findings"
}

// scopedAWSRuntimeDriftFindingsRoute reports whether the request targets the
// AWS runtime drift readback. IaCManagementStore/IaCManagementFilter are
// shared with the iac/* and replatforming/* route families (other #5167
// workstreams), so the fix is a caller-side precheck: handleAWSRuntimeDriftFindings
// (aws_runtime_drift.go) requires a scoped caller to supply an exact
// granted scope_id (an account_id-only filter fans out via a LIKE-prefix scan
// this precheck cannot safely narrow) and never calls the store otherwise.
func scopedAWSRuntimeDriftFindingsRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v0/aws/runtime-drift/findings"
}

// scopedTerraformConfigStateDriftFindingsRoute reports whether the request
// targets the Terraform config-vs-state drift readback (issue #5442).
// handleFindings (terraform/drift/handler.go) requires a scoped caller
// to supply an exact granted scope_id -- this domain has no account-wide
// fallback to fan out over, unlike AWS's account_id-only filter -- and never
// calls the store for a scoped caller without that grant.
func scopedTerraformConfigStateDriftFindingsRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v0/terraform/config-state-drift/findings"
}

// scopedTerraformCatalogRoute reports whether the request targets the
// Terraform provider or module catalog read surfaces (#12225). Both handlers
// short-circuit empty grants with TruthBasisNoBackendRead and intersect all
// SQL reads and internal resolved_repo_id values with the caller's grant.
func scopedTerraformCatalogRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	return r.URL.Path == "/api/v0/terraform/providers" || r.URL.Path == "/api/v0/terraform/modules"
}

// scopedKubernetesCorrelationsRoute reports whether the request targets the
// reducer-owned Kubernetes correlation reads. listCorrelations
// (kubernetes/handler.go) binds fact.scope_id to AllowedRepositoryIDs/AllowedScopeIDs
// when scoped (kubernetes.PostgresCorrelationStore, kubernetes/correlations.go)
// and returns an empty page without a query for an empty-grant scoped caller.
func scopedKubernetesCorrelationsRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/kubernetes/correlations"
}

// scopedKubernetesLiveResourcesRoute reports whether the request targets the
// live Kubernetes object list or summary. listResources and
// summarizeResources (kubernetes/resources_handler.go) bind every
// kubernetes_live_objects_current read to scope_id in the caller's
// AllowedRepositoryIDs/AllowedScopeIDs, and answer an empty-grant scoped
// caller without a graph or Postgres read.
func scopedKubernetesLiveResourcesRoute(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		(r.URL.Path == "/api/v0/kubernetes/resources" || r.URL.Path == "/api/v0/kubernetes/resources/summary")
}

// scopedKubernetesTopologyRoute reports whether the request targets one live
// object's graph topology. getTopology (kubernetes/topology_handler.go) finds
// the anchor through a grant-bound live object lookup (404 when not visible),
// and drops every neighbor whose scope or repository is outside the grant.
// The object id is one escaped path segment.
func scopedKubernetesTopologyRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	const prefix = "/api/v0/kubernetes/topology/"
	path := r.URL.EscapedPath()
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	objectID := strings.TrimPrefix(path, prefix)
	return objectID != "" && !strings.Contains(objectID, "/")
}

// scopedObservabilityCoverageCorrelationsRoute reports whether the request
// targets the reducer-owned observability coverage correlation reads.
// coverage.Handler.listCorrelations (observability/coverage/handler.go) binds
// fact.scope_id to AllowedRepositoryIDs/AllowedScopeIDs when scoped
// (coverage.PostgresCorrelationStore, observability/coverage/correlations.go)
// and returns an empty page without a query for an empty-grant scoped caller.
func scopedObservabilityCoverageCorrelationsRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/observability/coverage/correlations"
}

// scopedObservabilityAssetsRoute reports whether the request targets one of the
// three fleet observability asset list endpoints (#12237). assets.Handler
// (observability/assets/handler.go) binds every observability_assets_current
// read and Neo4j graph binding to AllowedRepositoryIDs/AllowedScopeIDs and
// returns an empty page without backend reads for an empty-grant scoped caller.
func scopedObservabilityAssetsRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/api/v0/observability/dashboards",
		"/api/v0/observability/rules",
		"/api/v0/observability/signals":
		return true
	default:
		return false
	}
}

// scopedEcosystemOverviewRoute reports whether the request targets the
// ecosystem-wide graph entity counts. getEcosystemOverview
// (infra_ecosystem_overview.go) restricts every count to entities reachable
// from a granted Repository via DEFINES/INSTANCE_OF/RUNS_ON
// (runEcosystemOverviewCounts) and reports all-zero counts without a graph
// read for an empty-grant scoped caller.
func scopedEcosystemOverviewRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/ecosystem/overview"
}

// scopedEcosystemDependencyGraphRoute reports whether the request targets
// the ecosystem dependency graph. getEcosystemDependencyGraph
// (ecosystem_dependency_graph.go) binds the caller's grant on both
// repositories of every edge before LIMIT, runs its batch summary read only
// over the returned grant-bound ids, and returns an empty graph without a
// backend read for an empty-grant scoped caller.
func scopedEcosystemDependencyGraphRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/ecosystem/dependency-graph"
}

// scopedGraphSummaryPacketRoute reports whether the request targets the
// bounded graph summary packet. getGraphSummaryPacket
// (infra_graph_summary_packet.go): the repo-scoped branch requires the
// caller-supplied repo_id to be granted (not_found otherwise, no existence
// disclosure); the ecosystem-wide branch reuses runEcosystemOverviewCounts,
// the same grant-bound counts as scopedEcosystemOverviewRoute.
func scopedGraphSummaryPacketRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v0/ecosystem/graph-summary"
}

// scopedRelationshipEvidenceRoute matches GET /api/v0/evidence/relationships/{resolved_id}.
// getRelationshipEvidence (evidence.go) requires BOTH the resolved
// relationship's source and target repo_id to be attributable to a granted
// repository or ingestion scope (relationshipEvidenceRowWithinAccess),
// serving not_found otherwise so neither the edge's existence nor either
// endpoint's identity is disclosed to an out-of-grant caller.
func scopedRelationshipEvidenceRoute(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	const prefix = "/api/v0/evidence/relationships/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	resolvedID := strings.TrimPrefix(r.URL.Path, prefix)
	return resolvedID != "" && !strings.Contains(resolvedID, "/")
}

// scopedRelationshipEdgesRoute reports whether the request targets the
// whole-graph typed-edge slice. getRelationshipEdges (relationships_catalog.go)
// binds the source endpoint to a granted repository/ingestion scope for every
// verb, and additionally binds the target endpoint for every verb whose
// target carries tenant attribution (querycontract
// RelationshipVerbTargetAttributable), returning an empty page without a graph
// read for an empty-grant scoped caller.
func scopedRelationshipEdgesRoute(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v0/relationships/edges"
}

// scopedRepositoriesByLanguageRoute reports whether the request targets the
// by-language repository readback. listRepositoriesByLanguage
// (repository/language_inventory.go) binds content_files.repo_id to
// AllowedRepositoryIDs/AllowedScopeIDs when scoped (ContentReader,
// content_reader_language_inventory.go) and returns an empty page without a
// query for an empty-grant scoped caller.
func scopedRepositoriesByLanguageRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && (r.URL.Path == "/api/v0/repositories/by-language" || r.URL.Path == "/api/v0/repositories/by-language/count")
}

// scopedRepositoryLanguageInventoryRoute reports whether the request targets
// the aggregate language inventory. getRepositoryLanguageInventory
// (repository/language_inventory.go) binds content_files.repo_id to
// AllowedRepositoryIDs/AllowedScopeIDs when scoped (ContentReader,
// content_reader_language_inventory.go) and returns an empty page without a
// query for an empty-grant scoped caller.
func scopedRepositoryLanguageInventoryRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.Path == "/api/v0/repositories/language-inventory"
}
