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
	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type lsnFencedFixtureConn struct {
	mu              sync.Mutex
	role            string
	recovery        bool
	caughtUp        bool
	systemID        string
	queryErr        error
	execStmts       []string
	txCommits       int
	txRollbacks     int
	businessQueries atomic.Int64
}

func (c *lsnFencedFixtureConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *lsnFencedFixtureConn) Close() error                        { return nil }
func (c *lsnFencedFixtureConn) Begin() (driver.Tx, error)           { return &lsnFencedFixtureTx{conn: c}, nil }

func (c *lsnFencedFixtureConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &lsnFencedFixtureTx{conn: c}, nil
}

func (c *lsnFencedFixtureConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.mu.Lock()
	c.execStmts = append(c.execStmts, query)
	c.mu.Unlock()
	return driver.RowsAffected(0), nil
}

func (c *lsnFencedFixtureConn) QueryContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(statement, "pg_control_system()"):
		return &queryIdentityRows{
			columns: []string{"read_only", "recovery", "system_id", "database", "server_version", "server_version_num"},
			values:  []driver.Value{"on", c.recovery, c.systemID, "eshu", "18.7", int64(180007)},
		}, nil
	case strings.Contains(statement, "pg_last_wal_replay_lsn()"):
		c.mu.Lock()
		recovery, caughtUp := c.recovery, c.caughtUp
		c.mu.Unlock()
		return &queryIdentityRows{
			columns: []string{"in_recovery", "caught_up"},
			values:  []driver.Value{recovery, caughtUp},
		}, nil
	}
	c.businessQueries.Add(1)
	c.mu.Lock()
	err := c.queryErr
	role := c.role
	c.mu.Unlock()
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
	tx.conn.mu.Unlock()
	return nil
}

type lsnFencedFixtureConnector struct{ conn *lsnFencedFixtureConn }

func (c lsnFencedFixtureConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }

func (lsnFencedFixtureConnector) Driver() driver.Driver { return terminalErrorDriver{} }

type lsnFencedSpyObserver struct {
	mu        sync.Mutex
	decisions map[LSNFencedDecision]int
	waits     []time.Duration
}

func newLSNFencedSpyObserver() *lsnFencedSpyObserver {
	return &lsnFencedSpyObserver{decisions: map[LSNFencedDecision]int{}}
}

func (*lsnFencedSpyObserver) Observe(string, Stage, Outcome, time.Duration) {}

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

