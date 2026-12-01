// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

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

func TestReadAtOrAfterLSNFleetFailoverAndMemberAttempts(t *testing.T) {
	t.Parallel()
	t.Run("saturated member 0 fails over immediately to member 1", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		m0 := &lsnFencedFixtureConn{role: "standby-0", recovery: true, caughtUp: true, systemID: "7"}
		m1 := &lsnFencedFixtureConn{role: "standby-1", recovery: true, caughtUp: true, systemID: "7"}
		writerPool := sql.OpenDB(lsnFencedFixtureConnector{conn: primary})
		p0 := sql.OpenDB(lsnFencedFixtureConnector{conn: m0})
		p1 := sql.OpenDB(lsnFencedFixtureConnector{conn: m1})
		t.Cleanup(func() { _ = writerPool.Close(); _ = p0.Close(); _ = p1.Close() })

		alloc := newReaderAllocator([]int{1, 1}, 2)
		// Saturate member 0 so member 1 must be reserved without waiting for timeout.
		held, err := alloc.reserve(context.Background(), []int{0}, 1)
		if err != nil {
			t.Fatalf("reserve member 0: %v", err)
		}
		defer held.Release()

		obs := newLSNFencedSpyObserver()
		access := &Access{
			writer: writerPool,
			readerMembers: []physicalReaderMember{
				{ordinal: 1, pool: p0, maxOpen: 1},
				{ordinal: 2, pool: p1, maxOpen: 1},
			},
			allocator:               alloc,
			observer:                obs,
			replayTimeout:           time.Second,
			readRouting:             ReadRoutingLSNFenced,
			standbyStatementTimeout: 12 * time.Second,
			lsnWaitTimeout:          80 * time.Millisecond,
			lineage:                 newWriterLineage(physicalIdentity{systemID: "7", database: "eshu"}, lineageObservation{}, nil),
			snapshotExport:          newSnapshotExportQualification(nil),
		}

		var got string
		if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
			var qErr error
			got, qErr = queryFixtureRole(ctx, q)
			return qErr
		}); err != nil {
			t.Fatalf("ReadAtOrAfterLSN: %v", err)
		}
		if got != "standby-1" {
			t.Fatalf("served by %q, want standby-1", got)
		}
		if obs.count(LSNFencedDecisionStandbyHit) != 1 {
			t.Fatalf("standby_hit = %d, want 1", obs.count(LSNFencedDecisionStandbyHit))
		}
		attempts := obs.attempts()
		if len(attempts) != 1 || attempts[0].ordinal != 2 || attempts[0].outcome != OutcomeOK {
			t.Fatalf("member attempts = %+v, want [{ordinal:2 outcome:ok}]", attempts)
		}
	})

	t.Run("slow or failing member 0 splits wait budget and fails over to member 1", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		m0 := &lsnFencedFixtureConn{role: "standby-0", recovery: true, caughtUp: true, systemID: "7"}
		m1 := &lsnFencedFixtureConn{role: "standby-1", recovery: true, caughtUp: true, systemID: "7"}
		writerPool := sql.OpenDB(lsnFencedFixtureConnector{conn: primary})
		// Member 0 hangs longer than the full wait budget; fleetAttemptContext must
		// cap member 0's share so member 1 still succeeds inside the same wait window.
		p0 := sql.OpenDB(lsnFencedFixtureConnector{conn: m0, connectDelay: 250 * time.Millisecond})
		p1 := sql.OpenDB(lsnFencedFixtureConnector{conn: m1})
		t.Cleanup(func() { _ = writerPool.Close(); _ = p0.Close(); _ = p1.Close() })

		obs := newLSNFencedSpyObserver()
		access := &Access{
			writer: writerPool,
			readerMembers: []physicalReaderMember{
				{ordinal: 1, pool: p0, maxOpen: 2},
				{ordinal: 2, pool: p1, maxOpen: 2},
			},
			allocator:               newReaderAllocator([]int{2, 2}, 4),
			observer:                obs,
			replayTimeout:           time.Second,
			readRouting:             ReadRoutingLSNFenced,
			standbyStatementTimeout: 12 * time.Second,
			lsnWaitTimeout:          120 * time.Millisecond,
			lineage:                 newWriterLineage(physicalIdentity{systemID: "7", database: "eshu"}, lineageObservation{}, nil),
			snapshotExport:          newSnapshotExportQualification(nil),
		}

		var got string
		if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
			var qErr error
			got, qErr = queryFixtureRole(ctx, q)
			return qErr
		}); err != nil {
			t.Fatalf("ReadAtOrAfterLSN: %v", err)
		}
		if got != "standby-1" {
			t.Fatalf("served by %q, want standby-1", got)
		}
		if obs.count(LSNFencedDecisionStandbyHit) != 1 {
			t.Fatalf("standby_hit = %d, want 1", obs.count(LSNFencedDecisionStandbyHit))
		}
		attempts := obs.attempts()
		if len(attempts) != 2 ||
			attempts[0].ordinal != 1 || attempts[0].outcome != OutcomeDeadline ||
			attempts[1].ordinal != 2 || attempts[1].outcome != OutcomeOK {
			t.Fatalf("member attempts = %+v, want [{1 deadline} {2 ok}]", attempts)
		}
	})
}

