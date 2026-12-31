// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// EvidenceStore persists relationship evidence facts for a generation. It is
// the seam through which the deferred-backfill engine reaches the relationship
// evidence table without importing the parent postgres package (which would be
// an import cycle): the root IngestionStore supplies a constructor that wraps
// its own relationship store, and every engine write goes through this
// interface. *postgres.RelationshipStore satisfies it.
type EvidenceStore interface {
	UpsertEvidenceFacts(ctx context.Context, generationID string, evidence []relationships.EvidenceFact) error
	UpsertEvidenceFactsCounted(ctx context.Context, generationID string, evidence []relationships.EvidenceFact) (int64, error)
	// RetractTerraformRemoteStateEvidence deletes the TERRAFORM_REMOTE_STATE
	// READS_CONFIG_FROM rows sourced at sourceRepoID under generationID that
	// are not in keep, and returns the rows deleted (issue #12724). keep is
	// matched by the same content-addressed evidence_id the upsert writes, so
	// a pass that keeps every row deletes nothing.
	RetractTerraformRemoteStateEvidence(ctx context.Context, generationID, sourceRepoID string, keep []relationships.EvidenceFact) (int64, error)
	// RetractTerraformModuleSourceEvidence deletes TERRAFORM_MODULE_SOURCE
	// USES_MODULE rows sourced at sourceRepoID under generationID that are not
	// in keep, and returns the rows deleted (issue #13678). Called only for
	// partitions whose source facts were loaded in full in this pass.
	RetractTerraformModuleSourceEvidence(ctx context.Context, generationID, sourceRepoID string, keep []relationships.EvidenceFact) (int64, error)
}

// PhaseStore publishes graph-projection phase rows. It is the seam through
// which the fan-in publication reaches the phase table without importing the
// parent postgres package: the root seam supplies a constructor that wraps its
// own graph-projection phase store. *phase.GraphProjectionPhaseStateStore
// satisfies it.
type PhaseStore interface {
	PublishGraphProjectionPhases(ctx context.Context, rows []phasecontract.PhaseState) error
}

// PostCommitHook is an optional PhaseStore extension (#11624): a store that
// held side effects until its transaction committed implements it, and the
// engine calls AfterCommit exactly once after a successful Commit. It is never
// called for a rolled-back transaction, which is how the store's deferred
// requeue counts are dropped. *phase.GraphProjectionPhaseStateStore
// satisfies it.
type PostCommitHook interface {
	AfterCommit(ctx context.Context)
}

// CatalogLoader loads the deduplicated repository identity catalog plus each
// kept entry's observed_at. It is the seam through which the engine reaches
// the root catalog loader without importing the parent postgres package: the
// root seam supplies loadRepositoryCatalog. The observed-at map is the shared
// cache's freshness key; engine passes that only read the entries may ignore
// it.
type CatalogLoader func(ctx context.Context, queryer db.Queryer) ([]relationships.CatalogEntry, map[string]time.Time, error)

// Store carries the durable handles and operator configuration the
// deferred-backfill engine needs. It mirrors the IngestionStore fields the
// engine used before the extraction (issue #7794): the database handle, the
// transaction beginner, the per-batch repository count and worker count
// overrides, the clock, the logger, and the instruments. The zero value is
// usable for pure reads; a nil Beginner fails batch writes the same way a
// store built without one always did.
//
// The root IngestionStore builds a Store through its backfill seam, supplying
// the catalog loader and the evidence-store constructor beside the shared
// handles, so the engine never imports the parent package. Tests build a
// Store directly over fake handles.
type Store struct {
	DB               db.ExecQueryer
	Beginner         db.Beginner
	BatchSize        int
	Workers          int
	Now              func() time.Time
	Logger           *slog.Logger
	Instruments      *telemetry.Instruments
	LoadCatalog      CatalogLoader
	NewEvidenceStore func(tx db.Transaction) EvidenceStore
	NewPhaseStore    func(tx db.Transaction) PhaseStore
	// WakePhaseWaitsAfterCommit, when set, runs after a readiness
	// publication transaction commits, with the rows it published (#11104).
	// The root seam wires the post-commit exact-phase re-wake here, which
	// reopens a waiter that parked inside the publisher's open window. It
	// returns nothing: a failure is the root's to log and meter, because
	// the publication already committed.
	WakePhaseWaitsAfterCommit func(ctx context.Context, rows []phasecontract.PhaseState)
	// RecordReopenOwed, when set, durably records that partitions owe a
	// maintenance reopen replay (#11728 F2). The whole pass calls it on the
	// autocommit DB handle before the fan-in publishes any memo row, with
	// every contributing partition whose evidence this pass may have
	// changed, and on each evidence batch transaction, as its last statement,
	// with the partitions that batch inserted rows under. An error fails the
	// pass before the fan-in starts (or rolls the batch back). The root
	// RunDeferredRelationshipMaintenance sets it, and so does the root
	// targeted store (#11728 family 1b), whose pass calls site A
	// (RecordReopenOwedBeforeFanIn) itself before its memo publish.
	// bootstrap-index has no owed-set consumer and leaves it nil, which
	// records nothing.
	RecordReopenOwed func(ctx context.Context, database db.ExecQueryer, partitions []ScopeGenerationPartition) error
	// LoadTerraformRemoteState loads the canonical terraform_remote_state
	// index both maintenance passes resolve after activation (issue
	// #12701). It is required: a nil loader fails the pass with
	// ErrTerraformRemoteStateLoaderRequired rather than publishing readiness
	// without remote-state evidence. The root seam wires the tfstate
	// canonical backend adapter.
	LoadTerraformRemoteState TerraformRemoteStateLoader
	// remoteStateRetraction is the pass's terraform_remote_state retraction
	// plan (#12724), set through WithTerraformRemoteStateRetraction. Nil
	// retracts nothing.
	remoteStateRetraction TerraformRemoteStateRetraction
	// remoteStateRetractionInstruments records the retraction counter. It is
	// separate from Instruments because the partition-scoped pass runs this
	// Store with nil Instruments and passes its own.
	remoteStateRetractionInstruments *telemetry.Instruments
	// moduleSourceRetraction is the set of partitions whose full source facts
	// were loaded in this pass and are eligible for TERRAFORM_MODULE_SOURCE
	// stale-row retraction (#13678). Nil retracts nothing.
	moduleSourceRetraction TerraformModuleSourceRetraction
	// moduleSourceRetractionInstruments records the module-source retraction
	// counter on both the whole and targeted passes.
	moduleSourceRetractionInstruments *telemetry.Instruments
}

// NewStore builds a Store over database, adopting the transaction beginner
// when the handle offers one, exactly like NewIngestionStore. Callers that
// need catalog loads or evidence writes set LoadCatalog, NewEvidenceStore,
// and NewPhaseStore. A nil LoadCatalog is not an error: the pass runs with
// an empty catalog, so the anchor-scoped load finds nothing and the pass is
// vacuous. A nil evidence or phase constructor fails the write paths fast,
// the same as a store built without a database.
func NewStore(database db.ExecQueryer) Store {
	store := Store{DB: database}
	if beginner, ok := database.(db.Beginner); ok {
		store.Beginner = beginner
	}
	return store
}

// now reports the store clock, defaulting to the wall clock when unset.
func (s Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
