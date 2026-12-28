// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Shared election for the supply-chain Stage-2 loops (#12921). The
// completed one-shot fills (stable-key fill, key-presence fill, standalone
// v1 owner-scope fill) are deleted; the live dirty-trigger consumer, the
// Stage 2B-1 asset-index backfill, and the cutover-gated legacy retraction
// sweep remain and elect through this helper.

const (
	supportsBackfillAdvisoryLockClass = 5319
	supportsBackfillUnlockTimeout     = 5 * time.Second
	supportsBackfillFastPoll          = 500 * time.Millisecond

	defaultRetractMaxReplayLag = 60 * time.Second
	defaultRetractMinFreeDiskB = int64(0)
)

// withAdvisoryLeadership holds a session advisory lock on a dedicated
// connection while fn runs.
func withAdvisoryLeadership(ctx context.Context, database *sql.DB, lockClass, lockID int, fn func(context.Context) error) (ran bool, err error) {
	conn, err := database.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("open supports backfill lock connection: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()

	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1, $2)",
		lockClass, lockID).Scan(&locked); err != nil {
		// The server may have granted the lock before the response failed, so
		// discard this session rather than return an uncertain lock to the pool.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return false, fmt.Errorf("acquire supports backfill lock: %w", err)
	}
	if !locked {
		return false, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), supportsBackfillUnlockTimeout)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1, $2)",
			lockClass, lockID).Scan(&unlocked)
		if unlockErr != nil || !unlocked {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			if unlockErr != nil {
				err = errors.Join(err, fmt.Errorf("release supports backfill lock: %w", unlockErr))
			} else {
				err = errors.Join(err, errors.New("release supports backfill lock: session did not hold lock"))
			}
		}
	}()
	return true, fn(ctx)
}

// StartSupplyChainImpactStage2Loops starts the live Stage-2 loops: the
// asset-index backfill, the asset dirty-trigger consumer and, when cutover
// is enabled, the legacy vuln-intel retraction sweep.
func StartSupplyChainImpactStage2Loops(
	ctx context.Context,
	consumerAllowed bool,
	getenv func(string) string,
	db *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	waitAssetIndexBackfill := startAssetIndexBackfillIfEnabled(ctx, consumerAllowed, getenv, db, instruments, logger)
	waitAssetDirtyTriggerConsumer := startAssetDirtyTriggerConsumerIfEnabled(ctx, consumerAllowed, getenv, db, instruments, logger)
	waitLegacyVulnIntelRetract := startLegacyVulnIntelRetractIfCutoverEnabled(ctx, consumerAllowed, getenv, db, instruments, logger)
	return func() {
		waitAssetDirtyTriggerConsumer()
		waitLegacyVulnIntelRetract()
		waitAssetIndexBackfill()
	}
}
