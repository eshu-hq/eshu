// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"log/slog"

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

// wireAuthorizedLoaderSeams sets the registered root fact-store seams the
// evidence loader runs its expansions through.
func wireAuthorizedLoaderSeams(loader *evidence.AuthorizedSupplyChainImpactEvidenceLoader) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	if loader == nil {
		return nil
	}
	seams := pgshared.GetAuthorizedImpactFactStoreSeams()
	loader.FactStoreFactory = seams.FactStoreFactory
	loader.WithSnapshot = seams.WithSnapshot
	loader.SnapshotDatabase = seams.SnapshotDatabase
	return loader
}

// NewAuthorizedSupplyChainImpactEvidenceLoader constructs the protected
// impact loader through supply/evidence, wired to the registered fact-store
// snapshot seams. A database without a repeatable-read snapshot capability
// cannot produce a complete result and is rejected at wiring time.
func NewAuthorizedSupplyChainImpactEvidenceLoader(database db.ExecQueryer) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoader(database))
}

// NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry constructs
// the protected impact loader whose fact store, on both the disengaged
// and the snapshot path, carries instruments and logger.
func NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *evidence.AuthorizedSupplyChainImpactEvidenceLoader {
	return wireAuthorizedLoaderSeams(evidence.NewAuthorizedSupplyChainImpactEvidenceLoaderWithTelemetry(database, instruments, logger))
}
