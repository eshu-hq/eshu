// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
)

// The runtime stage follows the incident's catalog link to whichever
// repository the catalog correlation names, which need not be the incident's
// durable owning repository the handler authorized (#11848 review F1). Every
// runtime read therefore binds the caller's repository grant the way the
// sibling list handlers do (service catalog, CI/CD runs, container image
// identities, Kubernetes correlations), so a scoped caller sees only
// evidence its grant covers and an out-of-grant slot reports missing.
// Unscoped callers (shared, admin, local) read unchanged.

// catalogFilterWithAccess binds the grant on a service-catalog correlation
// read, matching service.serviceCatalogCorrelationFilterWithRepositoryAccess.
func catalogFilterWithAccess(
	filter querycontract.ServiceCatalogCorrelationFilter,
	access querycontract.RepositoryAccessFilter,
) querycontract.ServiceCatalogCorrelationFilter {
	if !access.Scoped() {
		return filter
	}
	filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
	filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
	return filter
}

// cicdFilterWithAccess binds the grant on a CI/CD run correlation read,
// matching cicd.runCorrelationFilterWithRepositoryAccess.
func cicdFilterWithAccess(
	filter querycontract.CICDRunCorrelationFilter,
	access querycontract.RepositoryAccessFilter,
) querycontract.CICDRunCorrelationFilter {
	if !access.Scoped() {
		return filter
	}
	filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
	filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
	return filter
}

// imageFilterWithAccess binds the grant on a container image identity read,
// matching the container image identities handler.
func imageFilterWithAccess(
	filter supplychain.ContainerImageIdentityFilter,
	access querycontract.RepositoryAccessFilter,
) supplychain.ContainerImageIdentityFilter {
	filter.AllowedSourceRepositoryIDs = access.RepositorySearchIDs()
	return filter
}

// cicdRowByImageRefAllowed applies the CI/CD grant predicate to a row read by
// image reference, whose SQL binds no grant: the row's repository must be a
// granted repository or its scope a granted scope.
func cicdRowByImageRefAllowed(
	row incidentContextFactRow,
	correlation incidentCICDRunCorrelation,
	access querycontract.RepositoryAccessFilter,
) bool {
	if !access.Scoped() {
		return true
	}
	return access.AllowsCanonicalRepositoryID(correlation.RepositoryID) ||
		access.AllowsDirectScopeID(row.ScopeID)
}

// kubernetesRowAllowed applies the Kubernetes correlation grant predicate
// (fact scope in the repository or scope grant, as the Kubernetes
// correlation store binds it) to a row whose SQL binds no grant.
func kubernetesRowAllowed(row incidentContextFactRow, access querycontract.RepositoryAccessFilter) bool {
	return !access.Scoped() || access.AllowsRepositoryID(row.ScopeID)
}
