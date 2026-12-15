// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// maxLinkedIncidentsPerFinding bounds the incident refs one finding item
// carries. IncidentCount still reports the full count, so the bound never
// hides that more incidents paged.
const maxLinkedIncidentsPerFinding = 5

// LinkedIncidentRef is one compact PagerDuty incident a finding triggered,
// through (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding)
// (#12857).
type LinkedIncidentRef struct {
	IncidentUID      string `json:"incident_uid"`
	IncidentKey      string `json:"incident_key,omitempty"`
	Title            string `json:"title,omitempty"`
	Status           string `json:"status,omitempty"`
	ServiceName      string `json:"service_name,omitempty"`
	ResolutionMethod string `json:"resolution_method,omitempty"`
	SourceConfidence string `json:"source_confidence,omitempty"`
}

// cloudSecurityFindingIncidentsCypher hydrates TRIGGERED_BY_FINDING linkage
// for one bounded page of findings in a separate UNWIND query, mirroring
// the AFFECTS hydration so the main findings read stays single-clause and
// free of OPTIONAL MATCH. Service names land through
// pagerDutyServiceNamesCypher keyed on the incidents' service ids.
const cloudSecurityFindingIncidentsCypher = `UNWIND $finding_uids AS target_finding_uid
MATCH (i:Incident)-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding {uid: target_finding_uid})
RETURN f.uid AS finding_uid,
       i.uid AS incident_uid,
       coalesce(i.provider_id, '') AS incident_key,
       coalesce(i.title, '') AS title,
       coalesce(i.status, '') AS status,
       coalesce(i.service_id, '') AS service_id,
       coalesce(e.resolution_method, '') AS resolution_method,
       coalesce(e.source_confidence, '') AS source_confidence
ORDER BY f.uid ASC, i.uid ASC`

// cloudSecurityFindingIncidentsScopedCypher is the scoped-token twin of
// cloudSecurityFindingIncidentsCypher, restricting hydrated Incident nodes to
// the caller's granted scopes.
const cloudSecurityFindingIncidentsScopedCypher = `UNWIND $finding_uids AS target_finding_uid
MATCH (i:Incident)-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding {uid: target_finding_uid})
WHERE i.scope_id IN $allowed_scope_ids
RETURN f.uid AS finding_uid,
       i.uid AS incident_uid,
       coalesce(i.provider_id, '') AS incident_key,
       coalesce(i.title, '') AS title,
       coalesce(i.status, '') AS status,
       coalesce(i.service_id, '') AS service_id,
       coalesce(e.resolution_method, '') AS resolution_method,
       coalesce(e.source_confidence, '') AS source_confidence
ORDER BY f.uid ASC, i.uid ASC`

// pagerDutyServiceNamesCypher reads service names by exact provider id for
// the incidents one findings page linked.
const pagerDutyServiceNamesCypher = `UNWIND $service_ids AS sid
MATCH (svc:PagerDutyService {provider_id: sid})
RETURN sid AS service_id, coalesce(svc.name, '') AS service_name`

// pagerDutyServiceNamesScopedCypher is the scoped-token twin of
// pagerDutyServiceNamesCypher, restricting PagerDutyService nodes to the
// caller's granted scopes.
const pagerDutyServiceNamesScopedCypher = `UNWIND $service_ids AS sid
MATCH (svc:PagerDutyService {provider_id: sid})
WHERE svc.scope_id IN $allowed_scope_ids
RETURN sid AS service_id, coalesce(svc.name, '') AS service_name`

// collectIncidentServiceIDs returns the distinct service ids the incident
// hydration rows carry.
func collectIncidentServiceIDs(incidentRows []map[string]any) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, row := range incidentRows {
		sid := stringValue(row["service_id"])
		if sid == "" {
			continue
		}
		if _, dup := seen[sid]; dup {
			continue
		}
		seen[sid] = struct{}{}
		out = append(out, sid)
	}
	return out
}

// attachServiceNames stamps service_name onto incident hydration rows from
// the name lookup rows.
func attachServiceNames(incidentRows, nameRows []map[string]any) {
	names := make(map[string]string, len(nameRows))
	for _, row := range nameRows {
		names[stringValue(row["service_id"])] = stringValue(row["service_name"])
	}
	for _, row := range incidentRows {
		row["service_name"] = names[stringValue(row["service_id"])]
	}
}

