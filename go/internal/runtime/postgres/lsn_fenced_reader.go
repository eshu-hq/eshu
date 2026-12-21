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
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5/pgconn"
)

// LSN-fenced standby routing bounds (#11938).
const (
	// DefaultStandbyStatementTimeout bounds one LSN-fenced standby statement.
	DefaultStandbyStatementTimeout = 15 * time.Second
	// MaxStandbyStatementTimeout caps ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT.
	MaxStandbyStatementTimeout = 15 * time.Second
	// DefaultReadLSNWaitTimeout bounds standby WAL replay catchup polling before
	// ReadAtOrAfterLSN falls back to primary.
	DefaultReadLSNWaitTimeout = 250 * time.Millisecond
	// MaxReadLSNWaitTimeout caps ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT.
	MaxReadLSNWaitTimeout = 500 * time.Millisecond

	lsnFencedPollInterval = 10 * time.Millisecond
)

// LSNFencedDecision classifies the closed routing outcome of one
// ReadAtOrAfterLSN call (#11938).
type LSNFencedDecision string

// Closed LSN-fenced standby read routing decisions.
const (
	LSNFencedDecisionStandbyHit     LSNFencedDecision = "standby_hit"
	LSNFencedDecisionFallbackLSNLag LSNFencedDecision = "fallback_lsn_lag"
	LSNFencedDecisionFallback40001  LSNFencedDecision = "fallback_40001"
	LSNFencedDecisionFallbackError  LSNFencedDecision = "fallback_error"
	LSNFencedDecisionDisabled       LSNFencedDecision = "disabled"
)

type lsnFencedObserver interface {
	ObserveLSNFencedDecision(ctx context.Context, decision LSNFencedDecision)
	ObserveLSNFencedWait(ctx context.Context, duration time.Duration)
}

var _ db.LSNFencedReader = (*Access)(nil)

const lsnFencedReplayProbeSQL = `SELECT pg_is_in_recovery(), COALESCE(pg_last_wal_replay_lsn() >= $1::pg_lsn, false)`

// ReadAtOrAfterLSN runs fn inside a read-only repeatable-read transaction on a
// streaming standby whose replayed WAL is at or past minLSN (#11938). When
// LSN-fenced routing is disabled or no standby pool is configured, it records
// disabled and runs on the primary. When the standby lags past the bounded wait
// budget, it records fallback_lsn_lag and runs on the primary. When the standby
// fails with SQLSTATE 40001 (serialization / hot standby recovery conflict) or
// another standby transport, recovery, timeout, or serialization error, it
// rolls back the standby transaction, records fallback_40001 or fallback_error,
// and transparently retries fn once on the primary. Deterministic callback or
// application errors are returned directly without retrying on the primary.
func (a *Access) ReadAtOrAfterLSN(
	ctx context.Context,
	minLSN string,
	fn func(context.Context, db.Queryer) error,
) error {
	if fn == nil {
		return errors.New("PostgreSQL LSN-fenced read callback is required")
	}
	if a == nil || a.writer == nil {
		return errors.New("PostgreSQL writer pool is required")
	}
	if !a.lsnFencedEnabled() {
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionDisabled)
		return a.runLSNFencedPrimary(ctx, fn)
	}
	minLSN = strings.TrimSpace(minLSN)
	if minLSN == "" {
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallbackLSNLag)
		return a.runLSNFencedPrimary(ctx, fn)
	}

	waitStarted := time.Now()
	waitBudget := a.effectiveLSNWaitTimeout()
	waitCtx, cancelWait := context.WithTimeout(ctx, waitBudget)
	defer cancelWait()

	conn, err := a.borrowLSNFencedStandby(waitCtx)
	if err != nil {
		a.observeLSNFencedWait(ctx, time.Since(waitStarted))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallbackError)
		return a.runLSNFencedPrimary(ctx, fn)
	}

	caughtUp, err := a.waitStandbyLSN(waitCtx, conn.Conn, minLSN)
	a.observeLSNFencedWait(ctx, time.Since(waitStarted))
	if err != nil {
		if errors.Is(err, ErrWrongTopology) {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallbackError)
		return a.runLSNFencedPrimary(ctx, fn)
	}
	if !caughtUp {
		_ = conn.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallbackLSNLag)
		return a.runLSNFencedPrimary(ctx, fn)
	}

	standbyErr := a.runLSNFencedStandbyTx(ctx, conn, fn)
	if standbyErr == nil {
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionStandbyHit)
		return nil
	}
	if ctx.Err() != nil {
		return standbyErr
	}
	if !isStandbyFallbackError(standbyErr) {
		return standbyErr
	}
	if isSQLState40001(standbyErr) {
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallback40001)
	} else {
		a.observeLSNFencedDecision(ctx, LSNFencedDecisionFallbackError)
	}
	return a.runLSNFencedPrimary(ctx, fn)
}

