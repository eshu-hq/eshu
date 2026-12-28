// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

// leaderTxProbe is a driver.Connector for the lock-session transaction tests
// (#12525). Like pgx/v5/stdlib behind boundederr, its connections implement no
// driver.Validator, so database/sql discards the session whenever it rolls a
// cancelled Tx back from its own goroutine.
type leaderTxProbe struct {
	mu         sync.Mutex
	counted    leaderTxCounts
	rolledBack chan struct{} // receives one value as a driver rollback starts
	// rollbackStall, when set, delays a driver rollback by the returned time.
	rollbackStall func() time.Duration
	// setTimeoutErr, when set, fails SET LOCAL statement_timeout ExecContext calls.
	setTimeoutErr error
}

// leaderTxCounts is what the probe's driver saw. The *Conn fields hold the id
// of the connection that last ran that step.
type leaderTxCounts struct {
	opened, closed, begins, commits, rollbacks int
	lockConn, txConn, unlockConn               int
	setTimeouts                                []string
}

func newLeaderTxProbe() *leaderTxProbe {
	return &leaderTxProbe{rolledBack: make(chan struct{}, 1)}
}

func (p *leaderTxProbe) Connect(context.Context) (driver.Conn, error) {
	var id int
	p.record(func(c *leaderTxCounts) { c.opened++; id = c.opened })
	return &leaderTxProbeConn{probe: p, id: id}, nil
}

func (p *leaderTxProbe) Driver() driver.Driver { return supportsLockProbeDriver{} }

func (p *leaderTxProbe) record(update func(*leaderTxCounts)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	update(&p.counted)
}

func (p *leaderTxProbe) counts() leaderTxCounts {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counted
}

type leaderTxProbeConn struct {
	probe *leaderTxProbe
	id    int
}

func (c *leaderTxProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}

func (c *leaderTxProbeConn) Close() error {
	c.probe.record(func(n *leaderTxCounts) { n.closed++ })
	return nil
}

func (c *leaderTxProbeConn) Begin() (driver.Tx, error) {
	c.probe.record(func(n *leaderTxCounts) { n.begins++; n.txConn = c.id })
	return leaderTxProbeTx{probe: c.probe}, nil
}

func (c *leaderTxProbeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "pg_try_advisory_lock"):
		c.probe.record(func(n *leaderTxCounts) { n.lockConn = c.id })
	case strings.Contains(query, "pg_advisory_unlock"):
		c.probe.record(func(n *leaderTxCounts) { n.unlockConn = c.id })
	default:
		return nil, errors.New("unexpected query: " + query)
	}
	return &leaderTxProbeRows{}, nil
}

func (c *leaderTxProbeConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "SET LOCAL statement_timeout") {
		c.probe.record(func(n *leaderTxCounts) {
			n.setTimeouts = append(n.setTimeouts, query)
		})
		if c.probe.setTimeoutErr != nil {
			return nil, c.probe.setTimeoutErr
		}
		return driver.RowsAffected(0), nil
	}
	return nil, errors.New("unexpected exec: " + query)
}

var _ driver.ExecerContext = (*leaderTxProbeConn)(nil)

type leaderTxProbeRows struct{ done bool }

func (*leaderTxProbeRows) Columns() []string { return []string{"result"} }
func (*leaderTxProbeRows) Close() error      { return nil }
func (r *leaderTxProbeRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = true
	return nil
}

type leaderTxProbeTx struct{ probe *leaderTxProbe }

func (t leaderTxProbeTx) Commit() error {
	t.probe.record(func(n *leaderTxCounts) { n.commits++ })
	return nil
}

func (t leaderTxProbeTx) Rollback() error {
	t.probe.record(func(n *leaderTxCounts) { n.rollbacks++ })
	select {
	case t.probe.rolledBack <- struct{}{}:
	default:
	}
	if t.probe.rollbackStall != nil {
		// Spin, not sleep: the interleaving under test is microseconds wide.
		for stall, start := t.probe.rollbackStall(), time.Now(); time.Since(start) < stall; {
		}
	}
	return nil
}

// runLeaderPass runs fn as the body of one elected leader pass, the way every
// reducer maintenance loop on the lock session does.
func runLeaderPass(
	ctx context.Context,
	database *sql.DB,
	fn func(context.Context, packageManifestBackfillConn) error,
) (bool, error) {
	return withSessionAdvisoryLeadership(ctx, database, 5318, 1, "leader tx test",
		func(passCtx context.Context, conn *sql.Conn) error {
			return fn(passCtx, packageManifestBackfillConn{conn: conn})
		})
}

