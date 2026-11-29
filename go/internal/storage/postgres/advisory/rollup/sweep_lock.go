// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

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

const (
	sweepLockKeepAliveInterval = 30 * time.Second
	sweepLockUnlockTimeout     = 2 * time.Second
)

type dedicatedConner interface {
	Conn(context.Context) (*sql.Conn, error)
}

// acquireSweepFlightLock acquires the session-scoped Postgres advisory lock
// RollupSweepFlightLockKey on a dedicated pooled *sql.Conn so at most one full
// sweep can execute across the cluster even if the outer partition lease
// expires. It returns a derived lockCtx that cancels immediately with a
// descriptive cause error if the pinned connection's keep-alive fails. If
// unlocking fails on release, the connection is poisoned with driver.ErrBadConn
// so the backend closes and releases the lock immediately instead of returning
// a locked session to the pool.
func (s *Store) acquireSweepFlightLock(ctx context.Context) (lockCtx context.Context, release func(), locked bool, err error) {
	conner, ok := s.DB.(dedicatedConner)
	if !ok {
		return nil, nil, false, fmt.Errorf("advisory catalog rollup database %T does not support dedicated connections for sweep-flight lock", s.DB)
	}
	conn, err := conner.Conn(ctx)
	if err != nil {
		return nil, nil, false, fmt.Errorf("open sweep-flight lock connection: %w", err)
	}
	if err := conn.QueryRowContext(
		ctx,
		`SELECT pg_try_advisory_lock(hashtext($1))`,
		RollupSweepFlightLockKey,
	).Scan(&locked); err != nil {
		discardSweepConn(conn)
		return nil, nil, false, fmt.Errorf("acquire rollup sweep-flight advisory lock: %w", err)
	}
	if !locked {
		_ = conn.Close()
		return nil, nil, false, nil
	}

	lockCtx, cancelLock := context.WithCancelCause(ctx)
	keepAliveCtx, stopKeepAlive := context.WithCancel(context.Background())
	keepAliveDone := make(chan struct{})
	interval := s.sweepLockKeepAliveInterval()
	go func() {
		defer close(keepAliveDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-keepAliveCtx.Done():
				return
			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(keepAliveCtx, sweepLockUnlockTimeout)
				_, pingErr := conn.ExecContext(pingCtx, `SELECT 1`)
				cancel()
				if pingErr != nil {
					if keepAliveCtx.Err() != nil {
						return
					}
					cause := fmt.Errorf("advisory catalog rollup sweep-flight lock keep-alive failed: %w", pingErr)
					s.logger().Error(
						"advisory catalog rollup sweep-flight lock keep-alive failed; canceling active sweep",
						telemetry.PhaseAttr(telemetry.PhaseReduction),
						slog.String("lock_key", RollupSweepFlightLockKey),
						slog.Any("error", pingErr),
					)
					cancelLock(cause)
					return
				}
			}
		}
	}()

	release = func() {
		stopKeepAlive()
		<-keepAliveDone
		cancelLock(nil)
		unlockCtx, cancel := context.WithTimeout(context.Background(), sweepLockUnlockTimeout)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRowContext(
			unlockCtx,
			`SELECT pg_advisory_unlock(hashtext($1))`,
			RollupSweepFlightLockKey,
		).Scan(&unlocked)
		if unlockErr != nil || !unlocked {
			discardSweepConn(conn)
			return
		}
		_ = conn.Close()
	}
	return lockCtx, release, true, nil
}

func sweepLockLossErr(parentCtx, lockCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if parentCtx.Err() == nil && lockCtx != nil && lockCtx.Err() != nil {
		if cause := context.Cause(lockCtx); cause != nil && !errors.Is(cause, context.Canceled) {
			return fmt.Errorf("%w (%w)", cause, err)
		}
	}
	return err
}

// discardSweepConn poisons the underlying driver connection with ErrBadConn
// before closing so database/sql tears down the Postgres backend instead of
// returning a session that may still hold a session-level advisory lock.
func discardSweepConn(conn *sql.Conn) {
	if conn == nil {
		return
	}
	_ = conn.Raw(func(any) error {
		return driver.ErrBadConn
	})
	_ = conn.Close()
}
