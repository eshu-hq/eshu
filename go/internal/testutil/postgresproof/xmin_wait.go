// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// XminWaitTimeout bounds WaitClearXmin. Ten seconds leaves room for a
// post-migration autovacuum worker on pg_catalog tables to finish while
// staying well inside a live proof's minutes-long context.
const XminWaitTimeout = 10 * time.Second

// xminPollInterval is the pause between pg_stat_activity polls in WaitClearXmin.
const xminPollInterval = 25 * time.Millisecond

const (
	// xminReadStatsPrivilegeQuery verifies the proof role can see other
	// sessions' pg_stat_activity columns before WaitClearXmin polls.
	xminReadStatsPrivilegeQuery = `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'member')`

	// xminHoldersQuery counts same-database sessions that hold a backend_xmin
	// snapshot plus any attached autovacuum worker even while its backend_xmin
	// is briefly NULL between tables.
	xminHoldersQuery = `
SELECT count(*)
FROM pg_stat_activity
WHERE pid <> pg_backend_pid()
  AND datname = current_database()
  AND (backend_xmin IS NOT NULL OR backend_type = 'autovacuum worker')`
)

// xminProbe splits the database queries of WaitClearXmin so the wait loop and
// privilege guard are testable without a server.
type xminProbe struct {
	canReadStats  func(context.Context) (bool, error)
	activeHolders func(context.Context) (int, error)
	report        func(context.Context) string
}

// WaitClearXmin waits until no other backend in the current database holds a
// backend_xmin snapshot and no autovacuum worker remains attached to the
// current database, bounded by XminWaitTimeout. Waiting on autovacuum workers
// even when backend_xmin is briefly NULL between tables stops an in-flight
// worker from resuming mid-proof and pinning OldestXmin.
//
// PostgreSQL restricts other sessions' pg_stat_activity columns to superusers
// and members of pg_read_all_stats; WaitClearXmin verifies that membership
// before polling and fails t loudly otherwise so an unprivileged proof role
// cannot silently observe zero active holders. On timeout, query failure, or
// cancellation it fails t with the same-database horizon-holder report.
func WaitClearXmin(ctx context.Context, t testing.TB, db *sql.DB) {
	t.Helper()
	probe := xminProbe{
		canReadStats: func(ctx context.Context) (bool, error) {
			var ok bool
			if err := db.QueryRowContext(ctx, xminReadStatsPrivilegeQuery).Scan(&ok); err != nil {
				return false, fmt.Errorf("check pg_read_all_stats privilege: %w", err)
			}
			return ok, nil
		},
		activeHolders: func(ctx context.Context) (int, error) {
			var active int
			if err := db.QueryRowContext(ctx, xminHoldersQuery).Scan(&active); err != nil {
				return 0, fmt.Errorf("query pg_stat_activity backend_xmin: %w", err)
			}
			return active, nil
		},
		report: func(ctx context.Context) string {
			diagCtx, cancel := diagnosticsContext(ctx)
			defer cancel()
			return formatHorizonHoldersReport(readHorizonHolders(diagCtx, db))
		},
	}
	if err := waitClearXmin(ctx, probe, XminWaitTimeout, xminPollInterval); err != nil {
		t.Fatalf("%v", err)
	}
}

func waitClearXmin(ctx context.Context, probe xminProbe, timeout, interval time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ended := func(lastErr error) error {
		if cause := ctx.Err(); cause != nil {
			return fmt.Errorf("xmin wait cancelled: %w\n%s", cause, probe.report(ctx))
		}
		if lastErr != nil {
			return fmt.Errorf("same-database backend_xmin or autovacuum worker still active after %s; last attempt: %w\n%s",
				timeout, lastErr, probe.report(ctx))
		}
		return fmt.Errorf("same-database backend_xmin or autovacuum worker still active after %s\n%s",
			timeout, probe.report(ctx))
	}
	if waitCtx.Err() != nil {
		return ended(nil)
	}
	canRead, err := probe.canReadStats(waitCtx)
	if err != nil {
		if waitCtx.Err() != nil {
			return ended(err)
		}
		return fmt.Errorf("xmin wait: %w\n%s", err, probe.report(ctx))
	}
	if !canRead {
		return fmt.Errorf("xmin wait: current_user lacks pg_read_all_stats privilege to observe other sessions in pg_stat_activity")
	}
	for waitCtx.Err() == nil {
		active, err := probe.activeHolders(waitCtx)
		switch {
		case err == nil && active == 0:
			return nil
		case err == nil:
			select {
			case <-waitCtx.Done():
			case <-time.After(interval):
			}
		case waitCtx.Err() == nil:
			return fmt.Errorf("xmin wait: %w\n%s", err, probe.report(ctx))
		default:
			return ended(err)
		}
	}
	return ended(nil)
}
