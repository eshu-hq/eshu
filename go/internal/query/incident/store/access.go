// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
)

// The handler authorizes an incident through its durable owning repository,
// but several stages then read evidence keyed by something else (#11848
// review F1-F3):
//
//   - The runtime stage follows the catalog link to whichever repository the
//     catalog correlation names. Every runtime read binds the caller's
//     repository grant the way the sibling list handlers do (service
//     catalog, CI/CD runs, container image identities, Kubernetes
//     correlations).
//   - The declared-routing read matches Terraform PagerDuty declarations by
//     service name in every repository; a scoped caller keeps only rows in a
//     granted repository.
//   - The applied-routing read matches Terraform state facts in every state
//     scope, and no grant names a state scope, so a scoped caller reads none
//     (#11848 review F6). Matching on the exact provider object id alone is
//     a possible later refinement; its staleness behavior is unproven.
//   - The observed-routing read matches PagerDuty service facts in every
//     account scope; a scoped caller keeps only facts from the incident
//     anchor's own PagerDuty scope, the scope the authorizer admitted and the
//     coverage-warning read already binds.
//   - The related-change read takes its service id from the caller's
//     service_id when set. The authorizer admitted the incident through its
//     own service's repository edge, so a scoped caller naming another
//     service reads no changes (#11848 round-4 P1-A).
//   - The review stage matches merged pull requests by commit SHA and work
//     items by issue key, then binds the grant in SQL before the limit
//     (#11871): a pull request authorizes through a live generation-fenced
//     repository fact whose slug names it, and a work item through a live
//     same-scope, same-generation external link on provider_work_item_id. A
//     scoped caller with no grant reads none of it, matching the work-item
//     route's rule that a fact with no linked repository stays invisible to
//     scoped tokens.
//
// A scoped caller with no grant reads nothing at all: ReadIncidentContext
// answers not found before the anchor read (the handler already answers 404
// for that caller), and every per-stage read also fails closed on its own so
// a caller that skips the handler gate cannot leak evidence.
//
// Out-of-grant slots report missing. Unscoped callers (shared, admin, local)
// read unchanged.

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
// image reference as defense in depth: the SQL already binds the grant before
// the limit, so this second check only sees granted rows. The row's repository
// must be a granted repository or its scope a granted scope.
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

// declaredRoutingRowAllowed keeps a Terraform PagerDuty declaration only
// when its repository is in the caller's grant.
func declaredRoutingRowAllowed(repoID string, access querycontract.RepositoryAccessFilter) bool {
	return !access.Scoped() || access.AllowsRepositoryID(repoID)
}

// changeServiceAllowed reports whether the related-change read may run for
// serviceID: always for an unscoped caller, never for a scoped caller with no
// grant, and otherwise only when serviceID is the incident's own service.
func changeServiceAllowed(
	serviceID string,
	incident model.IncidentContextIncident,
	access querycontract.RepositoryAccessFilter,
) bool {
	if !access.Scoped() {
		return true
	}
	return !access.Empty() && strings.TrimSpace(serviceID) == strings.TrimSpace(incident.Service.ID)
}

// observedRoutingRowAllowed keeps an observed PagerDuty service fact for a
// scoped caller only when it comes from the incident anchor's scope.
func observedRoutingRowAllowed(
	row incidentContextFactRow,
	incident model.IncidentContextIncident,
	access querycontract.RepositoryAccessFilter,
) bool {
	if !access.Scoped() {
		return true
	}
	scopeID := strings.TrimSpace(incident.ScopeID)
	return scopeID != "" && strings.TrimSpace(row.ScopeID) == scopeID
}

// kubernetesRowAllowed applies the Kubernetes correlation grant predicate
// (fact scope in the repository or scope grant, as the Kubernetes
// correlation store binds it) as defense in depth: the SQL already binds the
// grant before the limit, so this second check only sees granted rows.
func kubernetesRowAllowed(row incidentContextFactRow, access querycontract.RepositoryAccessFilter) bool {
	return !access.Scoped() || access.AllowsRepositoryID(row.ScopeID)
}

// anchorDecodeDropFailsScopedRead reports whether dropped anchor rows fail the
// read for this caller (#11853). The authorizer admits through the same typed-
// decode predicate the anchor selection applies, and the handler rechecks the
// selected anchor's scope after the read; this is the third leg: when any
// matched row failed decode and the scoped caller named no scope to
// disambiguate with, the sole survivor may come from a foreign scope, so the
// read answers not-found rather than risk serving foreign data. Unscoped
// callers are unaffected, a scoped caller who named a scope keeps the usual
// selection outcome, and a read with no drops is never affected. A scoped
// caller denied here recovers by naming the scope.
func anchorDecodeDropFailsScopedRead(
	access querycontract.RepositoryAccessFilter,
	scopeID string,
	matched int,
	wellFormed int,
) bool {
	if matched <= wellFormed || strings.TrimSpace(scopeID) != "" {
		return false
	}
	return access.Scoped() && !access.Empty()
}
