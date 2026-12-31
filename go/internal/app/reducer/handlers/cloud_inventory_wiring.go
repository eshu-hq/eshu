// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// CloudInventoryAdmissionWiring builds the production adapters for the shared
// multi-cloud inventory admission domain (issues #1997, #1998, #12219).
//
// The evidence loader reads the three provider inventory source fact kinds
// (aws_resource, gcp_cloud_resource, azure_cloud_resource) for one scope
// generation, enriches observed records with active terraform_state_resource
// matches (IncludeTerraformStateEvidence) and owning config-repo declarations
// (ConfigResolver / OverlaidConfig via driftOverlay) so management_origin
// folds declared > applied > observed, and maps each into the shared admission
// record shape. The writer
// upserts one canonical reducer_cloud_resource_identity row per resolved
// cloud_resource_uid, idempotent by a deterministic fact id so retries and
// concurrent workers converge instead of duplicating canonical truth. The
// generation check supersedes a stale scan before any load or write so a
// superseded admission never publishes canonical rows.
// Resource-change evidence is wired as additive freshness only: it decorates an
// already-admitted canonical resource and cannot create resources or finalize
// tombstones.
//
// The adapters are returned together because the reducer registry only registers
// DomainCloudInventoryAdmission when both the loader and writer are non-nil;
// keeping the wiring in one helper keeps that contract obvious and keeps the
// reducer command entrypoint under the package size budget.
func CloudInventoryAdmissionWiring(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (
	cloudevidence.PostgresCloudInventoryEvidenceLoader,
	inventory.CloudInventoryAdmissionWriter,
	engine.GenerationFreshnessCheck,
	inventory.CloudTagEvidenceLoader,
	inventory.CloudIdentityPolicyEvidenceLoader,
	inventory.CloudResourceChangeEvidenceLoader,
) {
	driftOverlay := clouddrift.TerraformDriftOverlay{
		DB:          database,
		Instruments: instruments,
		Logger:      logger,
		Caller:      pgtfstate.TerraformBackendCallerReducer,
	}
	loader := cloudevidence.PostgresCloudInventoryEvidenceLoader{
		DB:                            database,
		IncludeTerraformStateEvidence: true,
		ConfigResolver:                tfstatebackend.NewResolver(driftOverlay),
		OverlaidConfig:                driftOverlay.LoadDriftConfig,
		Logger:                        logger,
	}
	writer := inventory.PostgresCloudInventoryAdmissionWriter{DB: database}
	generationCheck := pgingestion.NewGenerationFreshnessCheck(database)
	// Tag-evidence loader attaches azure_tag_observation fingerprints onto the
	// canonical resource sharing their uid (#2192). It is additive: a nil loader
	// would leave the AWS/GCP resource path unchanged.
	tagEvidenceLoader := cloudevidence.PostgresCloudTagEvidenceLoader{
		DB:     database,
		Logger: logger,
	}
	identityPolicyEvidenceLoader := cloudevidence.PostgresCloudIdentityPolicyEvidenceLoader{
		DB:     database,
		Logger: logger,
	}
	resourceChangeEvidenceLoader := cloudevidence.PostgresCloudResourceChangeEvidenceLoader{
		DB:     database,
		Logger: logger,
	}
	return loader, writer, generationCheck, tagEvidenceLoader, identityPolicyEvidenceLoader, resourceChangeEvidenceLoader
}

// TerraformStateCrossStackLookupFor builds the Postgres cross-stack Terraform
// state lookup wired with backend resolution and drift overlay.
func TerraformStateCrossStackLookupFor(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) tfstatecloud.CrossStackLookup {
	store := pgtfstate.NewCrossStackStore(database)
	driftOverlay := clouddrift.TerraformDriftOverlay{
		DB:          database,
		Instruments: instruments,
		Logger:      logger,
		Caller:      pgtfstate.TerraformBackendCallerReducer,
	}
	store.BackendResolver = tfstatebackend.NewResolver(driftOverlay)
	store.DriftLoader.OverlaidConfig = driftOverlay.LoadDriftConfig
	store.DriftLoader.Instruments = instruments
	store.DriftLoader.Logger = logger
	store.Instruments = instruments
	store.Logger = logger
	return store
}
