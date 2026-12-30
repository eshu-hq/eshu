// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	incidentfinding "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	vaultinventory "github.com/eshu-hq/eshu/go/internal/reducer/vault/inventory"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	incidentfindingwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incidentfinding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pggcpiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
	incidentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/incident"
	pgincidentfinding "github.com/eshu-hq/eshu/go/internal/storage/postgres/incidentfinding"
	alertreconciliation "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/reconciliation"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NewSupplyChainReadModelProjector builds the #12257 supply-chain read model
// projector over the transactional Postgres store.
func NewSupplyChainReadModelProjector(database db.ExecQueryer, instruments *telemetry.Instruments) *supplyreadmodel.Projector {
	return supplyreadmodel.NewProjector(pgsupply.NewStore(database), instruments)
}

// NewSupplyChainGraphProjector builds the #12258 supply-chain graph projector
// over the canonical Neo4j supply-chain writer.
func NewSupplyChainGraphProjector(writers graph.CanonicalWriters, instruments *telemetry.Instruments) *graphmodel.Projector {
	return graphmodel.NewProjector(writers.SupplyChain, instruments)
}

// NewWorkItemReadModelWriter builds the #12262 work_items_current store
// over the transactional Postgres database.
func NewWorkItemReadModelWriter(database db.ExecQueryer) *pgworkitem.Store {
	return pgworkitem.NewStore(database)
}

// NewGCPIAMBindingReadModelWriter builds the #12262 gcp_iam_bindings_current
// store over the transactional Postgres database.
func NewGCPIAMBindingReadModelWriter(database db.ExecQueryer) *pggcpiam.Store {
	return pggcpiam.NewStore(database)
}

// NewVaultInventoryProjector builds the #12262 vault_inventory_current
// projector the secrets_iam_trust_chain handler runs after its own write.
// It reads the generation's Vault facts through the reducer fact store.
func NewVaultInventoryProjector(database db.ExecQueryer, facts factload.FactLoader, instruments *telemetry.Instruments) *vaultinventory.Projector {
	return vaultinventory.NewProjector(facts, pgvault.NewStore(database), instruments)
}

// NewWorkItemGraphProjector builds the #12263 work item graph projector: it
// reads stored winners from work_items_current, active incident URLs from
// incident.record facts, and writes through the canonical Neo4j work item
// writer.
func NewWorkItemGraphProjector(database db.ExecQueryer, writers graph.CanonicalWriters, instruments *telemetry.Instruments) *workitemgraph.Projector {
	return &workitemgraph.Projector{
		Rows:        pgworkitem.NewStore(database),
		Incidents:   incidentstore.PostgresActiveIncidentURLLoader{DB: database},
		Writer:      writers.WorkItemGraph,
		Instruments: instruments,
	}
}

// NewIncidentFindingProjector builds the #12857 incident–security-finding
// bridge projector: the Postgres finding-key side table, the graph finding
// index over the canonical reader, and the claimed edge writer. Without a
// graph reader the bridge stays off.
func NewIncidentFindingProjector(database db.ExecQueryer, writers graph.CanonicalWriters, graphReader readport.GraphQuery, instruments *telemetry.Instruments) *incidentfinding.Projector {
	if graphReader == nil {
		return nil
	}
	return &incidentfinding.Projector{
		Keys:        pgincidentfinding.NewStore(database),
		Findings:    incidentfindingwriter.Index{Runner: graphReader},
		Writer:      writers.IncidentFinding,
		Instruments: instruments,
	}
}

// NewDocumentGraphProjector builds the #12263 documentation document graph
// projector the documentation materialization handler runs after its
// DOCUMENTS edges: DocumentationDocument nodes and their AlertRule
// DOCUMENTED_IN bridge, written through the canonical Neo4j document writer.
func NewDocumentGraphProjector(writers graph.CanonicalWriters, instruments *telemetry.Instruments) *docgraph.Projector {
	return &docgraph.Projector{Writer: writers.DocumentGraph, Instruments: instruments}
}

type securityAlertReconciliationReadModelAdapter struct {
	store *alertreconciliation.Store
}

func (a securityAlertReconciliationReadModelAdapter) UpsertSecurityAlertReconciliationRows(
	ctx context.Context,
	rows []securityalert.ReconciliationReadModelRow,
) error {
	pgRows := make([]alertreconciliation.Row, len(rows))
	for i, r := range rows {
		pgRows[i] = alertreconciliation.Row{
			ScopeID:                 r.ScopeID,
			GenerationID:            r.GenerationID,
			FactID:                  r.FactID,
			Provider:                r.Provider,
			ProviderAlertID:         r.ProviderAlertID,
			ProviderAlertNumber:     r.ProviderAlertNumber,
			ProviderRepositoryID:    r.ProviderRepositoryID,
			PayloadScopeID:          r.PayloadScopeID,
			RepositoryID:            r.RepositoryID,
			PackageID:               r.PackageID,
			ProviderState:           r.ProviderState,
			ReconciliationStatus:    r.ReconciliationStatus,
			SourceFreshness:         r.SourceFreshness,
			CollectionCoverageState: r.CollectionCoverageState,
			CVEIDs:                  r.CVEIDs,
			GHSAIDs:                 r.GHSAIDs,
			ObservedAt:              r.ObservedAt,
			IngestedAt:              r.IngestedAt,
		}
	}
	_, err := a.store.UpsertGenerationRows(ctx, pgRows)
	return err
}

func (a securityAlertReconciliationReadModelAdapter) PruneSupersededSecurityAlertReconciliations(
	ctx context.Context,
	scopeID string,
	generationID string,
) error {
	_, err := a.store.PruneSupersededGenerations(ctx, scopeID, generationID)
	return err
}

// securityAlertReconciliationReadModelFor wires the transactional
// security_alert_reconciliations_current store into the reducer writer when
// database exposes a transaction beginner (eshu-hq/eshu-api#937).
func securityAlertReconciliationReadModelFor(database db.ExecQueryer) securityalert.ReconciliationReadModelWriter {
	if database == nil {
		return nil
	}
	if _, ok := database.(db.Beginner); !ok {
		return nil
	}
	return securityAlertReconciliationReadModelAdapter{
		store: alertreconciliation.NewStore(database),
	}
}
