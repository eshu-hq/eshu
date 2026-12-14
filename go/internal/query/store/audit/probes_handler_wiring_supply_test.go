// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/query/secrets"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/alerts"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/query/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below extend probes_handler_wiring_test.go to the handlers that
// serve the families first audited only through their stores (#11807): supply
// chain, CI/CD, and secrets and IAM. wiredIaCHandler already serves the IaC
// management routes. Each mirrors its production literal
// (newCoreSupplyChainHandler in serve_adapters_data.go, the CICDHandler and
// SecretsIAMHandler literals in serve_router.go).

// wiredSupplyChainHandler mirrors newCoreSupplyChainHandler. winners is the
// supply chain impact winners read gate (SupplyChainImpactWinnersReadEnv, on
// by default), which moves the impact and advisory evidence stores onto the
// canonical winners read model; the probes and the replay drive both values.
func wiredSupplyChainHandler(store db.ReadStore, graph *audit.GraphRecorder, winners bool) *supplychain.Handler {
	return &supplychain.Handler{
		Neo4j:                        graph,
		Content:                      query.NewContentReaderWithReadStore(store),
		SBOMAttachments:              query.NewPostgresSBOMAttestationAttachmentStoreWithReadStore(store),
		SBOMAttachmentAggregates:     query.NewPostgresSBOMAttestationAttachmentAggregateStoreWithReadStore(store),
		AdvisoryEvidence:             advisory.NewPostgresEvidenceStoreWithReadModel(store, winners),
		AdvisoryCatalog:              advisory.NewPostgresCatalogStoreWithReadStore(store),
		ImpactFindings:               impact.NewPostgresFindingStoreWithReadStore(store, winners),
		ImpactAggregates:             impact.NewPostgresAggregateStoreWithReadStore(store, winners),
		ImpactGroupedInventory:       impact.NewPostgresGroupedInventoryStoreWithReadStore(store, winners, nil),
		ImpactExplanations:           impact.NewPostgresFindingStoreWithReadStore(store, winners),
		ContainerImageIdentities:     query.NewPostgresContainerImageIdentityStoreWithReadStore(store),
		ContainerImageAggregates:     query.NewPostgresContainerImageIdentityAggregateStoreWithReadStore(store),
		SecurityAlerts:               alerts.NewPostgresStoreWithReadStore(store),
		SecurityAlertAggregates:      alerts.NewPostgresAggregateStoreWithReadStore(store),
		Readiness:                    impact.NewPostgresReadinessStoreWithReadStore(store),
		CloudResourceInventory:       query.NewPostgresCloudResourceListStoreWithReadStore(store),
		KubernetesWorkloadInventory:  kubernetes.NewPostgresRuntimeWorkloadStoreWithReadStore(store),
		CollectorReadiness:           query.NewPostgresCollectorListReadinessStoreWithReadStore(store),
		SecurityAlertCollectionState: query.NewPostgresSecurityAlertCollectionStateStoreWithReadStore(store),
		PacketResponder:              query.NewSupplyChainImpactPacketResponder(),
	}
}

// wiredCICDHandler mirrors the CICDHandler literal in serve_router.go.
func wiredCICDHandler(store db.ReadStore) *cicd.Handler {
	return &cicd.Handler{
		Content:            query.NewContentReaderWithReadStore(store),
		Correlations:       cicd.NewPostgresRunCorrelationStoreWithReadStore(store),
		Aggregates:         cicd.NewPostgresRunCorrelationAggregateStoreWithReadStore(store),
		CollectorReadiness: query.NewPostgresCollectorListReadinessStoreWithReadStore(store),
		ReadModel:          cicd.NewPostgresReadModelStoreWithReadStore(store),
	}
}

// wiredSupplyChainReadModelHandler mirrors the SupplyChainReadModel handler
// literal in serve_router.go.
func wiredSupplyChainReadModelHandler(store db.ReadStore) *supplyreadmodel.Handler {
	return &supplyreadmodel.Handler{
		Store:   supplyreadmodel.NewPostgresStoreWithReadStore(store),
		Content: query.NewContentReaderWithReadStore(store),
	}
}

// wiredSecretsIAMHandler mirrors the SecretsIAMHandler literal in
// serve_router.go, including the graph-backed grant posture port the posture
// summary reads.
func wiredSecretsIAMHandler(store db.ReadStore, graph *audit.GraphRecorder) *secrets.Handler {
	return &secrets.Handler{
		IdentityTrustChains:          secrets.NewPostgresIAMIdentityTrustChainStoreWithReadStore(store),
		PrivilegePostureObservations: secrets.NewPostgresIAMPrivilegePostureObservationStoreWithReadStore(store),
		SecretAccessPaths:            secrets.NewPostgresIAMSecretAccessPathStoreWithReadStore(store),
		PostureGaps:                  secrets.NewPostgresIAMPostureGapStoreWithReadStore(store),
		Summary:                      secrets.NewPostgresIAMPostureSummaryStoreWithReadStore(store),
		VaultInventory:               secrets.NewPostgresVaultInventoryStoreWithReadStore(store),
		GrantPosture:                 query.NewGraphSecretsIAMGrantPostureStore(graph),
	}
}

// wiredWorkItemHandler mirrors the WorkItemHandler literal in serve_router.go.
func wiredWorkItemHandler(store db.ReadStore) *workitem.Handler {
	return &workitem.Handler{
		Evidence:  workitem.NewPostgresEvidenceStoreWithReadStore(store),
		ReadModel: workitem.NewPostgresReadModelStoreWithReadStore(store),
	}
}
