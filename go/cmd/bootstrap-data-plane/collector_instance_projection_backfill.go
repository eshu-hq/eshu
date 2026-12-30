// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"

	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// collectorInstanceProjectionBackfillFn is the owner-role collector_instances
// projection backfill (#11755) that run executes right after the Postgres
// schema applies.
type collectorInstanceProjectionBackfillFn func(context.Context, bootstrapExecutor, *slog.Logger) error

// runOptions holds the optional steps run injects around the fixed bootstrap
// phases. The zero value runs none, so test fakes that script the Postgres
// query order see only the schema and graph-marker reads.
type runOptions struct {
	projectionBackfill collectorInstanceProjectionBackfillFn
}

// runOption configures run.
type runOption func(*runOptions)

// withProjectionBackfill makes run call fn on the bootstrap database right
// after the Postgres schema applies and before any graph work.
func withProjectionBackfill(fn collectorInstanceProjectionBackfillFn) runOption {
	return func(options *runOptions) { options.projectionBackfill = fn }
}

// productionRunOptions is the option set main passes to run.
func productionRunOptions() []runOption {
	return []runOption{withProjectionBackfill(backfillCollectorInstanceProjections)}
}

// applyPostgresAndProjectionBackfill applies the Postgres schema and, when a
// projection backfill option is configured, projects the legacy
// collector_instances rows the migration 254 fence hides from every contracted
// coordinator. The bootstrap role owns the fenced table, so the same sweep the
// coordinator runs succeeds here.
func applyPostgresAndProjectionBackfill(
	ctx context.Context,
	database bootstrapExecutor,
	applyPgFn applyPostgresFn,
	logger *slog.Logger,
	opts ...runOption,
) error {
	var options runOptions
	for _, opt := range opts {
		opt(&options)
	}
	if err := applyPgFn(ctx, database); err != nil {
		return err
	}
	logger.Info("postgres schema applied", telemetry.EventAttr("bootstrap.postgres.applied"))
	if options.projectionBackfill != nil {
		return options.projectionBackfill(ctx, database, logger)
	}
	return nil
}

// backfillCollectorInstanceProjections projects every collector_instances row
// that is not current, over the bootstrap connection. PostgresWorkloadBootstrap
// is the schema owner, so the migration 254 public-advisory fence admits its
// writes; a non-owner role leaves suppressed rows and the backfill returns
// *workflowcontrol.CollectorInstanceProjectionBackfillSuppressedError, so the run
// exits non-zero. A rerun over current rows is a one-read no-op.
func backfillCollectorInstanceProjections(ctx context.Context, database bootstrapExecutor, logger *slog.Logger) error {
	_, err := workflowcontrol.BackfillCollectorInstanceProjections(ctx, database, logger)
	return err
}
