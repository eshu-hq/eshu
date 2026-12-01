// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5/pgconn"
)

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

func TestReadAtOrAfterLSNDoesNotRetryDeterministicCallbackError(t *testing.T) {
	t.Parallel()

	t.Run("deterministic callback errors do not retry primary or emit fallback_error", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"plain application error", errors.New("invalid payload")},
			{"wrapped application error", fmt.Errorf("decode fact: %w", errors.New("invalid payload"))},
			{"sqlstate 22P02 data exception", &pgconn.PgError{Code: "22P02", Message: "invalid input syntax for type uuid"}},
			{"sqlstate 42601 syntax error", &pgconn.PgError{Code: "42601", Message: "syntax error at or near"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
				standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7"}
				obs := newLSNFencedSpyObserver()
				access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)

				attempts := 0
				err := access.ReadAtOrAfterLSN(context.Background(), "0/100", func(ctx context.Context, q db.Queryer) error {
					attempts++
					if _, qErr := queryFixtureRole(ctx, q); qErr != nil {
						return qErr
					}
					return tc.err
				})
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				if attempts != 1 {
					t.Fatalf("attempts = %d, want 1 (must not retry deterministic error on primary)", attempts)
				}
				if primary.businessQueries.Load() != 0 {
					t.Fatalf("primary business queries = %d, want 0", primary.businessQueries.Load())
				}
				if obs.count(LSNFencedDecisionFallbackError) != 0 || obs.totalDecisions() != 0 {
					t.Fatalf("fallback_error=%d totalDecisions=%d, want 0/0",
						obs.count(LSNFencedDecisionFallbackError), obs.totalDecisions())
				}
				standby.mu.Lock()
				rollbacks := standby.txRollbacks
				standby.mu.Unlock()
				if rollbacks != 1 {
					t.Fatalf("standby rollbacks = %d, want 1", rollbacks)
				}
			})
		}
	})

	t.Run("parent deadline exceeded does not retry primary", func(t *testing.T) {
		t.Parallel()
		primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(20*time.Millisecond))
		defer cancel()
		standby := &lsnFencedFixtureConn{
			role: "standby", recovery: true, caughtUp: true, systemID: "7",
			queryHook: func(qCtx context.Context, _ string) (driver.Rows, error) {
				<-qCtx.Done()
				return nil, qCtx.Err()
			},
		}
		obs := newLSNFencedSpyObserver()
		access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, obs)

		attempts := 0
		err := access.ReadAtOrAfterLSN(ctx, "0/100", func(qCtx context.Context, q db.Queryer) error {
			attempts++
			_, qErr := queryFixtureRole(qCtx, q)
			return qErr
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if attempts != 1 || primary.businessQueries.Load() != 0 || obs.totalDecisions() != 0 {
			t.Fatalf("attempts=%d primaryQueries=%d decisions=%d, want 1/0/0",
				attempts, primary.businessQueries.Load(), obs.totalDecisions())
		}
	})

	t.Run("standby transport recovery timeout and serialization errors fall back to primary", func(t *testing.T) {
		t.Parallel()
		dialCfg, cfgErr := pgconn.ParseConfig("postgres://standby:5432/eshu")
		if cfgErr != nil {
			t.Fatalf("ParseConfig: %v", cfgErr)
		}
		dialCfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("dial refused")
		}
		_, realConnectErr := pgconn.ConnectConfig(context.Background(), dialCfg)
		var connectErr *pgconn.ConnectError
		if !errors.As(realConnectErr, &connectErr) {
			t.Fatalf("ConnectConfig error = %T, want *pgconn.ConnectError", realConnectErr)
		}
		for _, tc := range []struct {
			name         string
			standbyErr   error
			wantDecision LSNFencedDecision
		}{
			{"sqlstate 40001", &pgconn.PgError{Code: "40001", Message: "conflict with recovery"}, LSNFencedDecisionFallback40001},
			{"sqlstate 57014 statement timeout", &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}, LSNFencedDecisionFallbackError},
			{"driver.ErrBadConn", driver.ErrBadConn, LSNFencedDecisionFallbackError},
			{"sqlstate 08006 connection failure", &pgconn.PgError{Code: "08006", Message: "connection failure"}, LSNFencedDecisionFallbackError},
			{"sql.ErrConnDone", sql.ErrConnDone, LSNFencedDecisionFallbackError},
			{"io.EOF", io.EOF, LSNFencedDecisionFallbackError},
			{"io.ErrUnexpectedEOF", io.ErrUnexpectedEOF, LSNFencedDecisionFallbackError},
			{"net.Error", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}, LSNFencedDecisionFallbackError},
			{"pgconn.ConnectError", realConnectErr, LSNFencedDecisionFallbackError},
			{"sqlstate 53300 too many connections", &pgconn.PgError{Code: "53300", Message: "too many connections"}, LSNFencedDecisionFallbackError},
			{"sqlstate 58030 io error", &pgconn.PgError{Code: "58030", Message: "io error"}, LSNFencedDecisionFallbackError},
			{"sqlstate 25006 read only tx", &pgconn.PgError{Code: "25006", Message: "cannot execute in a read-only transaction"}, LSNFencedDecisionFallbackError},
			{"standby local deadline exceeded while parent alive", fmt.Errorf("standby query: %w", context.DeadlineExceeded), LSNFencedDecisionFallbackError},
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
					t.Fatalf("ReadAtOrAfterLSN error = %v, want primary fallback success", err)
				}
				if attempts != 2 || got != "primary" {
					t.Fatalf("attempts=%d got=%q, want 2/primary", attempts, got)
				}
				if obs.count(tc.wantDecision) != 1 {
					t.Fatalf("%s count = %d, want 1", tc.wantDecision, obs.count(tc.wantDecision))
				}
			})
		}
	})
}
