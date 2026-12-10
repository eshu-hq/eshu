// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"net/http"
	"strings"
)

// This file holds the scoped-token allowlist matchers for the entity, incident,
// workload, service, and investigation read surfaces. They are split out of
// auth_scoped_routes.go (which owns the auth/admin allowlist) to keep each file
// under the 500-line cap; the scoped-route matchers are already deliberately
// spread across sibling files in this package (see scopedContextRoute in
// auth_scoped_routes_status_semantic.go), so a reviewer audits the full
// allowlist across the auth_scoped_routes_*.go set, not a single file.

func scopedEntityContextRoute(path string) bool {
	const (
		prefix = "/api/v0/entities/"
		suffix = "/context"
	)
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	entityID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	return entityID != "" && !strings.Contains(entityID, "/")
}

// scopedIncidentContextRoute reports whether the request targets the
// single-incident context read GET /api/v0/incidents/{incident_id}/context. The
// handler authorizes the read against the reducer-owned durable
// incident→repository correlation edge (reducer_incident_repository_correlation,
// exact/derived outcomes only): an incident whose durable owning repository is
// outside the scoped grant, or that has no durable edge at all, is served as
// not-found with no existence disclosure. Adjacent incident sub-resources stay
// fail-closed for scoped tokens until each is separately proven tenant-filtered.
func scopedIncidentContextRoute(path string) bool {
	const (
		prefix = "/api/v0/incidents/"
		suffix = "/context"
	)
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	incidentID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	return incidentID != "" && !strings.Contains(incidentID, "/")
}

// scopedIncidentFleetRoute reports whether the request targets one of the four
// fleet incident and PagerDuty read-model endpoints (#12237). FleetHandler
// (incident/fleet_handler.go) binds every incidents_current and
// pagerduty_entities_current read to AllowedRepositoryIDs/AllowedScopeIDs and
// returns an empty page without querying Postgres for an empty-grant caller.
func scopedIncidentFleetRoute(path string) bool {
	switch path {
	case "/api/v0/incidents",
		"/api/v0/incidents/services",
		"/api/v0/incidents/escalation-policies",
		"/api/v0/incidents/oncall":
		return true
	default:
		return false
	}
}

func scopedWorkloadContextRoute(path string) bool {
	return scopedContextRoute(path, "/api/v0/workloads/")
}

func scopedServiceContextRoute(path string) bool {
	return scopedContextRoute(path, "/api/v0/services/")
}

// scopedServiceAPIEndpointsRoute matches the service API-surface endpoint
// list GET /api/v0/services/{service_name}/api-surface/endpoints (#10477).
// The handler resolves through the same grant-filtering workload selector as
// the service story (fetchServiceWorkloadContextWithSelector) and reads only
// the resolved repository's endpoints, so it qualifies for scoped-token
// tenant filtering exactly like the story route.
func scopedServiceAPIEndpointsRoute(path string) bool {
	const prefix = "/api/v0/services/"
	const suffix = "/api-surface/endpoints"
	selector, ok := strings.CutSuffix(strings.TrimPrefix(path, prefix), suffix)
	if !strings.HasPrefix(path, prefix) || !ok {
		return false
	}
	return selector != "" && !strings.Contains(selector, "/")
}

// scopedServiceDownstreamConsumersRoute matches the service downstream
// consumer list GET /api/v0/services/{service_name}/downstream-consumers
// (#10535). The handler resolves through the same grant-filtered workload
// selector as the service story (fetchServiceWorkloadContextWithSelector)
// and filters the merged consumer set before paging, so it qualifies for
// scoped-token tenant filtering exactly like the story route.
func scopedServiceDownstreamConsumersRoute(path string) bool {
	const prefix = "/api/v0/services/"
	const suffix = "/downstream-consumers"
	selector, ok := strings.CutSuffix(strings.TrimPrefix(path, prefix), suffix)
	if !strings.HasPrefix(path, prefix) || !ok {
		return false
	}
	return selector != "" && !strings.Contains(selector, "/")
}

func scopedServiceInvestigationRoute(path string) bool {
	const prefix = "/api/v0/investigations/services/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	selector := strings.TrimPrefix(path, prefix)
	return selector != "" && !strings.Contains(selector, "/")
}

// ScopedServiceIntelligenceReportRoute matches the service intelligence report
// route. The report composes the service-story dossier through the same scoped
// access filter, so it qualifies for scoped-token tenant filtering exactly like
// the service-story route.
func ScopedServiceIntelligenceReportRoute(path string) bool {
	const prefix = "/api/v0/services/"
	const suffix = "/intelligence-report"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	// CutSuffix (not TrimSuffix) so the suffix must be a distinct trailing
	// segment: "/api/v0/services/intelligence-report" (no service segment) does
	// not match because its remainder lacks the leading "/" of the suffix.
	selector, ok := strings.CutSuffix(strings.TrimPrefix(path, prefix), suffix)
	return ok && selector != "" && !strings.Contains(selector, "/")
}

func scopedQueryPlaybookRoute(r *http.Request) bool {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v0/query-playbooks":
		return true
	case r.Method == http.MethodPost && r.URL.Path == "/api/v0/query-playbooks/resolve":
		return true
	default:
		return false
	}
}

func scopedInvestigationWorkflowRoute(r *http.Request) bool {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v0/investigation-workflows":
		return true
	case r.Method == http.MethodPost && r.URL.Path == "/api/v0/investigation-workflows/resolve":
		return true
	default:
		return false
	}
}
