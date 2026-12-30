// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func init() {
	pgshared.NewReducerBatchEnqueuer = func(database db.ExecQueryer, leaseOwner string) pgshared.ReducerBatchEnqueuer {
		return NewReducerQueue(database, leaseOwner, 0)
	}
	pgshared.NonCountingFailureClasses = NonCountingReducerRetryFailureClasses()
}

// EnqueueReducerBatch admits one batch of reducer intents through the
// queue's batch insert. It is the exported seam the fanout leaf's holder
// reopen reaches through pgshared.
func (q ReducerQueue) EnqueueReducerBatch(
	ctx context.Context,
	batch []projectorcontract.ReducerIntent[reducercontract.Domain],
	now time.Time,
) (int64, error) {
	return q.enqueueReducerBatch(ctx, batch, now)
}

// ListScopedSupplyChainImpactFindingPackages loads the finding-row package
// and advisory seeds of one (scope, generation) for stamped CVEs through
// the evidence leaf.
func (s FactStore) ListScopedSupplyChainImpactFindingPackages(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) ([]contractsupply.ScopedFindingPackage, error) {
	return evidence.ListScopedSupplyChainImpactFindingPackages(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// HasOutOfStampActiveSupplyChainImpactRows reports whether one (scope,
// generation) holds an active finding row outside a stamped CVE set
// through the evidence leaf.
func (s FactStore) HasOutOfStampActiveSupplyChainImpactRows(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) (bool, error) {
	return evidence.HasOutOfStampActiveSupplyChainImpactRows(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// HasLinkedOutOfStampActiveSupplyChainImpactRows reports whether one
// (scope, generation) holds an active linked finding row outside a stamped
// CVE set through the evidence leaf.
func (s FactStore) HasLinkedOutOfStampActiveSupplyChainImpactRows(
	ctx context.Context,
	scopeID string,
	generationID string,
	cveIDs []string,
) (bool, error) {
	return evidence.HasLinkedOutOfStampActiveSupplyChainImpactRows(ctx, s.database, s.instruments, scopeID, generationID, cveIDs)
}

// The production store provides the active-generation dead-letter readings.
var _ telemetry.SupplyChainImpactDeadLetterObserver = (*QueueObserverStore)(nil)

// SupplyChainImpactActiveDeadLetters returns the active-generation
// supply_chain_impact dead letters by failure class through the evidence
// leaf. It implements telemetry.SupplyChainImpactDeadLetterObserver.
func (s *QueueObserverStore) SupplyChainImpactActiveDeadLetters(ctx context.Context) ([]telemetry.SupplyChainImpactDeadLetterCount, error) {
	return evidence.SupplyChainImpactActiveDeadLetters(ctx, s.queryer)
}

// classifyFactWriteStopped classifies a statement error on the writer
// transaction and counts the refusal once through the evidence leaf.
func (t supplyChainImpactTx) classifyFactWriteStopped(ctx context.Context, err error) error {
	return evidence.ClassifyFactWriteStopped(ctx, t.instruments, err)
}

// wireAuthorizedLoaderSeams sets the root fact-store seams the evidence
// loader runs its expansions through.
func wireAuthorizedLoaderSeams(loader *AuthorizedSupplyChainImpactEvidenceLoader) *AuthorizedSupplyChainImpactEvidenceLoader {
	if loader == nil {
		return nil
	}
	loader.FactStoreFactory = func(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger, lsnReader db.LSNFencedReader) factload.FactLoader[facts.Envelope] {
		return NewFactStore(database).WithInstruments(instruments).WithLogger(logger).WithLSNFencedReader(lsnReader)
	}
	loader.WithSnapshot = func(ctx context.Context, store factload.FactLoader[facts.Envelope], run func(factload.FactLoader[facts.Envelope]) error) error {
		factStore, ok := store.(*FactStore)
		if !ok {
			return fmt.Errorf("authorized impact snapshot fact store is unavailable")
		}
		return factStore.WithSupplyChainImpactSnapshot(ctx, run)
	}
	loader.SnapshotDatabase = func(store factload.FactLoader[facts.Envelope]) db.ExecQueryer {
		factStore, ok := store.(*FactStore)
		if !ok {
			return nil
		}
		return factStore.database
	}
	return loader
}

// NewAuthorizedSupplyChainImpactEvidenceLoader constructs the protected
// impact loader through the evidence leaf, wired to this package's fact
// store. A database without a repeatable-read snapshot capability cannot
// produce a complete result and is rejected at wiring time.
func NewAuthorizedSupplyChainImpactEvidenceLoader(database db.ExecQueryer) *AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoader(database))
}

// NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry constructs
// the protected impact loader whose fact store, on both the disengaged
// and the snapshot path, carries instruments and logger.
func NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(database, instruments, logger))
}
