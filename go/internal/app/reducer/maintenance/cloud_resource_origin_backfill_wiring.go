// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/cloudowner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// CloudResourceOriginBackfillRunnerFor builds the runner that records the
// #12444 origin-inputs materializer marker (and runs the #12976 allowlisted-
// attributes backfill alongside it). Every maintenance replica may run it
// because each page upsert is idempotent and the marker insert is ON CONFLICT.
// There is no disable switch beyond the maintenance lane itself.
func CloudResourceOriginBackfillRunnerFor(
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

// MaterializeCloudResourceOrigins runs the #12444 origin materializer and the
// #12976 allowlisted-attributes backfill concurrently for the life of ctx:
// each records its marker on its first successful pass and repeats post-marker
// repair passes on the background loop's interval.
func (b postgresCloudResourceOriginBackfiller) MaterializeCloudResourceOrigins(ctx context.Context) error {
	var (
		wg        sync.WaitGroup
		originErr error
		attrsErr  error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		originErr = ownerstore.RunOriginBackfillBackground(ctx, b.database, ownerstore.OriginBackfillBackgroundOptions{
			Logger: b.logger,
			Gate:   b.gate,
		})
	}()
	go func() {
		defer wg.Done()
		attrsErr = ownerstore.RunAttributesBackfillBackground(ctx, b.database, ownerstore.AttributesBackfillBackgroundOptions{
			Logger: b.logger,
			Gate:   b.gate,
		})
	}()
	wg.Wait()
	return errors.Join(originErr, attrsErr)
}