func (a *Access) lsnFencedEnabled() bool {
	if a.readRouting != ReadRoutingLSNFenced || a.samePrimary {
		return false
	}
	return a.reader != nil || len(a.readerMembers) > 0
}

func (a *Access) effectiveStandbyStatementTimeout() time.Duration {
	timeout := a.standbyStatementTimeout
	if timeout <= 0 {
		timeout = DefaultStandbyStatementTimeout
	}
	if timeout > MaxStandbyStatementTimeout {
		return MaxStandbyStatementTimeout
	}
	return timeout
}

func (a *Access) effectiveLSNWaitTimeout() time.Duration {
	timeout := a.lsnWaitTimeout
	if timeout <= 0 {
		timeout = DefaultReadLSNWaitTimeout
	}
	if timeout > MaxReadLSNWaitTimeout {
		return MaxReadLSNWaitTimeout
	}
	return timeout
}

func (a *Access) observeLSNFencedDecision(ctx context.Context, decision LSNFencedDecision) {
	if obs, ok := a.observer.(lsnFencedObserver); ok {
		obs.ObserveLSNFencedDecision(ctx, decision)
	}
}

func (a *Access) observeLSNFencedWait(ctx context.Context, duration time.Duration) {
	if obs, ok := a.observer.(lsnFencedObserver); ok {
		obs.ObserveLSNFencedWait(ctx, duration)
	}
}

func (a *Access) borrowLSNFencedStandby(ctx context.Context) (*readerConnection, error) {
	if len(a.readerMembers) > 0 {
		return a.borrowLSNFencedFleet(ctx)
	}
	return a.borrowLSNFencedFrom(ctx, a.reader, nil)
}

func (a *Access) borrowLSNFencedFrom(ctx context.Context, pool *sql.DB, member *physicalReaderMember) (*readerConnection, error) {
	borrowed := time.Now()
	if a.readerPermits != nil {
		select {
		case <-a.readerPermits:
		case <-ctx.Done():
			a.observe(ctx, "reader", StageReaderBorrow, borrowed, ctx.Err())
			return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, ctx.Err()))
		}
	}
	conn, err := pool.Conn(ctx)
	a.observe(ctx, "reader", StageReaderBorrow, borrowed, err)
	if err != nil {
		if a.readerPermits != nil {
			a.readerPermits <- struct{}{}
		}
		return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, err))
	}
	if a.lineage != nil {
		if _, err := a.fenceReaderIdentity(ctx, conn, member, nil); err != nil {
			if errors.Is(err, ErrWrongTopology) {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
			_ = conn.Close()
			if a.readerPermits != nil {
				a.readerPermits <- struct{}{}
			}
			return nil, err
		}
	}
	return &readerConnection{Conn: conn, permits: a.readerPermits, member: member}, nil
}

func (a *Access) borrowLSNFencedFleet(ctx context.Context) (*readerConnection, error) {
	if a.allocator == nil {
		return a.borrowLSNFencedFrom(ctx, a.readerMembers[0].pool, &a.readerMembers[0])
	}
	eligible := append([]int(nil), a.memberOrder(1)...)
	var lastErr error
	for len(eligible) > 0 && ctx.Err() == nil {
		reserveStarted := time.Now()
		reservation, err := a.allocator.reserve(ctx, eligible, 1)
		if err != nil {
			a.observe(ctx, "reader", StageReaderBorrow, reserveStarted, err)
			lastErr = err
			break
		}
		member := &a.readerMembers[reservation.member]
		tryCtx, stop := fleetAttemptContext(ctx, len(eligible))
		conn, attemptErr := a.borrowLSNFencedMember(tryCtx, member, reservation)
		stop()
		a.observeMemberAttempt(member.ordinal, attemptErr)
		if attemptErr == nil {
			return conn, nil
		}
		reservation.Release()
		lastErr = attemptErr
		eligible = removeEligibleMember(eligible, reservation.member)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lastErr == nil {
		lastErr = ErrReaderUnavailable
	}
	return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, lastErr))
}

func (a *Access) borrowLSNFencedMember(
	ctx context.Context,
	member *physicalReaderMember,
	reservation *readerReservation,
) (*readerConnection, error) {
	if err := ctx.Err(); err != nil {
		return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, err))
	}
	borrowed := time.Now()
	conn, err := member.pool.Conn(ctx)
	a.observe(ctx, "reader", StageReaderBorrow, borrowed, err)
	if err != nil {
		return nil, privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, err))
	}
	if a.lineage != nil {
		if _, err := a.fenceReaderIdentity(ctx, conn, member, nil); err != nil {
			if errors.Is(err, ErrWrongTopology) {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
			_ = conn.Close()
			return nil, err
		}
	}
	return &readerConnection{Conn: conn, reservation: reservation, member: member}, nil
}

