// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newBootstrapIngestionStore builds the bootstrap-index collector's
// commit-boundary store with the service's backend-caller label (#10102). It
// is the single construction site buildBootstrapCollector uses, so the
// backfill seam always reports LoadTerraformRemoteStateIndex reads as
// caller=bootstrap-index.
func newBootstrapIngestionStore(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger) pgingestion.IngestionStore {
	committer := pgingestion.NewIngestionStore(database)
	committer.Logger = logger
	committer.Instruments = instruments
	committer.TerraformBackendCaller = pgtfstate.TerraformBackendCallerBootstrapIndex
	return committer
}
