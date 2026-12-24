// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/incident/store"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the context and incident handler wiring:
// GraphEntityInventoryHandler and IncidentHandler as serve_router.go builds
// them (completeCoreReadRouter), and the service intelligence report as
// go/coreserve/service_intelligence.go builds it
// (buildServiceIntelligenceReportHandler) over the router's EntityHandler.
// Every Postgres port reads through the probe's SQL recorder and every graph
// port through its graph recorder.

func wiredGraphEntityInventoryHandler(graph *audit.GraphRecorder) *query.GraphEntityInventoryHandler {
	return &query.GraphEntityInventoryHandler{Neo4j: graph}
}

func wiredIncidentHandler(reader db.ReadStore, graph *audit.GraphRecorder) *query.IncidentHandler {
	return &query.IncidentHandler{
		Context:          query.NewPostgresIncidentContextStoreWithReadStore(reader),
		Authorizer:       store.NewPostgresIncidentRepositoryAuthorizerWithReadStore(reader),
		Fleet:            &incident.FleetHandler{Store: incident.NewPostgresFleetStoreWithReadStore(reader)},
		Observability:    obsassets.NewObservabilityEnricher(reader, graph),
		IncidentFleet:    incident.NewFleetEnricherWithReadStore(reader, graph),
		SecurityFindings: incident.NewGraphFindingLinkEnricher(graph),
		Logger:           slog.Default(),
	}
}

// wiredReportHandler builds the report route as
// buildServiceIntelligenceReportHandler does: the router's EntityHandler
// builds the story, and the incident and supply chain sections read through
// their durable sources over the same reader. winners is the supply chain
// impact winners read gate the route carries (ReadImpactFromWinners); its
// Logger and Instruments are not stores.
func wiredReportHandler(reader db.ReadStore, graph *audit.GraphRecorder, winners bool) *serviceintelhttp.ReportHandler {
	return &serviceintelhttp.ReportHandler{
		Entities: wiredEntityHandler(reader, graph),
		Incidents: serviceintelhttp.NewDurableIncidentEvidenceSource(
			pgstatus.NewServiceCatalogIDResolver(reader),
			pgstatus.NewServiceIncidentEvidenceLoader(reader),
			nil,
		),
		SupplyChain: serviceintelhttp.NewDurableSupplyChainEvidenceSource(
			impact.NewPostgresAggregateStoreWithReadStore(reader, winners), nil),
	}
}
