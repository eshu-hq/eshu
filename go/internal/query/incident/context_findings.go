// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// maxLinkedFindingsPerIncident bounds the finding refs one incident
// context answer carries (#12857).
const maxLinkedFindingsPerIncident = 10

// FindingLinkEnricher resolves the bounded cloud security findings that
// triggered one incident within caller grants. A nil enricher leaves the
// section empty.
type FindingLinkEnricher interface {
	ForIncident(ctx context.Context, providerIncidentID string, access querycontract.RepositoryAccessFilter) ([]model.IncidentContextLinkedFinding, error)
}

// GraphQueryRunner executes read-only graph queries for the enricher.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// incidentLinkedFindingsCypher reads one incident's TRIGGERED_BY_FINDING
// edges anchored on the Incident uid constraint, bounded and ordered.
const incidentLinkedFindingsCypher = `
MATCH (i:Incident {uid: $incident_uid})-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding)
RETURN f.uid AS finding_uid,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.title, '') AS title,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.region, '') AS region,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(e.resolution_method, '') AS resolution_method,
       coalesce(e.source_confidence, '') AS source_confidence
ORDER BY f.uid ASC
LIMIT $limit`

// incidentLinkedFindingsScopedCypher is the scoped-token twin of
// incidentLinkedFindingsCypher, restricting returned findings to the caller's
// granted scopes so ungranted AWS findings never leak through an incident.
const incidentLinkedFindingsScopedCypher = `
MATCH (i:Incident {uid: $incident_uid})-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding)
WHERE (f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))
RETURN f.uid AS finding_uid,
       coalesce(f.finding_id, '') AS finding_id,
       coalesce(f.title, '') AS title,
       coalesce(f.severity_label, '') AS severity_label,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.region, '') AS region,
       coalesce(f.finding_type, '') AS finding_type,
       coalesce(e.resolution_method, '') AS resolution_method,
       coalesce(e.source_confidence, '') AS source_confidence
ORDER BY f.uid ASC
LIMIT $limit`

// GraphFindingLinkEnricher reads linked findings from the canonical graph.
type GraphFindingLinkEnricher struct {
	Graph GraphQueryRunner
}

// NewGraphFindingLinkEnricher builds the graph-backed enricher. A nil
// runner yields an enricher that reports no linkage.
func NewGraphFindingLinkEnricher(graph GraphQueryRunner) GraphFindingLinkEnricher {
	return GraphFindingLinkEnricher{Graph: graph}
}

// ForIncident returns the incident's linked findings visible under access, at
// most maxLinkedFindingsPerIncident, or nil when the incident has none or the
// caller has an empty scoped grant.
func (e GraphFindingLinkEnricher) ForIncident(ctx context.Context, providerIncidentID string, access querycontract.RepositoryAccessFilter) ([]model.IncidentContextLinkedFinding, error) {
	if e.Graph == nil || strings.TrimSpace(providerIncidentID) == "" || access.Empty() {
		return nil, nil
	}
	cypher := incidentLinkedFindingsCypher
	params := map[string]any{
		"incident_uid": pagerdutyIncidentUID(providerIncidentID),
		"limit":        maxLinkedFindingsPerIncident,
	}
	if access.Scoped() {
		cypher = incidentLinkedFindingsScopedCypher
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
	}
	rows, err := e.Graph.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("read linked security findings for incident: %w", err)
	}
	out := make([]model.IncidentContextLinkedFinding, 0, len(rows))
	for _, row := range rows {
		out = append(out, model.IncidentContextLinkedFinding{
			FindingUID:       stringValue(row["finding_uid"]),
			FindingID:        stringValue(row["finding_id"]),
			Title:            stringValue(row["title"]),
			SeverityLabel:    stringValue(row["severity_label"]),
			SourceService:    stringValue(row["source_service"]),
			AccountID:        stringValue(row["account_id"]),
			Region:           stringValue(row["region"]),
			FindingType:      stringValue(row["finding_type"]),
			ResolutionMethod: stringValue(row["resolution_method"]),
			SourceConfidence: stringValue(row["source_confidence"]),
		})
	}
	return out, nil
}

// pagerdutyIncidentUID derives the topology Incident uid for one provider
// incident id. It must stay byte-identical to the reducer topology writer's
// derivation; graph_binder.go in observability/assets uses the same form.
func pagerdutyIncidentUID(providerIncidentID string) string {
	sum := sha256.Sum256([]byte("Incident|pagerduty|" + strings.TrimSpace(providerIncidentID)))
	return hex.EncodeToString(sum[:])
}

// stringValue reads a string cell, tolerating a missing or mistyped value.
func stringValue(v any) string {
	s, _ := v.(string)
	return s
}
