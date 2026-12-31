// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// flightQueryer is a query-text-routing fake for the shared-flight tests of
// IdentityEpochCache (#7805). The epoch probe returns whatever epoch the test
// last stored; the single load page blocks on gate so a test can pile callers
// onto one in-flight load, move the epoch, and only then let the load finish.
// Each load returns one row whose fact id names the load that produced it
// ("fact-load-1", "fact-load-2", ...), so a test can tell which flight a caller
// was served from.
type flightQueryer struct {
	epoch       atomic.Int64
	probeCalls  atomic.Int64
	loadCalls   atomic.Int64
	loadStarted chan struct{}
	gate        chan struct{}
	// loadGates overrides gate for the numbered load (1-based). A test sets it
	// before the first call and never mutates it afterwards.
	loadGates map[int64]chan struct{}
	loadErr   error
	// loadPanic makes a load panic once its gate opens.
	loadPanic bool
	// parkProbeCall, when non-zero, parks the numbered epoch probe (1-based)
	// AFTER it has read the epoch value: it signals probeReached, waits for
	// probeRelease, then returns the value it read. A test uses it to hold a
	// leader between its validating post-load probe and the end of its flight.
	parkProbeCall int64
	probeReached  chan struct{}
	probeRelease  chan struct{}
	// failProbeAfterLoad makes the first epoch probe issued after a load page
	// has been served return an error (once). That is the leader's validating
	// post-load probe; waiters probe before the load is released.
	failProbeAfterLoad bool
	loadsServed        atomic.Int64
	probeFailed        atomic.Bool
}

func newFlightQueryer(epoch int64) *flightQueryer {
	q := &flightQueryer{
		loadStarted: make(chan struct{}, 16),
		gate:        make(chan struct{}),
	}
	q.epoch.Store(epoch)
	return q
}

func (q *flightQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("flightQueryer: unexpected ExecContext call")
}

func (q *flightQueryer) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	if !isIdentityLoadQuery(query) {
		n := q.probeCalls.Add(1)
		if q.failProbeAfterLoad && q.loadsServed.Load() > 0 && q.probeFailed.CompareAndSwap(false, true) {
			return nil, errors.New("probe unavailable")
		}
		epoch := q.epoch.Load()
		if q.parkProbeCall != 0 && n == q.parkProbeCall {
			q.probeReached <- struct{}{}
			<-q.probeRelease
		}
		return &queueFakeRows{rows: [][]any{{
			epoch,
			sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
			"",
		}}}, nil
	}

	n := q.loadCalls.Add(1)
	q.loadStarted <- struct{}{}
	gate := q.gate
	if g, ok := q.loadGates[n]; ok {
		gate = g
	}
	select {
	case <-gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if q.loadPanic {
		panic("identity load exploded")
	}
	q.loadsServed.Add(1)
	if q.loadErr != nil {
		return nil, q.loadErr
	}
	return &queueFakeRows{rows: [][]any{{
		fmt.Sprintf("fact-load-%d", n), "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}}}, nil
}
