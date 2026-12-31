// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// StartConfigStateDriftCatchUpSweeper launches the config_state_drift
// catch-up sweep (issue #5593 P1-1) as a best-effort background loop bound to
// ctx, mirroring StartSearchDocumentSweeper's shape exactly. It periodically
// re-enqueues one config_state_drift reducer intent per active
// state_snapshot:* scope, converging any generation the ingester's runtime
// delta-trigger (ProjectorQueue.ConfigStateDriftTrigger) failed to enqueue --
// a best-effort, un-retried call by design -- within a small bounded
// interval instead of waiting for a new terraform apply or an
// operator-initiated bootstrap-index re-run. See
// projector.ConfigStateDriftCatchUpSweeper's doc comment for why this is safe
// to run forever and is NOT the redrive mechanism issue #5593's review
// history removed.
//
// Enqueue is idempotent (ON CONFLICT DO NOTHING by domain+scope_id+
// generation_id), so the sweeper needs no lease and concurrent reducer
// replicas converge on the same inserts.
func StartConfigStateDriftCatchUpSweeper(ctx context.Context, db *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger, gate projector.MaintenanceGate) {
	sweeper := newConfigStateDriftCatchUpSweeper(db, instruments, logger, gate)
	go func() {
		if err := sweeper.Run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("config state drift catch-up sweeper stopped", "error", err)
		}
	}()
}

// newConfigStateDriftCatchUpSweeper builds the catch-up sweeper
// StartConfigStateDriftCatchUpSweeper runs: the state_snapshot lister plus
// the shared reducer intent queue, and (#12248 Wave 2A) the pending repo
// reopen drainer retrying failed KindRepository reopen triggers the
// ingester's Ack-time hook recorded. The drainer's trigger reuses the same
// intent queue the sweep enqueues through, so retries observe the same
// admission path as every other config_state_drift intent this process
// writes.
func newConfigStateDriftCatchUpSweeper(db *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger, gate projector.MaintenanceGate) *projector.ConfigStateDriftCatchUpSweeper {
	execQ := postgres.SQLDB{DB: db}
	intents := reducerqueue.NewReducerQueue(execQ, "reducer-config-state-drift-catchup-sweeper", time.Minute)
	return &projector.ConfigStateDriftCatchUpSweeper{
		Active:  pgingestion.NewIngestionStore(execQ),
		Intents: intents,
		PendingRepoReopens: pgingestion.RepoReopenPendingDrainer{
			Database: execQ,
			Trigger: clouddrift.ConfigStateDriftRuntimeTrigger{
				Queue:       intents,
				DB:          execQ,
				Instruments: instruments,
				Caller:      pgtfstate.TerraformBackendCallerReducer,
			},
			Instruments: instruments,
		},
		Instruments: instruments,
		Logger:      logger,
		Gate:        gate,
	}
}