// hydrateFindingPage runs the bounded per-page hydrations of the findings
// list: AFFECTS resources (skipped when includeAffectedResources is false,
// e.g. view=compact), TRIGGERED_BY_FINDING incidents, and their PagerDuty
// service names. Each read is keyed on the page's finding uids, and when
// access.Scoped() is true both incident and service reads filter on
// allowed_scope_ids so unauthorized incidents never leak.
func (h *Handler) hydrateFindingPage(ctx context.Context, access querycontract.RepositoryAccessFilter, includeAffectedResources bool, rows []map[string]any, findingUIDs []string) error {
	if includeAffectedResources {
		edgeRows, err := h.Neo4j.Run(ctx, cloudSecurityFindingAffectedResourcesCypher, map[string]any{
			"finding_uids": findingUIDs,
		})
		if err != nil {
			return fmt.Errorf("hydrate affected resources: %w", err)
		}
		attachHydratedAffectedResources(rows, edgeRows)
	}
	incidentCypher := cloudSecurityFindingIncidentsCypher
	incidentParams := map[string]any{
		"finding_uids": findingUIDs,
	}
	var allowedScopeIDs []string
	if access.Scoped() {
		allowedScopeIDs = ownership.GrantIDs(access)
		incidentCypher = cloudSecurityFindingIncidentsScopedCypher
		incidentParams["allowed_scope_ids"] = allowedScopeIDs
	}
	incidentRows, err := h.Neo4j.Run(ctx, incidentCypher, incidentParams)
	if err != nil {
		return fmt.Errorf("hydrate linked incidents: %w", err)
	}
	if serviceIDs := collectIncidentServiceIDs(incidentRows); len(serviceIDs) > 0 {
		nameCypher := pagerDutyServiceNamesCypher
		nameParams := map[string]any{
			"service_ids": serviceIDs,
		}
		if access.Scoped() {
			nameCypher = pagerDutyServiceNamesScopedCypher
			nameParams["allowed_scope_ids"] = allowedScopeIDs
		}
		nameRows, err := h.Neo4j.Run(ctx, nameCypher, nameParams)
		if err != nil {
			return fmt.Errorf("hydrate incident service names: %w", err)
		}
		attachServiceNames(incidentRows, nameRows)
	}
	attachLinkedIncidents(rows, incidentRows)
	return nil
}

// parsePagedFilter reads the optional paged=true|false parameter of the
// findings list. Anything else is a 400, matching the other boolean
// filters.
func parsePagedFilter(r *http.Request, pq *parsedFindingsQuery) error {
	q := r.URL.Query()
	if !q.Has("paged") {
		return nil
	}
	raw := strings.ToLower(strings.TrimSpace(q.Get("paged")))
	if raw != "true" && raw != "false" {
		return fmt.Errorf("paged must be true or false")
	}
	val := raw == "true"
	pq.Filters.Paged = &val
	return nil
}

// pagedPredicate is the Cypher existence predicate for the paged filter,
// in the EXISTS { MATCH } form the query layer uses for scoped existence
// checks. Under a scoped token, only incidents inside $allowed_scope_ids
// qualify so ungranted incidents never leak through paged=true|false.
func pagedPredicate(access querycontract.RepositoryAccessFilter, paged bool) string {
	match := "MATCH (f)<-[:TRIGGERED_BY_FINDING]-(:Incident)"
	if access.Scoped() {
		match = "MATCH (f)<-[:TRIGGERED_BY_FINDING]-(i:Incident) WHERE i.scope_id IN $allowed_scope_ids"
	}
	if paged {
		return "EXISTS { " + match + " }"
	}
	return "NOT EXISTS { " + match + " }"
}

// attachLinkedIncidents folds the hydration rows into each finding row as
// linked_incidents (bounded at decode) so decode can derive the count.
func attachLinkedIncidents(rows []map[string]any, edgeRows []map[string]any) {
	byFindingUID := make(map[string][]map[string]any, len(rows))
	for _, er := range edgeRows {
		findingUID := stringValue(er["finding_uid"])
		if findingUID == "" {
			continue
		}
		byFindingUID[findingUID] = append(byFindingUID[findingUID], map[string]any{
			"incident_uid":      stringValue(er["incident_uid"]),
			"incident_key":      stringValue(er["incident_key"]),
			"title":             stringValue(er["title"]),
			"status":            stringValue(er["status"]),
			"service_name":      stringValue(er["service_name"]),
			"resolution_method": stringValue(er["resolution_method"]),
			"source_confidence": stringValue(er["source_confidence"]),
		})
	}
	for _, row := range rows {
		if linked := byFindingUID[stringValue(row["uid"])]; len(linked) > 0 {
			row["linked_incidents"] = linked
		}
	}
}

// decodeLinkedIncidents maps the attached hydration rows onto bounded refs
// plus the full count, for decodeCloudSecurityFindingRow.
func decodeLinkedIncidents(raw any) ([]LinkedIncidentRef, int) {
	list, _ := raw.([]map[string]any)
	if len(list) == 0 {
		return nil, 0
	}
	refs := make([]LinkedIncidentRef, 0, min(len(list), maxLinkedIncidentsPerFinding))
	for _, entry := range list {
		if len(refs) >= maxLinkedIncidentsPerFinding {
			break
		}
		refs = append(refs, LinkedIncidentRef{
			IncidentUID:      stringValue(entry["incident_uid"]),
			IncidentKey:      stringValue(entry["incident_key"]),
			Title:            truncateText(stringValue(entry["title"]), maxSummaryBytes),
			Status:           stringValue(entry["status"]),
			ServiceName:      stringValue(entry["service_name"]),
			ResolutionMethod: stringValue(entry["resolution_method"]),
			SourceConfidence: stringValue(entry["source_confidence"]),
		})
	}
	return refs, len(list)
}
