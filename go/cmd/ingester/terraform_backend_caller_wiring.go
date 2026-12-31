// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newIngesterIngestionStore builds the ingester's commit-boundary store with
// the service's backend-caller label (#10102). It is the single construction
// site buildIngesterCollectorService uses, so the backfill seam always
// reports LoadTerraformRemoteStateIndex reads as caller=ingester.
func newIngesterIngestionStore(database db.ExecQueryer, instruments *telemetry.Instruments, logger *slog.Logger) pgingestion.IngestionStore {
	committer := pgingestion.NewIngestionStore(database)
	committer.Logger = logger
	committer.Instruments = instruments
	committer.TerraformBackendCaller = pgtfstate.TerraformBackendCallerIngester
	return committer
}

// newIngesterConfigStateDriftTrigger builds the ingester projector queue's
// config-state-drift runtime trigger with the service's backend-caller label
// (#10102). It is the single construction site
// buildIngesterProjectorService uses, so the trigger's overlay canonical
// reads report caller=ingester.
func newIngesterConfigStateDriftTrigger(queue runtime.ReducerIntentWriter, database db.ExecQueryer, instruments *telemetry.Instruments) clouddrift.ConfigStateDriftRuntimeTrigger {
	return clouddrift.ConfigStateDriftRuntimeTrigger{
		Queue:       queue,
		DB:          database,
		Instruments: instruments,
		Caller:      pgtfstate.TerraformBackendCallerIngester,
	}
}
