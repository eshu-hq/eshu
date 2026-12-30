// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	containerimageretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// StartReducerStaleGenerationSweeper launches the periodic
// stale-generation sweep (#10863) as a best-effort background loop bound
// to ctx, mirroring StartSearchDocumentSweeper's shape. The sweep
// terminalizes unleased older-generation reducer rows out of band; the
// claims that used to run it inline now only fence those rows read-only
// at hand-out, so a stopped or slow sweeper never blocks or corrupts
// claiming — stale rows simply stay pending (and fenced) until the next
// pass. The statement is bounded and SKIP LOCKED, so every replica runs
// one without a lease.
func StartReducerStaleGenerationSweeper(ctx context.Context, db *sql.DB, instruments *telemetry.Instruments, logger *slog.Logger) {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, "reducer-stale-generation-sweeper", time.Minute)
	queue.Instruments = instruments
	sweeper := reducerqueue.ReducerStaleGenerationSweeper{Queue: queue, Logger: logger}
	go func() {
		if err := sweeper.Run(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("reducer stale-generation sweeper stopped", "error", err)
		}
	}()
}

// containerImageSupportRetentionSweeper adapts the container-image support
// retention census and sweep to the retention runner's contract (#12152).
type containerImageSupportRetentionSweeper struct {
	database db.Beginner
	logger   *slog.Logger
	tracer   trace.Tracer
}

func (s containerImageSupportRetentionSweeper) SweepContainerImageSupports(
	ctx context.Context,
	request retention.ContainerImageSupportSweepRequest,
) (retention.ContainerImageSupportSweepResult, error) {
	opts := containerimageretention.Options{
		Deletes:     request.Deletes,
		RowCap:      request.RowCap,
		GraceWindow: request.GraceWindow,
		Logger:      s.logger,
		Tracer:      s.tracer,
	}
	if request.Deadline > 0 {
		opts.Deadline = time.Now().Add(request.Deadline)
	}
	sweep, err := containerimageretention.Sweep(ctx, s.database, opts)
	return retention.ContainerImageSupportSweepResult{
		UnreferencedSets: sweep.Census.UnreferencedSets,
		CensusSucceeded:  sweep.CensusSucceeded,
		CensusSaturated:  sweep.Census.Saturated,
		RowsSwept:        sweep.RowsSwept,
		SetsSwept:        sweep.SetsSwept,
		Skipped:          sweep.Skipped,
		Batches:          sweep.Batches,
		Capped:           sweep.Capped,
		CensusDuration:   sweep.Census.Duration,
		SweepDuration:    sweep.SweepDuration,
	}, err
}