func removeEligibleMember(eligible []int, target int) []int {
	out := eligible[:0]
	for _, memberIdx := range eligible {
		if memberIdx != target {
			out = append(out, memberIdx)
		}
	}
	return out
}

func (a *Access) waitStandbyLSN(ctx context.Context, conn *sql.Conn, minLSN string) (bool, error) {
	started := time.Now()
	var finalErr error
	defer func() { a.observe(ctx, "reader", StageReaderReplay, started, finalErr) }()

	ticker := time.NewTicker(lsnFencedPollInterval)
	defer ticker.Stop()

	for {
		var inRecovery bool
		var caughtUp bool
		err := conn.QueryRowContext(ctx, lsnFencedReplayProbeSQL, minLSN).Scan(&inRecovery, &caughtUp)
		if err != nil {
			if ctx.Err() != nil {
				finalErr = ctx.Err()
				return false, nil
			}
			finalErr = err
			return false, err
		}
		if !inRecovery {
			finalErr = ErrWrongTopology
			return false, ErrWrongTopology
		}
		if caughtUp {
			return true, nil
		}
		select {
		case <-ctx.Done():
			finalErr = context.DeadlineExceeded
			return false, nil
		case <-ticker.C:
		}
	}
}

func (a *Access) runLSNFencedStandbyTx(
	ctx context.Context,
	conn *readerConnection,
	fn func(context.Context, db.Queryer) error,
) error {
	defer func() { _ = conn.Close() }()

	// Read the backend identity before the transaction exists. Once ctx can
	// cancel an open Tx, database/sql may close conn from its own goroutine,
	// and conn must not be in use then (#12525).
	identity := readerBackendIdentity{}
	if a.readerQueryStartObserver(ctx) != nil {
		identity = captureReaderBackendIdentity(conn.Conn)
	}
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	ctrlStarted := time.Now()
	if _, err := tx.ExecContext(ctx, "SET LOCAL default_transaction_read_only = on"); err != nil {
		a.observe(ctx, "reader", StageTransactionControl, ctrlStarted, err)
		return err
	}
	stmtTimeoutMs := max(int64(1), a.effectiveStandbyStatementTimeout().Milliseconds())
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", stmtTimeoutMs)); err != nil {
		a.observe(ctx, "reader", StageTransactionControl, ctrlStarted, err)
		return err
	}
	a.observe(ctx, "reader", StageTransactionControl, ctrlStarted, nil)

	a.recordReaderQueryStart(ctx, identity)
	bizStarted := time.Now()
	err = fn(ctx, lsnFencedTxQueryer{tx: tx})
	a.observe(ctx, "reader", StageBusinessQuery, bizStarted, err)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (a *Access) runLSNFencedPrimary(
	ctx context.Context,
	fn func(context.Context, db.Queryer) error,
) error {
	tx, err := a.writer.BeginTx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return fmt.Errorf("begin primary LSN-fenced fallback transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if err := fn(ctx, lsnFencedTxQueryer{tx: tx}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit primary LSN-fenced fallback transaction: %w", err)
	}
	committed = true
	return nil
}

type lsnFencedTxQueryer struct {
	tx *sql.Tx
}

func (q lsnFencedTxQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.tx.QueryContext(ctx, query, args...)
}

// isStandbyFallbackError reports whether err from a standby transaction is a
// standby, recovery, transport, timeout, or serialization failure that should
// transparently fall back to the primary (#11938). Deterministic callback or
// application errors return false so ReadAtOrAfterLSN propagates them directly
// without retrying on the primary. Callers must check parent ctx.Err() != nil
// before calling this helper so caller cancellation or deadline expiry never
// triggers fallback.
func isStandbyFallbackError(err error) bool {
	if err == nil {
		return false
	}
	if isSQLState40001(err) {
		return true
	}
	if errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return isStandbyFallbackSQLState(pgErr.Code)
	}
	return false
}

func isStandbyFallbackSQLState(code string) bool {
	if code == "25006" {
		return true
	}
	if len(code) < 2 {
		return false
	}
	switch code[:2] {
	case "08", "40", "53", "57", "58":
		return true
	default:
		return false
	}
}

func isSQLState40001(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "40001" {
		return true
	}
	for current := err; current != nil; {
		if strings.Contains(current.Error(), "40001") {
			return true
		}
		unwrapped, ok := current.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		current = unwrapped.Unwrap()
	}
	return false
}
