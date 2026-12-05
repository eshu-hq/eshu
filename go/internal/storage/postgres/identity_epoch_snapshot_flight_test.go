// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// snapshotFlightDB simulates a ReadOnlyRepeatableReadBeginner database for
// IdentityEpochCache.leadSnapshot singleflight concurrency tests (#12035).
type snapshotFlightDB struct {
	epoch atomic.Int64

	beginCalls    atomic.Int64
	commitCalls   atomic.Int64
	rollbackCalls atomic.Int64

	pageStarted   chan struct{}
	pageGate      chan struct{}
	pageGates     map[int64]chan struct{}
	pageErr       error
	pageErrOn     int64 // 0 means every call when pageErr != nil
	probeStarted  chan struct{}
	probeGate     chan struct{}
	probeOnCancel func(attempt int64) error
}

func newSnapshotFlightDB(epoch int64) *snapshotFlightDB {
	q := &snapshotFlightDB{
		pageStarted:  make(chan struct{}, 16),
		pageGate:     make(chan struct{}),
		probeStarted: make(chan struct{}, 16),
	}
	q.epoch.Store(epoch)
	return q
}

func (q *snapshotFlightDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("snapshotFlightDB: unexpected ExecContext")
}

func (q *snapshotFlightDB) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "LIMIT") {
		return nil, errors.New("snapshotFlightDB: page query must run inside RR transaction")
	}
	return snapshotProbeRows(q.epoch.Load()), nil
}

func (q *snapshotFlightDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	n := q.beginCalls.Add(1)
	return &snapshotFlightTx{db: q, attempt: n, snapEpoch: q.epoch.Load()}, nil
}

type snapshotFlightTx struct {
	db        *snapshotFlightDB
	attempt   int64
	snapEpoch int64
}

func (t *snapshotFlightTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("snapshotFlightTx: unexpected ExecContext")
}

func (t *snapshotFlightTx) Commit() error {
	t.db.commitCalls.Add(1)
	return nil
}

func (t *snapshotFlightTx) Rollback() error {
	t.db.rollbackCalls.Add(1)
	return nil
}

func (t *snapshotFlightTx) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "LIMIT") {
		t.db.pageStarted <- struct{}{}
		gate := t.db.pageGate
		if g, ok := t.db.pageGates[t.attempt]; ok {
			gate = g
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if t.db.pageErr != nil && (t.db.pageErrOn == 0 || t.db.pageErrOn == t.attempt) {
			return nil, t.db.pageErr
		}
		return &queueFakeRows{rows: [][]any{{
			fmt.Sprintf("fact-rr-%d-ep%d", t.attempt, t.snapEpoch),
			"scope-1", "gen-1",
			"oci_registry.image_tag_observation", "stable-1", "1.0.0",
			"oci_registry", int64(0), "reported", "oci_registry",
			"source-1", "uri://example", "rec-1",
			time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
			false, []byte(`{}`),
		}}}, nil
	}

	if t.db.probeGate != nil && t.attempt == 1 {
		t.db.probeStarted <- struct{}{}
		select {
		case <-t.db.probeGate:
		case <-ctx.Done():
			if t.db.probeOnCancel != nil {
				return nil, t.db.probeOnCancel(t.attempt)
			}
			return nil, ctx.Err()
		}
	}
	return snapshotProbeRows(t.snapEpoch), nil
}

func snapshotProbeRows(epoch int64) *queueFakeRows {
	return &queueFakeRows{rows: [][]any{{
		epoch,
		sql.NullTime{Time: time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), Valid: true},
		fmt.Sprintf("fp-%d", epoch),
	}}}
}

func newSnapshotFlightStore(t *testing.T, database db.ExecQueryer) (*FactStore, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-rr-flight"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	cache, err := NewIdentityEpochCache(inst, 0)
	if err != nil {
		t.Fatalf("NewIdentityEpochCache: %v", err)
	}
	return NewFactStoreWithIdentityCache(database, cache), reader
}

func awaitSignal(t *testing.T, name string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", name)
	}
}

