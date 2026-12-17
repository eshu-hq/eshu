// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/cloudowner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// cloudResourceOriginBackfillRunnerFor builds the runner that records the
// #12444 origin-inputs materializer marker. Every maintenance replica may
// run it because each page upsert is idempotent and the marker insert is
// ON CONFLICT DO NOTHING. There is no disable switch beyond the
// maintenance lane itself.
func cloudResourceOriginBackfillRunnerFor(
	database db.ExecQueryer,
	logger *slog.Logger,
	gate ownerstore.MaintenanceGate,
) *cloudowner.OriginBackfillRunner {
	return &cloudowner.OriginBackfillRunner{
		Backfiller: postgresCloudResourceOriginBackfiller{database: database, logger: logger, gate: gate},
		Logger:     logger,
		Clock:      clock.System(),
	}
}

type postgresCloudResourceOriginBackfiller struct {
	database db.ExecQueryer
	logger   *slog.Logger
	gate     ownerstore.MaintenanceGate
}

// MaterializeCloudResourceOrigins runs the origin materializer for the
// life of ctx: the first successful pass records the marker, and
// marker-present repair passes repeat on the background loop's interval.
func (b postgresCloudResourceOriginBackfiller) MaterializeCloudResourceOrigins(ctx context.Context) error {
	return ownerstore.RunOriginBackfillBackground(ctx, b.database, ownerstore.OriginBackfillBackgroundOptions{
		Logger: b.logger,
		Gate:   b.gate,
	})
}