// assertLockSessionKept proves the unlock ran on the locking session and that
// the session went back to the pool instead of being discarded.
func assertLockSessionKept(t *testing.T, got leaderTxCounts) {
	t.Helper()
	if got.unlockConn != got.lockConn || got.lockConn == 0 {
		t.Errorf("unlock ran on connection %d, lock on %d; want the same session", got.unlockConn, got.lockConn)
	}
	if got.closed != 0 || got.opened != 1 {
		t.Errorf("connections opened=%d closed=%d, want the one lock session kept", got.opened, got.closed)
	}
}

// TestLeaderSessionTxCancelLeavesTheSessionToTheCaller is the #12525 invariant:
// cancelling the pass must not let any other goroutine end the transaction,
// because that discards and closes the lock session under the deferred unlock.
func TestLeaderSessionTxCancelLeavesTheSessionToTheCaller(t *testing.T) {
	t.Parallel()
	probe := newLeaderTxProbe()
	database := sql.OpenDB(probe)
	defer func() { _ = database.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ran, err := runLeaderPass(ctx, database, func(passCtx context.Context, conn packageManifestBackfillConn) error {
		tx, err := conn.Begin(passCtx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		cancel()
		select {
		case <-probe.rolledBack:
			t.Error("transaction was rolled back off the caller goroutine")
		case <-time.After(200 * time.Millisecond):
		}
		return passCtx.Err()
	})

	if !ran || !errors.Is(err, context.Canceled) {
		t.Fatalf("pass ran=%v err=%v, want ran with context.Canceled", ran, err)
	}
	if strings.Contains(err.Error(), "release leader tx test lock") {
		t.Errorf("unlock failed on a healthy session: %v", err)
	}
	got := probe.counts()
	if got.rollbacks != 1 || got.commits != 0 {
		t.Errorf("rollbacks=%d commits=%d, want one rollback from the caller", got.rollbacks, got.commits)
	}
	if got.txConn != got.lockConn {
		t.Errorf("transaction ran on connection %d, lock on %d", got.txConn, got.lockConn)
	}
	assertLockSessionKept(t, got)
}

// TestLeaderSessionTxCommit proves Commit keeps database/sql's contract: a live
// pass commits, and a cancelled pass rolls back and reports the context error.
// The cancelled case rolls back inside Commit because not every backfill on
// this session rolls back after a failed commit.
func TestLeaderSessionTxCommit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		cancelPass    bool
		wantErr       error
		wantCommits   int
		wantRollbacks int
	}{
		{name: "live pass commits", wantCommits: 1},
		{name: "cancelled pass rolls back", cancelPass: true, wantErr: context.Canceled, wantRollbacks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe := newLeaderTxProbe()
			database := sql.OpenDB(probe)
			defer func() { _ = database.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ran, err := runLeaderPass(ctx, database, func(passCtx context.Context, conn packageManifestBackfillConn) error {
				tx, err := conn.Begin(passCtx)
				if err != nil {
					return err
				}
				if tc.cancelPass {
					cancel()
				}
				// No deferred rollback: Commit alone must end the transaction,
				// or releasing the session would block forever.
				return tx.Commit()
			})

			if !ran || !errors.Is(err, tc.wantErr) {
				t.Fatalf("pass ran=%v err=%v, want ran with %v", ran, err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "release leader tx test lock") {
				t.Errorf("unlock failed on a healthy session: %v", err)
			}
			got := probe.counts()
			if got.commits != tc.wantCommits || got.rollbacks != tc.wantRollbacks {
				t.Errorf("commits=%d rollbacks=%d, want %d and %d", got.commits, got.rollbacks, tc.wantCommits, tc.wantRollbacks)
			}
			assertLockSessionKept(t, got)
		})
	}
}

// TestLeaderSessionTxBeginRefusesCancelledPass keeps a cancelled pass from
// opening a transaction now that the Tx does not carry the pass context.
func TestLeaderSessionTxBeginRefusesCancelledPass(t *testing.T) {
	t.Parallel()
	probe := newLeaderTxProbe()
	database := sql.OpenDB(probe)
	defer func() { _ = database.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := runLeaderPass(ctx, database, func(passCtx context.Context, conn packageManifestBackfillConn) error {
		cancel()
		tx, err := conn.Begin(passCtx)
		if err == nil {
			_ = tx.Rollback()
		}
		return err
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Begin on a cancelled pass: err=%v, want context.Canceled", err)
	}
	got := probe.counts()
	if got.begins != 0 {
		t.Errorf("driver transactions begun = %d, want 0", got.begins)
	}
	assertLockSessionKept(t, got)
}

// TestLeaderSessionTxCancelNeverPanicsUnlock drives the interleaving that
// panicked CI: the pass is cancelled with a transaction open and the deferred
// unlock follows at once. database/sql's Conn.grabConn checks "closed" before
// it takes the close lock, so a concurrent close in that gap yields a nil
// driver connection. The gap is narrow, hence many passes: before the fix
// under 1% of passes panicked and most of the rest lost the unlock.
func TestLeaderSessionTxCancelNeverPanicsUnlock(t *testing.T) {
	const passes = 5000
	probe := newLeaderTxProbe()
	probe.rollbackStall = func() time.Duration { return time.Duration(rand.Int64N(int64(5 * time.Microsecond))) }
	database := sql.OpenDB(probe)
	defer func() { _ = database.Close() }()

	panics, unlockFailures := 0, 0
	var firstPanic any
	for range passes {
		select {
		case <-probe.rolledBack:
		default:
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					panics++
					if firstPanic == nil {
						firstPanic = recovered
					}
				}
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := runLeaderPass(ctx, database, func(passCtx context.Context, conn packageManifestBackfillConn) error {
				tx, err := conn.Begin(passCtx)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				cancel()
				// Let an off-goroutine rollback, if one exists, start first.
				// Spin, so this goroutine reaches the unlock right behind it.
				for start := time.Now(); len(probe.rolledBack) == 0 && time.Since(start) < 100*time.Microsecond; {
				}
				return passCtx.Err()
			})
			if err != nil && strings.Contains(err.Error(), "release leader tx test lock") {
				unlockFailures++
			}
		}()
	}

	if panics != 0 || unlockFailures != 0 {
		t.Fatalf("over %d cancelled passes: %d unlock panics, %d unlock failures; first panic: %v",
			passes, panics, unlockFailures, firstPanic)
	}
}

// TestLeaderSessionTxStatementTimeout verifies that Begin enforces SET LOCAL
// statement_timeout by default, honors custom/clamped/disabled timeouts, and
// rolls back cleanly on SET LOCAL failure while keeping the lock session open
// for pg_advisory_unlock (#12922).
func TestLeaderSessionTxStatementTimeout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		timeout time.Duration
		wantSQL string
	}{
		{name: "default_60s", timeout: 0, wantSQL: "SET LOCAL statement_timeout = '60000ms'"},
		{name: "custom_5s", timeout: 5 * time.Second, wantSQL: "SET LOCAL statement_timeout = '5000ms'"},
		{name: "sub_millisecond_clamped_to_1ms", timeout: 500 * time.Microsecond, wantSQL: "SET LOCAL statement_timeout = '1ms'"},
		{name: "negative_disables", timeout: -1, wantSQL: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe := newLeaderTxProbe()
			database := sql.OpenDB(probe)
			defer func() { _ = database.Close() }()

			ran, err := withSessionAdvisoryLeadership(context.Background(), database, 5318, 1, "timeout test",
				func(passCtx context.Context, conn *sql.Conn) error {
					bound := packageManifestBackfillConn{conn: conn, statementTimeout: tc.timeout}
					tx, err := bound.Begin(passCtx)
					if err != nil {
						return err
					}
					return tx.Commit()
				})
			if !ran || err != nil {
				t.Fatalf("pass ran=%v err=%v, want (true, nil)", ran, err)
			}
			got := probe.counts()
			if tc.wantSQL == "" {
				if len(got.setTimeouts) != 0 {
					t.Fatalf("setTimeouts = %q, want none", got.setTimeouts)
				}
			} else if len(got.setTimeouts) != 1 || got.setTimeouts[0] != tc.wantSQL {
				t.Fatalf("setTimeouts = %q, want [%q]", got.setTimeouts, tc.wantSQL)
			}
			assertLockSessionKept(t, got)
		})
	}

	t.Run("rolls_back_cleanly_when_set_local_fails", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("server rejected SET LOCAL")
		probe := newLeaderTxProbe()
		probe.setTimeoutErr = sentinel
		database := sql.OpenDB(probe)
		defer func() { _ = database.Close() }()

		ran, err := runLeaderPass(context.Background(), database, func(passCtx context.Context, conn packageManifestBackfillConn) error {
			tx, err := conn.Begin(passCtx)
			if err == nil {
				_ = tx.Rollback()
				return errors.New("expected Begin to fail when SET LOCAL fails")
			}
			return err
		})
		if !ran || !errors.Is(err, sentinel) {
			t.Fatalf("pass ran=%v err=%v, want ran wrapping %v", ran, err, sentinel)
		}
		if strings.Contains(err.Error(), "release leader tx test lock") {
			t.Fatalf("unlock failed after SET LOCAL error: %v", err)
		}
		got := probe.counts()
		if got.begins != 1 || got.rollbacks != 1 || got.commits != 0 {
			t.Fatalf("tx counts begins=%d rollbacks=%d commits=%d, want 1/1/0", got.begins, got.rollbacks, got.commits)
		}
		assertLockSessionKept(t, got)
	})
}
