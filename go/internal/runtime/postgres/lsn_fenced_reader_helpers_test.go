// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type lsnFencedFixtureConn struct {
	mu              sync.Mutex
	role            string
	recovery        bool
	caughtUp        bool
	systemID        string
	queryErr        error
	probeDelay      time.Duration
	queryHook       func(context.Context, string) (driver.Rows, error)
	execStmts       []string
	txCommits       int
	txRollbacks     int
	onRollback      func()
	closes          atomic.Int64
	businessQueries atomic.Int64
}

func (c *lsnFencedFixtureConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }

func (c *lsnFencedFixtureConn) Close() error {
	c.closes.Add(1)
	return nil
}

func (c *lsnFencedFixtureConn) Begin() (driver.Tx, error) { return &lsnFencedFixtureTx{conn: c}, nil }

func (c *lsnFencedFixtureConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &lsnFencedFixtureTx{conn: c}, nil
}

func (c *lsnFencedFixtureConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	c.execStmts = append(c.execStmts, query)
	c.mu.Unlock()
	return driver.RowsAffected(0), nil
}

func (c *lsnFencedFixtureConn) QueryContext(ctx context.Context, statement string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(statement, "pg_control_system()"):
		c.mu.Lock()
		recovery := c.recovery
		systemID := c.systemID
		c.mu.Unlock()
		if strings.Contains(statement, "pg_postmaster_start_time()") {
			return &queryIdentityRows{
				columns: []string{"read_only", "recovery", "system_id", "database", "incarnation", "server_address", "server_version", "server_version_num"},
				values:  []driver.Value{"on", recovery, systemID, "eshu", "1", "127.0.0.1", "18.7", int64(180007)},
			}, nil
		}
		return &queryIdentityRows{
			columns: []string{"read_only", "recovery", "system_id", "database", "server_version", "server_version_num"},
			values:  []driver.Value{"on", recovery, systemID, "eshu", "18.7", int64(180007)},
		}, nil
	case strings.Contains(statement, "pg_last_wal_replay_lsn()"):
		c.mu.Lock()
		recovery, caughtUp, delay := c.recovery, c.caughtUp, c.probeDelay
		c.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &queryIdentityRows{
			columns: []string{"in_recovery", "caught_up"},
			values:  []driver.Value{recovery, caughtUp},
		}, nil
	}
	c.businessQueries.Add(1)
	c.mu.Lock()
	err := c.queryErr
	role := c.role
	hook := c.queryHook
	c.mu.Unlock()
	if hook != nil {
		return hook(ctx, statement)
	}
	if err != nil {
		return nil, err
	}
	return &queryIdentityRows{columns: []string{"role"}, values: []driver.Value{role}}, nil
}

type lsnFencedFixtureTx struct{ conn *lsnFencedFixtureConn }

func (tx *lsnFencedFixtureTx) Commit() error {
	tx.conn.mu.Lock()
	tx.conn.txCommits++
	tx.conn.mu.Unlock()
	return nil
}

func (tx *lsnFencedFixtureTx) Rollback() error {
	tx.conn.mu.Lock()
	tx.conn.txRollbacks++
	hook := tx.conn.onRollback
	tx.conn.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

type lsnFencedFixtureConnector struct {
	conn         *lsnFencedFixtureConn
	connectDelay time.Duration
	connectErr   error
}

func (c lsnFencedFixtureConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.connectDelay > 0 {
		select {
		case <-time.After(c.connectDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if c.connectErr != nil {
		return nil, c.connectErr
	}
	return c.conn, nil
}

func (lsnFencedFixtureConnector) Driver() driver.Driver { return terminalErrorDriver{} }

type lsnFencedMemberAttempt struct {
	ordinal int
	outcome Outcome
}

type lsnFencedSpyObserver struct {
	mu             sync.Mutex
	decisions      map[LSNFencedDecision]int
	waits          []time.Duration
	memberAttempts []lsnFencedMemberAttempt
}

func newLSNFencedSpyObserver() *lsnFencedSpyObserver {
	return &lsnFencedSpyObserver{decisions: map[LSNFencedDecision]int{}}
}

func (*lsnFencedSpyObserver) Observe(string, Stage, Outcome, time.Duration) {}

func (s *lsnFencedSpyObserver) ObserveMemberAttempt(ordinal int, outcome Outcome) {
	s.mu.Lock()
	s.memberAttempts = append(s.memberAttempts, lsnFencedMemberAttempt{ordinal: ordinal, outcome: outcome})
	s.mu.Unlock()
}

func (s *lsnFencedSpyObserver) ObserveLSNFencedDecision(_ context.Context, decision LSNFencedDecision) {
	s.mu.Lock()
	s.decisions[decision]++
	s.mu.Unlock()
}

func (s *lsnFencedSpyObserver) ObserveLSNFencedWait(_ context.Context, duration time.Duration) {
	s.mu.Lock()
	s.waits = append(s.waits, duration)
	s.mu.Unlock()
}

func (s *lsnFencedSpyObserver) count(decision LSNFencedDecision) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decisions[decision]
}

func (s *lsnFencedSpyObserver) totalDecisions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, n := range s.decisions {
		total += n
	}
	return total
}

func (s *lsnFencedSpyObserver) attempts() []lsnFencedMemberAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]lsnFencedMemberAttempt(nil), s.memberAttempts...)
}

func newLSNFencedFixtureAccess(
	tb testing.TB,
	routing ReadRouting,
	primary *lsnFencedFixtureConn,
	standby *lsnFencedFixtureConn,
	observer Observer,
) *Access {
	tb.Helper()
	writerPool := sql.OpenDB(lsnFencedFixtureConnector{conn: primary})
	tb.Cleanup(func() { _ = writerPool.Close() })
	var readerPool *sql.DB
	var permits chan struct{}
	if standby != nil {
		readerPool = sql.OpenDB(lsnFencedFixtureConnector{conn: standby})
		tb.Cleanup(func() { _ = readerPool.Close() })
		permits = make(chan struct{}, 2)
		permits <- struct{}{}
		permits <- struct{}{}
	}
	return &Access{
		writer:                  writerPool,
		reader:                  readerPool,
		readerPermits:           permits,
		observer:                observer,
		replayTimeout:           time.Second,
		readRouting:             routing,
		standbyStatementTimeout: 12 * time.Second,
		lsnWaitTimeout:          40 * time.Millisecond,
		lineage:                 newWriterLineage(physicalIdentity{systemID: "7", database: "eshu"}, lineageObservation{}, nil),
		snapshotExport:          newSnapshotExportQualification(nil),
	}
}

func queryFixtureRole(ctx context.Context, q db.Queryer) (string, error) {
	rows, err := q.QueryContext(ctx, "SELECT 'probe'")
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return "", errors.New("expected one row")
	}
	var role string
	if err := rows.Scan(&role); err != nil {
		return "", err
	}
	return role, rows.Err()
}