// TestIdentityEpochCacheSnapshotLeaderPageCancelWaiterRetries proves that when
// the leader's context cancels during a snapshot page read, the leader receives
// context.Canceled, the snapshot rolls back, and parked waiters record
// leader_canceled and retry in a fresh snapshot rather than receiving an error.
func TestIdentityEpochCacheSnapshotLeaderPageCancelWaiterRetries(t *testing.T) {
	t.Parallel()

	dbFake := newSnapshotFlightDB(1)
	gate2 := make(chan struct{})
	close(gate2)
	dbFake.pageGates = map[int64]chan struct{}{
		1: make(chan struct{}),
		2: gate2,
	}
	store, reader := newSnapshotFlightStore(t, dbFake)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderCh := startFlightCaller(leaderCtx, store)
	awaitSignal(t, "leader page start", dbFake.pageStarted)

	waiterCh := startFlightCaller(context.Background(), store)
	awaitFlightWaiters(t, store.identityCache, 1)

	cancelLeader()

	leader := collectFlightCaller(t, "leader", leaderCh)
	if !errors.Is(leader.err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled", leader.err)
	}
	waiter := collectFlightCaller(t, "waiter", waiterCh)
	if waiter.err != nil {
		t.Fatalf("waiter err = %v, want nil after retry", waiter.err)
	}
	if len(waiter.rows) != 1 || waiter.rows[0].FactID != "fact-rr-2-ep1" {
		t.Fatalf("waiter rows = %+v, want [fact-rr-2-ep1]", waiter.rows)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_flight_waiter_total", "outcome")[identityWaiterLeaderCanceled]; got != 1 {
		t.Fatalf("flight_waiter_total{outcome=leader_canceled} = %d, want 1", got)
	}
	if dbFake.beginCalls.Load() != 2 || dbFake.rollbackCalls.Load() != 1 || dbFake.commitCalls.Load() != 1 {
		t.Fatalf("tx begin/commit/rollback = %d/%d/%d, want 2/1/1",
			dbFake.beginCalls.Load(), dbFake.commitCalls.Load(), dbFake.rollbackCalls.Load())
	}
}

// TestIdentityEpochCacheSnapshotLeader57014ProbeCancelClassifiesAsLeaderCancel
// proves #12035 F-05: when the leader's context cancels during the in-snapshot
// epoch probe and Postgres returns SQLSTATE 57014 (not wrapping
// context.Canceled), leadSnapshot classifies it as leaderCanceled rather than
// probe_error / identity_epoch_unstable or shared_error, so parked waiters
// retry cleanly and passthrough_total{reason=probe_error} remains 0.
func TestIdentityEpochCacheSnapshotLeader57014ProbeCancelClassifiesAsLeaderCancel(t *testing.T) {
	t.Parallel()

	dbFake := newSnapshotFlightDB(1)
	close(dbFake.pageGate)
	dbFake.probeGate = make(chan struct{})
	dbFake.probeOnCancel = func(int64) error {
		return &pgconn.PgError{Code: "57014", Message: "canceling statement due to user request"}
	}
	store, reader := newSnapshotFlightStore(t, dbFake)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderCh := startFlightCaller(leaderCtx, store)
	awaitSignal(t, "leader snapshot probe start", dbFake.probeStarted)

	waiterCh := startFlightCaller(context.Background(), store)
	awaitFlightWaiters(t, store.identityCache, 1)

	cancelLeader()

	leader := collectFlightCaller(t, "leader", leaderCh)
	if !errors.Is(leader.err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled (not identity_epoch_unstable or raw 57014)", leader.err)
	}
	var unstable identityLoadUnstableError
	if errors.As(leader.err, &unstable) {
		t.Fatalf("leader err %v must not be classified as identityLoadUnstableError", leader.err)
	}
	waiter := collectFlightCaller(t, "waiter", waiterCh)
	if waiter.err != nil {
		t.Fatalf("waiter err = %v, want nil after retry", waiter.err)
	}
	if len(waiter.rows) != 1 || waiter.rows[0].FactID != "fact-rr-2-ep1" {
		t.Fatalf("waiter rows = %+v, want [fact-rr-2-ep1]", waiter.rows)
	}
	outcomes := sumByAttribute(t, reader, "eshu_dp_identity_cache_flight_waiter_total", "outcome")
	if outcomes[identityWaiterLeaderCanceled] != 1 || outcomes[identityWaiterTornSet] != 0 || outcomes[identityWaiterSharedError] != 0 {
		t.Fatalf("waiter outcomes = %v, want leader_canceled=1 torn_set=0 shared_error=0", outcomes)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_passthrough_total", "reason")[identityDiscardProbeError]; got != 0 {
		t.Fatalf("passthrough_total{reason=probe_error} = %d, want 0", got)
	}
}

