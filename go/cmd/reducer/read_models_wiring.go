// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	vaultinventory "github.com/eshu-hq/eshu/go/internal/reducer/vault/inventory"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pggcpiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
	incidentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/incident"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newWorkItemReadModelWriter builds the #12262 work_items_current store
// over the transactional Postgres database.
func newWorkItemReadModelWriter(database db.ExecQueryer) *pgworkitem.Store {
	return pgworkitem.NewStore(database)
}

// newGCPIAMBindingReadModelWriter builds the #12262 gcp_iam_bindings_current
// store over the transactional Postgres database.
func newGCPIAMBindingReadModelWriter(database db.ExecQueryer) *pggcpiam.Store {
	return pggcpiam.NewStore(database)
}

// newVaultInventoryProjector builds the #12262 vault_inventory_current
// projector the secrets_iam_trust_chain handler runs after its own write.
// It reads the generation's Vault facts through the reducer fact store.
func newVaultInventoryProjector(database db.ExecQueryer, facts factload.FactLoader, instruments *telemetry.Instruments) *vaultinventory.Projector {
	return vaultinventory.NewProjector(facts, pgvault.NewStore(database), instruments)
}

// newWorkItemGraphProjector builds the #12263 work item graph projector: it
// reads stored winners from work_items_current, active incident URLs from
// incident.record facts, and writes through the canonical Neo4j work item
// writer.
func newWorkItemGraphProjector(database db.ExecQueryer, writers canonicalGraphWriters, instruments *telemetry.Instruments) *workitemgraph.Projector {
	return &workitemgraph.Projector{
		Rows:        pgworkitem.NewStore(database),
		Incidents:   incidentstore.PostgresActiveIncidentURLLoader{DB: database},
		Writer:      writers.workItemGraph,
		Instruments: instruments,
	}
}

// newDocumentGraphProjector builds the #12263 documentation document graph
// projector the documentation materialization handler runs after its
// DOCUMENTS edges: DocumentationDocument nodes and their AlertRule
// DOCUMENTED_IN bridge, written through the canonical Neo4j document writer.
func newDocumentGraphProjector(writers canonicalGraphWriters, instruments *telemetry.Instruments) *docgraph.Projector {
	return &docgraph.Projector{Writer: writers.documentGraph, Instruments: instruments}
}
