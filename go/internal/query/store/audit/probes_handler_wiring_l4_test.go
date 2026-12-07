// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"github.com/eshu-hq/eshu/go/internal/query"
	queryclouddns "github.com/eshu-hq/eshu/go/internal/query/cloud/dns"
	tfcatalog "github.com/eshu-hq/eshu/go/internal/query/terraform/catalog"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the DocumentationHandler, SemanticEvidenceHandler
// and CloudInventoryHandler literals in go/internal/query/serve_router.go and
// the FreshnessHandler literal newCoreFreshnessHandler builds
// (serve_adapters_data.go), like the builders in probes_handler_wiring_test.go:
// every Postgres-backed port is built on the probe's SQL recorder. The
// platform_impact.cloud_resource_list route is served by the InfraHandler,
// which wiredInfraHandler already builds.

// The probedHandlerPorts entries for the four handlers built here.
var (
	factLaneDocumentationPorts = handlerPorts{literal: "DocumentationHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
	factLaneSemanticEvidencePorts = handlerPorts{literal: "SemanticEvidenceHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
	factLaneCloudInventoryPorts = handlerPorts{literal: "CloudInventoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
	factLaneCloudDNSPorts = handlerPorts{literal: "queryclouddns.Handler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
	factLaneTerraformCatalogPorts = handlerPorts{literal: "tfcatalog.Handler", omitted: map[string]string{
		"Profile":     profileNotAStore,
		"Instruments": instrumentsNotAStore,
	}}
	factLaneFreshnessPorts = handlerPorts{literal: "FreshnessHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
)

func wiredDocumentationHandler(store db.ReadStore) *query.DocumentationHandler {
	return &query.DocumentationHandler{
		Content:    query.NewContentReaderWithReadStore(store),
		Aggregates: query.NewPostgresDocumentationFindingAggregateStoreWithReadStore(store),
	}
}

func wiredSemanticEvidenceHandler(store db.ReadStore) *query.SemanticEvidenceHandler {
	return &query.SemanticEvidenceHandler{Content: query.NewContentReaderWithReadStore(store)}
}

func wiredCloudInventoryHandler(store db.ReadStore) *query.CloudInventoryHandler {
	return &query.CloudInventoryHandler{Content: query.NewContentReaderWithReadStore(store)}
}

func wiredCloudDNSHandler(store db.ReadStore) *queryclouddns.Handler {
	return &queryclouddns.Handler{Store: queryclouddns.NewPostgresReader(store)}
}

func wiredTerraformCatalogHandler(store db.ReadStore) *tfcatalog.Handler {
	return &tfcatalog.Handler{Store: tfcatalog.NewPostgresStoreWithReadStore(store)}
}

// wiredFreshnessHandler builds the handler as newCoreFreshnessHandler does:
// three status stores over the read store, the changed-since one carrying the
// link-ledger read switch linksfreshnessstore.ReadEnabled reads from the
// environment. Both switch positions are production states, so the probes
// drive each.
func wiredFreshnessHandler(store db.ReadStore, ledgerRead bool) *query.FreshnessHandler {
	ledger := pgstatus.NewStatusStore(store)
	ledger.LedgerReadEnabled = ledgerRead
	return &query.FreshnessHandler{
		Generations:         pgstatus.NewStatusStore(store),
		ChangedSince:        ledger,
		ServiceChangedSince: pgstatus.NewStatusStore(store),
	}
}
