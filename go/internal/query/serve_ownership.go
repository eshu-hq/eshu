// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/service"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NewOwnershipHandler builds the POST /api/v0/ownership/resolve handler with
// its Postgres-backed dependencies: the service-catalog correlation store and
// the #12977 Leg 1b Terraform-state ARN fallback stores (the active-state ARN
// index lookup plus the backend-ownership resolver). A nil reader wires a
// graph-only handler with the fallback disabled.
func NewOwnershipHandler(
	graphReader GraphQuery,
	contentReader ContentStore,
	reader db.ReadStore,
	profile QueryProfile,
	instruments *telemetry.Instruments,
) *queryownership.Handler {
	var correlations ServiceCatalogCorrelationStore
	var tfstateARNs tfstatecloud.StateARNLookup
	var tfstateBackends *tfstatebackend.Resolver
	if reader != nil {
		correlations = service.NewPostgresServiceCatalogCorrelationStoreWithReadStore(reader)
		tfstateARNs = pgstatus.PostgresCloudInventoryEvidenceLoader{DB: reader}
		tfstateBackends = tfstatebackend.NewResolver(pgtfstate.PostgresTerraformBackendQuery{DB: reader, Instruments: instruments, Caller: pgtfstate.TerraformBackendCallerAPI})
	}
	return &queryownership.Handler{
		Neo4j:                  graphReader,
		Content:                contentReader,
		Correlations:           correlations,
		TerraformStateARNs:     tfstateARNs,
		TerraformStateBackends: tfstateBackends,
		Profile:                profile,
		Instruments:            instruments,
	}
}
