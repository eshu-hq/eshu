// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// txCancelObserver cancels the request whenever the query-start observer is
// consulted while the standby read transaction is open.
type txCancelObserver struct {
	*lsnFencedSpyObserver
	standby    *lsnFencedFixtureConn
	rolledBack chan struct{} // receives one value as the standby tx rolls back
	cancel     context.CancelFunc
}

func (o *txCancelObserver) recordsReaderQueryStart(context.Context) bool {
	// SET LOCAL is the first thing sent inside the standby transaction.
	o.standby.mu.Lock()
	txOpen := len(o.standby.execStmts) > 0
	o.standby.mu.Unlock()
	if !txOpen {
		return true
	}
	o.cancel()
	// Spin until database/sql's own rollback starts, then land a varied short
	// distance behind it, where its close of the connection runs.
	for start := time.Now(); len(o.rolledBack) == 0 && time.Since(start) < 100*time.Microsecond; {
	}
	for stall, start := time.Duration(rand.Int64N(int64(3*time.Microsecond))), time.Now(); time.Since(start) < stall; {
	}
	return true
}

func (*txCancelObserver) recordReaderQueryStart(context.Context, int64, readerBackendIdentity) {}

// TestLSNFencedStandbyReadCancelNeverPanics covers the reader-path form of
// #12525: the request is cancelled while the standby transaction is open, so
// database/sql discards the connection from its own goroutine. Nothing may be
// using the pinned *sql.Conn at that moment, or Conn.grabConn can hand out a
// nil driver connection.
func TestLSNFencedStandbyReadCancelNeverPanics(t *testing.T) {
	const passes = 5000
	standby := &lsnFencedFixtureConn{role: "standby", recovery: true, caughtUp: true, systemID: "7"}
	primary := &lsnFencedFixtureConn{role: "primary", systemID: "7"}
	observer := &txCancelObserver{
		lsnFencedSpyObserver: newLSNFencedSpyObserver(),
		standby:              standby,
		rolledBack:           make(chan struct{}, 1),
	}
	standby.onRollback = func() {
		select {
		case observer.rolledBack <- struct{}{}:
		default:
		}
	}
	access := newLSNFencedFixtureAccess(t, ReadRoutingLSNFenced, primary, standby, observer)

	panics := 0
	var firstPanic any
	for range passes {
		select {
		case <-observer.rolledBack:
		default:
		}
		standby.mu.Lock()
		standby.execStmts = standby.execStmts[:0]
		standby.mu.Unlock()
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
			observer.cancel = cancel
			err := access.ReadAtOrAfterLSN(ctx, "0/1", func(readCtx context.Context, q db.Queryer) error {
				_, err := queryFixtureRole(readCtx, q)
				return err
			})
			if err == nil {
				t.Error("cancelled standby read reported success")
			}
		}()
		if t.Failed() {
			break
		}
	}

	if panics != 0 {
		t.Fatalf("%d of %d cancelled standby reads panicked; first panic: %v", panics, passes, firstPanic)
	}
	if standby.businessQueries.Load() != 0 {
		t.Errorf("business queries = %d, want 0 after cancellation", standby.businessQueries.Load())
	}
	if got := observer.count(LSNFencedDecisionStandbyHit); got != 0 {
		t.Errorf("standby hits = %d, want 0", got)
	}
}
