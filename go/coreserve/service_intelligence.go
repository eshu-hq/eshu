// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	"github.com/eshu-hq/eshu/go/internal/query/entity"
	"github.com/eshu-hq/eshu/go/internal/query/entity/content/fallback"
	"github.com/eshu-hq/eshu/go/internal/query/search/unscoped"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/serviceintelhttp"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// ServiceIntelligenceReportDeps carries the inputs
// MountServiceIntelligenceReport needs to wire
// GET /api/v0/services/{service_name}/intelligence-report through core's
// serviceintelhttp.ReportHandler and entity.Handler.
//
// DB backs entity enrichment (content, CI/CD run correlations, container image
// identities, SBOM attachments) and durable incident evidence. SupplyChainDB
// optionally overrides the pool used for durable supply-chain impact
// aggregates; when nil it defaults to DB. Leaving DB (and SupplyChainDB) nil
// keeps the corresponding DB-backed sources nil so the handler degrades
// gracefully without panicking.
//
// Graph is required (MountServiceIntelligenceReport returns a non-nil error
// when Graph is nil); GraphBackend is preserved as given (pass
// GraphBackendNeo4j for Neo4j).
// ReadImpactFromWinners carries core's winners-table aggregate read gate.
// Profile defaults to production when empty, Getenv defaults to an empty
// environment (read only for ESHU_CONTENT_SEARCH_BUDGET_MS), Instruments may
// be nil to disable metric emission, and Logger defaults to slog.Default.
type ServiceIntelligenceReportDeps struct {
	DB                    *sql.DB // entity + incidents
	SupplyChainDB         *sql.DB // optional; defaults to DB when nil
	Graph                 GraphQuery
	GraphBackend          GraphBackend        // zero-preserving; consumers pass GraphBackendNeo4j
	ReadImpactFromWinners bool                // mirrors core-api #10880 gate explicitly
	Profile               QueryProfile        // "" defaults to ProfileProduction
	Getenv                func(string) string // nil -> empty; only used by unscoped.BudgetFromEnv
	Instruments           *Instruments        // nil disables emission
	Logger                *slog.Logger        // nil -> slog.Default()
}

// MountServiceIntelligenceReport registers ONLY the
// GET /api/v0/services/{service_name}/intelligence-report route on mux through
// core's serviceintelhttp.ReportHandler and entity.Handler, leaving every
// other entity and query route unmounted.
//
// This mount adds no auth middleware of its own: callers MUST authenticate
// requests before dispatching to mux and attach the authenticated principal
// (for example via ContextWithSharedAuthContext after verifying a shared
// bearer token, or a scoped AuthContext from core's auth chain). Note that
// entity.Handler treats an absent AuthContext as unscoped (AllScopes) and
// returns 404 only for a scoped principal with empty repository grants or an
// unresolved service, so exposing this route without outer authentication
// would run unscoped.
//
// A nil mux, a nil deps.Graph, or an invalid ESHU_CONTENT_SEARCH_BUDGET_MS
// value returns a non-nil error and registers nothing. Mounting twice on one
// mux panics in http.ServeMux.
func MountServiceIntelligenceReport(mux *http.ServeMux, deps ServiceIntelligenceReportDeps) error {
	if mux == nil {
		return errors.New("coreserve: MountServiceIntelligenceReport requires a non-nil mux")
	}
	handler, err := buildServiceIntelligenceReportHandler(deps)
	if err != nil {
		return err
	}
	handler.Mount(mux)
	return nil
}

func buildServiceIntelligenceReportHandler(deps ServiceIntelligenceReportDeps) (*serviceintelhttp.ReportHandler, error) {
	if deps.Graph == nil {
		return nil, errors.New("coreserve: service intelligence report graph query is required")
	}
	getenv := deps.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	contentSearchBudget, err := unscoped.BudgetFromEnv(getenv)
	if err != nil {
		return nil, fmt.Errorf("configure content search budget: %w", err)
	}
	profile := deps.Profile
	if profile == "" {
		profile = query.ProfileProduction
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	entities := &entity.Handler{
		GraphBackend:         deps.GraphBackend,
		Neo4j:                deps.Graph,
		Profile:              profile,
		Logger:               logger,
		Instruments:          deps.Instruments,
		ContentRelationships: fallback.Builder{},
	}

	var incidents serviceintelhttp.IncidentEvidenceSource
	if deps.DB != nil {
		reader := pgstatus.NewSQLReadStore(deps.DB)
		entities.Content = query.NewContentReaderWithReadStore(reader).
			WithInstruments(deps.Instruments).
			WithUnscopedSearch(contentSearchBudget, logger)
		entities.CICDRunCorrelations = cicd.NewPostgresRunCorrelationStoreWithReadStore(reader)
		entities.ContainerImageIdentities = query.NewPostgresContainerImageIdentityStoreWithReadStore(reader)
		entities.SBOMAttachments = query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(reader)
		incidents = serviceintelhttp.NewDurableIncidentEvidenceSource(
			pgstatus.NewServiceCatalogIDResolver(reader),
			pgstatus.NewServiceIncidentEvidenceLoader(reader),
			logger,
		)
	}

	var supplyChain serviceintelhttp.SupplyChainEvidenceSource
	supplyDB := deps.SupplyChainDB
	if supplyDB == nil {
		supplyDB = deps.DB
	}
	if supplyDB != nil {
		supplyReader := pgstatus.NewSQLReadStore(supplyDB)
		aggregates := impact.NewPostgresAggregateStoreWithReadStore(supplyReader, deps.ReadImpactFromWinners)
		aggregates.Logger = logger
		aggregates.Instruments = deps.Instruments
		supplyChain = serviceintelhttp.NewDurableSupplyChainEvidenceSource(aggregates, logger)
	}

	return &serviceintelhttp.ReportHandler{
		Entities:    entities,
		Incidents:   incidents,
		SupplyChain: supplyChain,
	}, nil
}
