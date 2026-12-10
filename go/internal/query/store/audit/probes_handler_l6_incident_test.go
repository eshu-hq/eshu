// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"time"

	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// incidentHandlerProbes drives the incident context route on the production
// IncidentHandler (wiredIncidentHandler). The unscoped caller reads the
// incident source facts; the derived scoped-grant variants also run the
// incident-to-repository authorizer read first. Requests run on an empty
// database (not-found), with incidentAnchorAnswer (found with zero catalog
// links), and with incidentOneLinkAnswer (found with one catalog link walking
// catalog, container image, CI/CD, Kubernetes, pull-request, and work-item
// reads for both digest-backed and tag-only images).
func incidentHandlerProbes() []handlerProbe {
	route := func(variant, target string, rows func(string) db.Rows) handlerProbe {
		return handlerProbe{"incident.context.read", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			if rows != nil {
				sql.Rows = rows
			}
			return serve(ctx, wiredIncidentHandler(sql, graph), target, "")
		}}
	}
	const incident = "/api/v0/incidents/inc-1/context"
	const byProvider = incident + "?provider=pagerduty&scope_id=scope:s&service_id=svc&limit=5"
	return []handlerProbe{
		route("by incident", incident, nil),
		route("by provider, scope and service", byProvider, nil),
		route("by incident, incident found", incident, incidentAnchorAnswer),
		route("by provider, scope and service, incident found", byProvider, incidentAnchorAnswer),
		route("one catalog link, incident found", incident, incidentOneLinkAnswer(false)),
		route("one catalog link, tag-only image, incident found", incident, incidentOneLinkAnswer(true)),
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

// incidentOneLinkAnswer walks the full 1-catalog-link incident chain through
// the wired catalog, container image, CI/CD, and review reads. When tagOnly is
// false, the image has an immutable digest so the CI/CD read runs through the
// cicd sub-store; when tagOnly is true, it exercises the direct
// ListCICDRunCorrelationsByImageRefQuery fallback.
func incidentOneLinkAnswer(tagOnly bool) func(string) db.Rows {
	observedAt := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	return func(query string) db.Rows {
		switch {
		case strings.Contains(query, "SELECT DISTINCT correlation.payload->>'repository_id'"):
			return audit.StaticRows([]any{canonicalProbeRepo})
		case query == incidentsql.ListIncidentsQuery:
			return incidentAnchorAnswer(query)
		case query == incidentsql.ListServiceCatalogOperationalLinksQuery:
			return audit.StaticRows([]any{
				"fact:link", "scope:catalog", "generation:catalog", "reported", "", "link-1",
				observedAt, "1.0.0",
				[]byte(`{"provider":"backstage","entity_ref":"component:default/checkout",` +
					`"link_type":"pagerduty","title":"PagerDuty","url":"https://pagerduty.example/services/svc"}`),
			})
		case query == service.ListServiceCatalogCorrelationsQuery:
			return audit.StaticRows([]any{
				"corr:catalog",
				[]byte(`{"provider":"backstage","entity_ref":"component:default/checkout","display_name":"Checkout",` +
					`"repository_id":"repository:r","service_id":"svc:checkout","outcome":"exact"}`),
			})
		case strings.Contains(query, "container_image_identity_current_supports"):
			if tagOnly {
				return audit.StaticRows([]any{
					"img:1", "derived",
					[]byte(`{"digest":"","image_ref":"registry.example/checkout:v1","repository_id":"repository:r",` +
						`"outcome":"derived","identity_strength":"tag_only","canonical_id":"img:1"}`),
				})
			}
			return audit.StaticRows([]any{
				"img:1", "derived",
				[]byte(`{"digest":"sha256:abc","image_ref":"registry.example/checkout@sha256:abc",` +
					`"repository_id":"repository:r","outcome":"exact","identity_strength":"explicit_digest","canonical_id":"img:1"}`),
			})
		case strings.Contains(query, "fact.payload->>'artifact_digest' = $7"):
			return audit.StaticRows([]any{
				"cicd:1",
				[]byte(`{"provider":"github","run_id":"42","repository_id":"repository:r",` +
					`"commit_sha":"deadbeef1234","artifact_digest":"sha256:abc","outcome":"exact"}`),
			})
		case query == incidentsql.ListCICDRunCorrelationsByImageRefQuery:
			return audit.StaticRows([]any{
				"cicd:1", "scope:ci", "generation:ci", "derived", "", "cicd:1",
				observedAt, "1.0.0",
				[]byte(`{"provider":"github","run_id":"42","repository_id":"repository:r",` +
					`"commit_sha":"deadbeef1234","image_ref":"registry.example/checkout:v1","outcome":"exact"}`),
			})
		case query == incidentsql.ListPullRequestsByCommitQuery:
			return audit.StaticRows([]any{
				"trg:1", "github", "acme/checkout", "deadbeef1234", "42",
				"https://github.com/acme/checkout/pull/42", "Fix OPS-123",
			})
		case query == incidentsql.ListWorkItemRecordsByKeyQuery:
			return audit.StaticRows([]any{
				"wi:1", "scope:jira", "generation:jira", "reported", "", "OPS-123",
				observedAt, "1.0.0",
				[]byte(`{"provider":"jira_cloud","provider_work_item_id":"10001","work_item_key":"OPS-123","summary":"seeded"}`),
			})
		default:
			return nil
		}
	}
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
