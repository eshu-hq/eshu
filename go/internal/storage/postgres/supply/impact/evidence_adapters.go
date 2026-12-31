// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"log/slog"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func init() {
	pgshared.NewReducerBatchEnqueuer = func(database db.ExecQueryer, leaseOwner string) pgshared.ReducerBatchEnqueuer {
		return reducerqueue.NewReducerQueue(database, leaseOwner, 0)
	}
	pgshared.NonCountingFailureClasses = reducerqueue.NonCountingReducerRetryFailureClasses()
}

// FactStoreSeams binds the root FactStore factory and snapshot hooks that
// NewAuthorizedSupplyChainImpactEvidenceLoader* wires into
// supply/evidence.AuthorizedSupplyChainImpactEvidenceLoader without introducing
// an upward import from supply/impact to storage/postgres.
type FactStoreSeams struct {
	FactStoreFactory func(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger, lsnReader db.LSNFencedReader) factload.FactLoader[facts.Envelope]
	WithSnapshot     func(ctx context.Context, store factload.FactLoader[facts.Envelope], run func(factload.FactLoader[facts.Envelope]) error) error
	SnapshotDatabase func(store factload.FactLoader[facts.Envelope]) db.ExecQueryer
}

func (s FactStoreSeams) complete() bool {
	return s.FactStoreFactory != nil && s.WithSnapshot != nil && s.SnapshotDatabase != nil
}

// wireAuthorizedLoaderSeams installs the explicit fact-store seams the
// evidence loader runs its expansions through, failing closed to nil if any
// required seam is missing.
func wireAuthorizedLoaderSeams(
	loader *evidence.AuthorizedSupplyChainImpactEvidenceLoader,
	seams FactStoreSeams,
) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	if loader == nil || !seams.complete() {
		return nil
	}
	loader.FactStoreFactory = seams.FactStoreFactory
	loader.WithSnapshot = seams.WithSnapshot
	loader.SnapshotDatabase = seams.SnapshotDatabase
	return loader
}

// NewAuthorizedSupplyChainImpactEvidenceLoader constructs the protected
// impact loader through supply/evidence, wired to the supplied fact-store
// snapshot seams. A database without a repeatable-read snapshot capability or
// incomplete seams cannot produce a complete result and is rejected at wiring
// time.
func NewAuthorizedSupplyChainImpactEvidenceLoader(
	database db.ExecQueryer,
	seams FactStoreSeams,
) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoader(database), seams)
}

// NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry constructs
// the protected impact loader whose fact store, on both the disengaged
// and the snapshot path, carries instruments and logger.
func NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(
	database db.ExecQueryer,
	seams FactStoreSeams,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(database, instruments, logger), seams)
}
