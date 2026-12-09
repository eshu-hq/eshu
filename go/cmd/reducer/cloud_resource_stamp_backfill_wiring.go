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
) *cloudowner.StampBackfillRunner {
	return &cloudowner.StampBackfillRunner{
		Backfiller: postgresCloudResourceStampBackfiller{database: database, logger: logger},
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
}

// BackfillCloudResourceStamps runs the stamp backfill until one pass
// succeeds or ctx ends (boot-only; a marker-present pass still stamps
// post-marker rows, so repair lands on the next boot).
func (b postgresCloudResourceStampBackfiller) BackfillCloudResourceStamps(ctx context.Context) error {
	return ownerstore.RunStampBackfillBackground(ctx, b.database, ownerstore.StampBackfillBackgroundOptions{
		Logger: b.logger,
	})
}