func TestLoadConfigLSNFencedTimeoutsAndBounds(t *testing.T) {
	t.Parallel()
	base := map[string]string{
		"ESHU_POSTGRES_DSN":           "postgres://writer/db",
		"ESHU_POSTGRES_READ_DSN":      "postgres://reader/db",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
		"ESHU_POSTGRES_READ_ROUTING":  "lsn-fenced",
	}
	cfg, err := LoadConfig(func(k string) string { return base[k] })
	if err != nil {
		t.Fatalf("LoadConfig default lsn-fenced: %v", err)
	}
	if cfg.ReadRouting != ReadRoutingLSNFenced {
		t.Fatalf("ReadRouting = %q, want %q", cfg.ReadRouting, ReadRoutingLSNFenced)
	}
	if cfg.StandbyStatementTimeout != DefaultStandbyStatementTimeout {
		t.Fatalf("StandbyStatementTimeout = %s, want %s", cfg.StandbyStatementTimeout, DefaultStandbyStatementTimeout)
	}
	if cfg.LSNWaitTimeout != DefaultReadLSNWaitTimeout {
		t.Fatalf("LSNWaitTimeout = %s, want %s", cfg.LSNWaitTimeout, DefaultReadLSNWaitTimeout)
	}

	for _, tc := range []struct {
		name    string
		key     string
		val     string
		wantErr bool
	}{
		{"valid stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "5s", false},
		{"max stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "15s", false},
		{"over cap stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "16s", true},
		{"zero stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "0s", true},
		{"invalid stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "nope", true},
		{"valid wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "100ms", false},
		{"max wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "500ms", false},
		{"over cap wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "501ms", true},
		{"zero wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "0ms", true},
		{"invalid wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "bad", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{}
			for k, v := range base {
				env[k] = v
			}
			env[tc.key] = tc.val
			_, err := LoadConfig(func(k string) string { return env[k] })
			if tc.wantErr && err == nil {
				t.Fatalf("%s=%q accepted, want error", tc.key, tc.val)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s=%q rejected: %v", tc.key, tc.val, err)
			}
		})
	}
}

func TestReadAtOrAfterLSNDisabledRunsOnPrimary(t *testing.T) {
	t.Parallel()
	primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
	standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7"}
	obs := newLSNFencedSpyObserver()
	access := newLSNFencedFixtureAccess(t, ReadRoutingOff, primary, standby, obs)

	var got string
	if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
		var err error
		got, err = queryFixtureRole(ctx, q)
		return err
	}); err != nil {
		t.Fatalf("ReadAtOrAfterLSN: %v", err)
	}
	if got != "primary" {
		t.Fatalf("served by %q, want primary", got)
	}
	if obs.count(LSNFencedDecisionDisabled) != 1 {
		t.Fatalf("disabled count = %d, want 1", obs.count(LSNFencedDecisionDisabled))
	}
	if standby.businessQueries.Load() != 0 {
		t.Fatalf("standby business queries = %d, want 0", standby.businessQueries.Load())
	}
}

func TestReadAtOrAfterLSNStandbyHitSetsReadOnlyAndCappedTimeout(t *testing.T) {
	t.Parallel()
	primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
	standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7"}
	obs := newLSNFencedSpyObserver()
	access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)
	// Even if misconfigured directly above MaxStandbyStatementTimeout, enforce cap.
	access.standbyStatementTimeout = 30 * time.Second

	var got string
	if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
		var err error
		got, err = queryFixtureRole(ctx, q)
		return err
	}); err != nil {
		t.Fatalf("ReadAtOrAfterLSN: %v", err)
	}
	if got != "standby" {
		t.Fatalf("served by %q, want standby", got)
	}
	if obs.count(LSNFencedDecisionStandbyHit) != 1 {
		t.Fatalf("standby_hit count = %d, want 1", obs.count(LSNFencedDecisionStandbyHit))
	}
	if len(obs.waits) != 1 {
		t.Fatalf("wait observations = %d, want 1", len(obs.waits))
	}
	standby.mu.Lock()
	stmts := append([]string(nil), standby.execStmts...)
	commits := standby.txCommits
	standby.mu.Unlock()
	if commits != 1 {
		t.Fatalf("standby commits = %d, want 1", commits)
	}
	joined := strings.Join(stmts, "; ")
	if !strings.Contains(joined, "SET LOCAL default_transaction_read_only = on") {
		t.Fatalf("standby exec statements %q missing read-only SET LOCAL", joined)
	}
	if !strings.Contains(joined, "SET LOCAL statement_timeout = '15000ms'") {
		t.Fatalf("standby exec statements %q did not cap statement_timeout at 15000ms", joined)
	}
}

func TestReadAtOrAfterLSNLagFallsBackToPrimary(t *testing.T) {
	t.Parallel()
	primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
	standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: false, systemID: "7"}
	obs := newLSNFencedSpyObserver()
	access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)

	var got string
	if err := access.ReadAtOrAfterLSN(context.Background(), "0/999", func(ctx context.Context, q db.Queryer) error {
		var err error
		got, err = queryFixtureRole(ctx, q)
		return err
	}); err != nil {
		t.Fatalf("ReadAtOrAfterLSN: %v", err)
	}
	if got != "primary" {
		t.Fatalf("served by %q, want primary", got)
	}
	if obs.count(LSNFencedDecisionFallbackLSNLag) != 1 {
		t.Fatalf("fallback_lsn_lag count = %d, want 1", obs.count(LSNFencedDecisionFallbackLSNLag))
	}
	if len(obs.waits) != 1 {
		t.Fatalf("wait observations = %d, want 1", len(obs.waits))
	}
}

func TestReadAtOrAfterLSN40001AndErrorRetryOnceOnPrimary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		standbyErr   error
		wantDecision LSNFencedDecision
	}{
		{
			name:         "sqlstate 40001 recovery conflict",
			standbyErr:   &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"},
			wantDecision: LSNFencedDecisionFallback40001,
		},
		{
			name:         "other standby error",
			standbyErr:   &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"},
			wantDecision: LSNFencedDecisionFallbackError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
			standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7", queryErr: tc.standbyErr}
			obs := newLSNFencedSpyObserver()
			access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)

			var got string
			attempts := 0
			err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
				attempts++
				var qErr error
				got, qErr = queryFixtureRole(ctx, q)
				return qErr
			})
			if err != nil {
				t.Fatalf("ReadAtOrAfterLSN error = %v, want transparent fallback", err)
			}
			if attempts != 2 || got != "primary" {
				t.Fatalf("attempts=%d got=%q, want 2 attempts ending on primary", attempts, got)
			}
			if obs.count(tc.wantDecision) != 1 {
				t.Fatalf("%s count = %d, want 1", tc.wantDecision, obs.count(tc.wantDecision))
			}
			standby.mu.Lock()
			rollbacks := standby.txRollbacks
			standby.mu.Unlock()
			if rollbacks != 1 {
				t.Fatalf("standby rollbacks = %d, want 1", rollbacks)
			}
		})
	}
}

func TestNewObserverEmitsLSNFencedMetrics(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	traces := sdktrace.NewTracerProvider()
	obs, err := NewObserver(provider.Meter("test"), traces.Tracer("test"))
	if err != nil {
		t.Fatalf("NewObserver: %v", err)
	}
	lsnObs, ok := obs.(lsnFencedObserver)
	if !ok {
		t.Fatalf("observer %T does not implement lsnFencedObserver", obs)
	}
	lsnObs.ObserveLSNFencedDecision(context.Background(), LSNFencedDecisionStandbyHit)
	lsnObs.ObserveLSNFencedDecision(context.Background(), LSNFencedDecisionFallback40001)
	lsnObs.ObserveLSNFencedDecision(context.Background(), LSNFencedDecision("unlisted-secret"))
	lsnObs.ObserveLSNFencedWait(context.Background(), 15*time.Millisecond)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	waitPoints := histogramPoints(t, rm, MetricReaderLSNFencedWaitTime)
	if len(waitPoints) != 1 || waitPoints[0].Count != 1 {
		t.Fatalf("wait histogram points = %+v, want 1 sample", waitPoints)
	}
	seenDecisions := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != MetricReaderLSNFencedDecisions {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, pt := range sum.DataPoints {
				for _, attr := range pt.Attributes.ToSlice() {
					if attr.Key == readerAttributeDecision {
						seenDecisions[attr.Value.AsString()] = pt.Value
					}
				}
			}
		}
	}
	for _, want := range []string{"standby_hit", "fallback_40001", "unknown"} {
		if seenDecisions[want] != 1 {
			t.Fatalf("decision %q = %d, want 1 (all=%v)", want, seenDecisions[want], seenDecisions)
		}
	}
}
