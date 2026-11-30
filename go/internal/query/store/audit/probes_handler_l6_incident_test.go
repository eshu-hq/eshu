// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"time"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// incidentHandlerProbes drives the incident context route on the production
// IncidentHandler (wiredIncidentHandler). The unscoped caller reads the
// incident source facts; the derived scoped-grant variants also run the
// incident-to-repository authorizer read first. Each request shape runs twice:
// on an empty database the anchor read answers no incident and the route stops
// at not-found, and with incidentAnchorAnswer one well-formed incident.record
// row with a PagerDuty service walks the found path (timeline, change
// candidates, the declared, applied and observed routing reads, the routing
// coverage warnings and the service catalog operational links).
func incidentHandlerProbes() []handlerProbe {
	route := func(variant, target string, found bool) handlerProbe {
		return handlerProbe{"incident.context.read", variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			if found {
				sql.Rows = incidentAnchorAnswer
			}
			return serve(ctx, wiredIncidentHandler(sql), target, "")
		}}
	}
	const incident = "/api/v0/incidents/inc-1/context"
	const byProvider = incident + "?provider=pagerduty&scope_id=scope:s&service_id=svc&limit=5"
	return []handlerProbe{
		route("by incident", incident, false),
		route("by provider, scope and service", byProvider, false),
		route("by incident, incident found", incident, true),
		route("by provider, scope and service, incident found", byProvider, true),
	}
}

// incidentAnchorAnswer answers the incident anchor read with one well-formed
// incident.record row, the only row the found path needs: every later read
// answers empty and is still recorded. The incident names a PagerDuty
// service by id, summary and URL, because each gates a read: the id the
// change candidates and the applied and observed routing, the summary the
// declared routing read on content_entities, and the URL the service catalog
// operational link read.
func incidentAnchorAnswer(query string) db.Rows {
	if query != incidentsql.ListIncidentsQuery {
		return nil
	}
	return audit.StaticRows([]any{
		"fact:incident", "scope:s", "generation:g", "reported", "", "inc-1",
		time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC), "1.0.0",
		[]byte(`{"provider":"pagerduty","provider_incident_id":"inc-1",` +
			`"service":{"id":"svc","summary":"checkout","url":"https://pagerduty.example/services/svc"}}`),
	})
}

// intelligenceIncidentsSection is the variant prefix of the store probes that
// drive the report's incidents_support section source.
const intelligenceIncidentsSection = "service intelligence report incidents_support section"

// incidentSectionSourceProbes drives the incidents_support section source of
// the service intelligence report through its production construction
// (mountCoreServiceIntelligence), once per winners read gate state of the
// report it is built with. The resolver statement answers one catalog
// service id so the source reaches its incident evidence load. The source
// takes no winners gate, so both states read the same statements; the pair
// keeps the sectionRoutes probe link uniform with the supply_chain section.
func incidentSectionSourceProbes() []probe {
	var out []probe
	for _, winners := range []bool{false, true} {
		out = append(out, probe{
			"incident.context.read", intelligenceIncidentsSection + winnersGateSuffix(winners),
			func(ctx context.Context, recorder *audit.Recorder) {
				first := true
				recorder.Rows = func(string) db.Rows {
					if first {
						first = false
						return audit.StaticRows([]any{"catalog-service:svc"})
					}
					return nil
				}
				source := serviceintelhttp.NewDurableIncidentEvidenceSource(
					pgstatus.NewServiceCatalogIDResolver(recorder),
					pgstatus.NewServiceIncidentEvidenceLoader(recorder),
					nil,
				)
				_, _ = source.IncidentRecordsForWorkload(ctx, "workload:w")
			},
		})
	}
	return out
}

// incidentsSectionRoute is the sectionRoutes entry of incident.context.read on
// the service intelligence report route: the route is
// platform_impact.context_overview's, and the capability id is reached only in
// serviceintelhttp.incidentTruth, the truth of the incidents_support section.
var incidentsSectionRoute = sectionRoute{
	owner:        "platform_impact.context_overview",
	holders:      []string{"serviceintelhttp.incidentTruth"},
	probeVariant: intelligenceIncidentsSection,
	reason: "serves this capability only as the incidents_support section of the service intelligence report; " +
		"the route, its gate and its top-level truth are platform_impact.context_overview's " +
		"(get_service_intelligence_report). The capability id is reached only in serviceintelhttp.incidentTruth, and " +
		"the section's reads, DurableIncidentEvidenceSource.IncidentRecordsForWorkload over " +
		"postgres.ServiceCatalogIDResolver and postgres.ServiceIncidentEvidenceLoader, are probed through that source",
}
