// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/incident/store"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the context and incident handler wiring:
// GraphEntityInventoryHandler and IncidentHandler as serve_router.go builds
// them (completeCoreReadRouter), and the service intelligence report as
// cmd/core-api/main_wiring.go builds it (mountCoreServiceIntelligence) over
// the router's EntityHandler. Every Postgres port reads through the probe's
// SQL recorder and every graph port through its graph recorder.

func wiredGraphEntityInventoryHandler(graph *audit.GraphRecorder) *query.GraphEntityInventoryHandler {
	return &query.GraphEntityInventoryHandler{Neo4j: graph}
}

func wiredIncidentHandler(reader db.ReadStore) *query.IncidentHandler {
	return &query.IncidentHandler{
		Context:    store.NewStoreWithReadStore(reader),
		Authorizer: store.NewPostgresIncidentRepositoryAuthorizerWithReadStore(reader),
	}
}

// wiredReportHandler builds the report route as mountCoreServiceIntelligence
// does: the router's EntityHandler builds the story, and the incident and
// supply chain sections read through their durable sources over the same
// reader. winners is the supply chain impact winners read gate the route
// carries (serviceIntelligenceAggregates); its Logger and Instruments are not
// stores.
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

// existsAnswering wraps a probe's recorder so a single-row SELECT EXISTS
// read answers one row (true), as Postgres always does, instead of the
// recorder's sql.ErrNoRows: an EXISTS that errors fails the service story
// enrichment with a 500 before the reads that follow it, which production
// never does. Every statement still records on the recorder.
type existsAnswering struct{ *audit.Recorder }

// QueryRowContext records the statement and answers a SELECT EXISTS with true.
func (s existsAnswering) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	row := s.Recorder.QueryRowContext(ctx, query, args...)
	if !strings.HasPrefix(strings.TrimSpace(query), "SELECT EXISTS") {
		return row
	}
	answer := audit.StaticRows([]any{true})
	answer.Next()
	return answer
}
