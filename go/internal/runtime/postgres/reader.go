// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

var errReaderPermitTimeout = errors.New("guarded reader permit wait timed out")

// readerConnection returns its permit only after database/sql has returned the
// physical connection to the pool. Every guarded read owns exactly one lease.
type readerConnection struct {
	*sql.Conn
	permits                 chan struct{}
	reservation             *readerReservation
	member                  *physicalReaderMember
	snapshotExportQualified bool
	once                    sync.Once
	err                     error
}

func (c *readerConnection) Close() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		if c.reservation != nil {
			c.reservation.ReleaseOne()
		} else if c.permits != nil {
			c.permits <- struct{}{}
		}
	})
	return c.err
}

// Borrow identity statements. The server_version columns ride the same round
// trip as the fence (#7957): every borrow already pays this one statement, so
// the snapshot-export verdict costs no extra query.
const (
	readerIdentitySQL = `SELECT current_setting('default_transaction_read_only'), pg_is_in_recovery(), system_identifier::text, current_database(), current_setting('server_version'), current_setting('server_version_num')::int FROM pg_control_system()`
	memberIdentitySQL = `SELECT current_setting('default_transaction_read_only'), pg_is_in_recovery(), system_identifier::text, current_database(), (extract(epoch from pg_postmaster_start_time())*1000000)::bigint::text, host(inet_server_addr()), current_setting('server_version'), current_setting('server_version_num')::int FROM pg_control_system()`
)

// fenceReaderIdentity runs the borrowed-connection identity and split-brain
// qualification. It compares the connection against the published writer
// lineage and, for explicit member fleets, the member's frozen incarnation and
// addresses, and refreshes the pool or member snapshot-export verdict.
func (a *Access) fenceReaderIdentity(ctx context.Context, conn *sql.Conn, member *physicalReaderMember) (exportQualified bool, err error) {
	started := time.Now()
	// One value holds every scan destination, so the identity scan costs one
	// heap object however many columns it reads. The build number scans into
	// int64, which database/sql assigns without a string round trip.
	var id struct {
		readOnly, systemID, database, incarnation, serverAddress, serverVersion string
		recovery                                                                bool
		serverVersionNum                                                        int64
	}
	if member == nil {
		err = conn.QueryRowContext(ctx, readerIdentitySQL).Scan(&id.readOnly, &id.recovery, &id.systemID, &id.database, &id.serverVersion, &id.serverVersionNum)
	} else {
		err = conn.QueryRowContext(ctx, memberIdentitySQL).Scan(&id.readOnly, &id.recovery, &id.systemID, &id.database, &id.incarnation, &id.serverAddress, &id.serverVersion, &id.serverVersionNum)
	}
	writer := a.lineage.identity()
	if err == nil && (id.readOnly != "on" || id.systemID != writer.systemID || id.database != writer.database || id.recovery == a.samePrimary) {
		err = ErrWrongTopology
	}
	// The pinning check is skipped when the member carries no frozen identity
	// (tests, legacy literals), matching the single-pool reader path.
	if err == nil && member != nil {
		if pinned := member.currentIdentity(); pinned != nil &&
			(id.incarnation != pinned.incarnation || !addressMatches(id.serverAddress, pinned.addresses)) {
			err = memberLocalTopology{}
		}
	}
	a.observe(ctx, "reader", StageReaderIdentity, started, err)
	if err != nil {
		if errors.Is(err, ErrWrongTopology) {
			return false, privateFailure(failureReaderIdentity, err)
		}
		return false, privateFailure(failureReaderIdentity, errors.Join(ErrReaderUnavailable, err))
	}
	holder := a.snapshotExport
	if member != nil {
		holder = member.snapshotExport
	}
	exportQualified = holder.observe(id.serverVersion, int(id.serverVersionNum), id.recovery)
	return exportQualified, nil
}

func replayContextError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.Join(ErrReaderStale, err)
	}
	return err
}
