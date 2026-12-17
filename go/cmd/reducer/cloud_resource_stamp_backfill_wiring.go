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

// cloudResourceStampBackfillRunnerFor builds the runner that records the
// #12438 owner-stamp backfill marker. The reducer owns it for the same
// reason it owns the infra inventory backfill: the marker is what lets
// summary readers leave the legacy fact-join query, and every maintenance
// replica may run it because each stamp page is idempotent and the marker
// insert is ON CONFLICT DO NOTHING. There is no disable switch beyond the
// maintenance lane itself.
func cloudResourceStampBackfillRunnerFor(
	database db.ExecQueryer,
	logger *slog.Logger,
	gate ownerstore.MaintenanceGate,
) *cloudowner.StampBackfillRunner {
	return &cloudowner.StampBackfillRunner{
		Backfiller: postgresCloudResourceStampBackfiller{database: database, logger: logger, gate: gate},
		Logger:     logger,
		Clock:      clock.System(),
	}
}

// postgresCloudResourceStampBackfiller adapts
// ownerstore.RunStampBackfillBackground to the maintenance runner's port.
// The background loop retries a failed attempt with a doubling backoff and
// logs each failure with the legacy-query consequence.
type postgresCloudResourceStampBackfiller struct {
	database db.ExecQueryer
	logger   *slog.Logger
	gate     ownerstore.MaintenanceGate
}

// BackfillCloudResourceStamps runs the stamp backfill for the life of
// ctx: the first successful pass records the marker, and marker-present
// repair passes repeat on the background loop's repair interval.
func (b postgresCloudResourceStampBackfiller) BackfillCloudResourceStamps(ctx context.Context) error {
	return ownerstore.RunStampBackfillBackground(ctx, b.database, ownerstore.StampBackfillBackgroundOptions{
		Logger: b.logger,
		Gate:   b.gate,
	})
}