func TestReadAtOrAfterLSNWrongTopologyInWaitStandbyEvictsConn(t *testing.T) {
	t.Parallel()
	primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
	standby := &lsnFencedFixtureConn{role: "standby", recovery: false, caughtUp: true, systemID: "7"}
	obs := newLSNFencedSpyObserver()
	access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)
	// Skip borrow-time identity check so the promoted standby (!inRecovery) is
	// detected inside waitStandbyLSN (simulating promotion between borrow and probe).
	access.lineage = nil

	var got string
	if err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
		var qErr error
		got, qErr = queryFixtureRole(ctx, q)
		return qErr
	}); err != nil {
		t.Fatalf("ReadAtOrAfterLSN: %v", err)
	}
	if got != "primary" {
		t.Fatalf("served by %q, want primary fallback", got)
	}
	if obs.count(LSNFencedDecisionFallbackError) != 1 {
		t.Fatalf("fallback_error = %d, want 1", obs.count(LSNFencedDecisionFallbackError))
	}
	if standby.closes.Load() != 1 {
		t.Fatalf("standby underlying conn closes = %d, want 1 (evicted via driver.ErrBadConn)", standby.closes.Load())
	}
}

func TestReadAtOrAfterLSNCallerCtxCanceledSkipsPrimaryAndFallback(t *testing.T) {
	t.Parallel()
	t.Run("canceled during borrow", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7"}
		obs := newLSNFencedSpyObserver()
		access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)
		// Drain permits so borrow blocks until caller cancels ctx.
		<-access.readerPermits
		<-access.readerPermits

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		err := access.ReadAtOrAfterLSN(ctx, "0/100", func(ctx context.Context, q db.Queryer) error {
			_, qErr := queryFixtureRole(ctx, q)
			return qErr
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if primary.businessQueries.Load() != 0 || obs.totalDecisions() != 0 {
			t.Fatalf("primaryQueries=%d decisions=%d, want 0/0", primary.businessQueries.Load(), obs.totalDecisions())
		}
	})

	t.Run("canceled during LSN wait", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: false, systemID: "7", probeDelay: 20 * time.Millisecond}
		obs := newLSNFencedSpyObserver()
		access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)
		access.lsnWaitTimeout = 400 * time.Millisecond

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		err := access.ReadAtOrAfterLSN(ctx, "0/999", func(ctx context.Context, q db.Queryer) error {
			_, qErr := queryFixtureRole(ctx, q)
			return qErr
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if primary.businessQueries.Load() != 0 || obs.totalDecisions() != 0 {
			t.Fatalf("primaryQueries=%d decisions=%d, want 0/0", primary.businessQueries.Load(), obs.totalDecisions())
		}
	})

	t.Run("canceled during standby tx", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		ctx, cancel := context.WithCancel(context.Background())
		standby := &lsnFencedFixtureConn{
			role: "standby", recovery: true, caughtUp: true, systemID: "7",
			queryHook: func(qCtx context.Context, _ string) (driver.Rows, error) {
				cancel()
				return nil, qCtx.Err()
			},
		}
		obs := newLSNFencedSpyObserver()
		access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)

		err := access.ReadAtOrAfterLSN(ctx, "0/100", func(ctx context.Context, q db.Queryer) error {
			_, qErr := queryFixtureRole(ctx, q)
			return qErr
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if primary.businessQueries.Load() != 0 || obs.totalDecisions() != 0 {
			t.Fatalf("primaryQueries=%d decisions=%d, want 0/0", primary.businessQueries.Load(), obs.totalDecisions())
		}
	})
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