// TestIdentityEpochCacheSnapshotSharedLoadError proves that a non-cancel page
// load error inside leadSnapshot rolls back the transaction and shares the
// error with joinable parked waiters (recording outcome=shared_error).
func TestIdentityEpochCacheSnapshotSharedLoadError(t *testing.T) {
	t.Parallel()

	dbFake := newSnapshotFlightDB(1)
	dbFake.pageErr = errors.New("snapshot page read failed")
	store, reader := newSnapshotFlightStore(t, dbFake)

	leaderCh := startFlightCaller(context.Background(), store)
	awaitSignal(t, "leader page start", dbFake.pageStarted)

	waiterCh := startFlightCaller(context.Background(), store)
	awaitFlightWaiters(t, store.identityCache, 1)

	close(dbFake.pageGate)

	leader := collectFlightCaller(t, "leader", leaderCh)
	waiter := collectFlightCaller(t, "waiter", waiterCh)
	if leader.err == nil || !strings.Contains(leader.err.Error(), "snapshot page read failed") {
		t.Fatalf("leader err = %v, want snapshot page read failed", leader.err)
	}
	if waiter.err == nil || !strings.Contains(waiter.err.Error(), "snapshot page read failed") {
		t.Fatalf("waiter err = %v, want shared snapshot page read failed", waiter.err)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_flight_waiter_total", "outcome")[identityWaiterSharedError]; got != 1 {
		t.Fatalf("flight_waiter_total{outcome=shared_error} = %d, want 1", got)
	}
	if dbFake.beginCalls.Load() != 1 || dbFake.rollbackCalls.Load() != 1 || dbFake.commitCalls.Load() != 0 {
		t.Fatalf("tx begin/commit/rollback = %d/%d/%d, want 1/0/1",
			dbFake.beginCalls.Load(), dbFake.commitCalls.Load(), dbFake.rollbackCalls.Load())
	}
}

// TestIdentityEpochCacheSnapshotStaleEpochWaiterLeadsFreshSnapshot proves that
// a caller whose pre-load probe sees a newer epoch than an in-flight RR
// snapshot does not receive the older snapshot's rows: it records stale_epoch,
// waits out the flight, and leads a fresh RR snapshot for the newer epoch.
func TestIdentityEpochCacheSnapshotStaleEpochWaiterLeadsFreshSnapshot(t *testing.T) {
	t.Parallel()

	dbFake := newSnapshotFlightDB(1)
	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	close(gate2)
	dbFake.pageGates = map[int64]chan struct{}{
		1: gate1,
		2: gate2,
	}
	store, reader := newSnapshotFlightStore(t, dbFake)

	leaderCh := startFlightCaller(context.Background(), store)
	awaitSignal(t, "leader page start", dbFake.pageStarted)

	// Advance epoch before waiter probes, so waiter observes epoch 2 != startEpoch 1.
	dbFake.epoch.Store(2)
	waiterCh := startFlightCaller(context.Background(), store)
	awaitFlightWaiters(t, store.identityCache, 1)

	close(gate1)

	leader := collectFlightCaller(t, "leader", leaderCh)
	if leader.err != nil || len(leader.rows) != 1 || leader.rows[0].FactID != "fact-rr-1-ep1" {
		t.Fatalf("leader = (rows=%+v, err=%v), want [fact-rr-1-ep1]", leader.rows, leader.err)
	}
	waiter := collectFlightCaller(t, "waiter", waiterCh)
	if waiter.err != nil || len(waiter.rows) != 1 || waiter.rows[0].FactID != "fact-rr-2-ep2" {
		t.Fatalf("waiter = (rows=%+v, err=%v), want [fact-rr-2-ep2]", waiter.rows, waiter.err)
	}
	if got := sumByAttribute(t, reader, "eshu_dp_identity_cache_flight_waiter_total", "outcome")[identityWaiterStaleEpoch]; got != 1 {
		t.Fatalf("flight_waiter_total{outcome=stale_epoch} = %d, want 1", got)
	}
	if dbFake.beginCalls.Load() != 2 || dbFake.commitCalls.Load() != 2 || dbFake.rollbackCalls.Load() != 0 {
		t.Fatalf("tx begin/commit/rollback = %d/%d/%d, want 2/2/0",
			dbFake.beginCalls.Load(), dbFake.commitCalls.Load(), dbFake.rollbackCalls.Load())
	}
}
