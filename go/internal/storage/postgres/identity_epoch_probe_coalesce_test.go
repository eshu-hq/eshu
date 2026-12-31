// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// probeCoalesceQueryer is a concurrency-safe fake for testing
// IdentityEpochCache probe coalescing, decoupled cancellation, and freshness
// barriers under -race (#12031).
type probeCoalesceQueryer struct {
	epoch         atomic.Int64
	probeCalls    atomic.Int64
	loadCalls     atomic.Int64
	probeStarted  chan int64
	probeGates    map[int64]chan struct{}
	probeCtxDone  chan int64
	loadGate      chan struct{}
	mu            sync.Mutex
	observedProbe []int64
}

func newProbeCoalesceQueryer(epoch int64) *probeCoalesceQueryer {
	q := &probeCoalesceQueryer{
		probeStarted: make(chan int64, 64),
		probeGates:   make(map[int64]chan struct{}),
		probeCtxDone: make(chan int64, 64),
		loadGate:     make(chan struct{}),
	}
	q.epoch.Store(epoch)
	return q
}

func (q *probeCoalesceQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("probeCoalesceQueryer: unexpected ExecContext")
}

func (q *probeCoalesceQueryer) QueryContext(ctx context.Context, query string, _ ...any) (db.Rows, error) {
	if isIdentityLoadQuery(query) {
		n := q.loadCalls.Add(1)
		select {
		case <-q.loadGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &queueFakeRows{rows: [][]any{{
			"fact-coalesce-load", "scope-1", "gen-1",
			"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
			"oci_registry", int64(0), "reported", "oci_registry",
			"source-key-1", "uri://example", "rec-1",
			time.Date(2026, 1, 1, 0, 0, int(n), 0, time.UTC),
			false,
			[]byte(`{}`),
		}}}, nil
	}

	n := q.probeCalls.Add(1)
	q.probeStarted <- n
	q.mu.Lock()
	gate := q.probeGates[n]
	q.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			q.probeCtxDone <- n
			return nil, ctx.Err()
		}
	}
	ep := q.epoch.Load()
	q.mu.Lock()
	q.observedProbe = append(q.observedProbe, ep)
	q.mu.Unlock()
	return &queueFakeRows{rows: [][]any{{
		ep,
		sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		"",
	}}}, nil
}

// TestIdentityEpochCacheCoalescesConcurrentProbesIntoOneDBQuery proves under
// -race that N concurrent get() callers arriving during an in-flight probe
// coalesce onto 1 DB probe rather than issuing N redundant probes (#12031).
func TestIdentityEpochCacheCoalescesConcurrentProbesIntoOneDBQuery(t *testing.T) {
	t.Parallel()

	q := newProbeCoalesceQueryer(1)
	probeGate := make(chan struct{})
	q.probeGates[1] = probeGate
	close(q.loadGate)
	store := newFactStoreWithCache(q, 0)

	// Pre-populate the cache on epoch 1 so all N callers hit the cache once
	// the single coalesced probe completes (keeping probe count isolated from
	// post-load validation probes).
	cache := store.identityCache
	cache.mu.Lock()
	cache.epoch = identityEpoch{
		count:         1,
		maxObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	cache.facts = []facts.Envelope{{FactID: "fact-cached-1"}}
	cache.mu.Unlock()

	const n = 32
	var wg sync.WaitGroup
	wg.Add(n)
	errs := make([]error, n)
	gotIDs := make([]string, n)

	// Start caller 0 first so probe #1 is deterministically in flight before
	// callers 1..n-1 join it.
	go func() {
		defer wg.Done()
		rows, err := store.ListActiveContainerImageIdentityFacts(context.Background())
		errs[0] = err
		if len(rows) > 0 {
			gotIDs[0] = rows[0].FactID
		}
	}()
	select {
	case <-q.probeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("probe #1 never started")
	}

	for i := 1; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			rows, err := store.ListActiveContainerImageIdentityFacts(context.Background())
			errs[idx] = err
			if len(rows) > 0 {
				gotIDs[idx] = rows[0].FactID
			}
		}(i)
	}

	// Wait until every remaining caller has joined the in-flight probe.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if q.probeCalls.Load() > 1 {
			close(probeGate)
			wg.Wait()
			t.Fatalf("concurrent callers issued %d DB probes, want 1", q.probeCalls.Load())
		}
		if cache.inFlightProbeWaiters() >= n {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := cache.inFlightProbeWaiters(); got != n {
		close(probeGate)
		wg.Wait()
		t.Fatalf("in-flight probe waiters = %d, want %d", got, n)
	}
	close(probeGate)
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("caller %d error = %v, want nil", i, errs[i])
		}
		if gotIDs[i] != "fact-cached-1" {
			t.Fatalf("caller %d fact = %q, want fact-cached-1", i, gotIDs[i])
		}
	}
	if got := q.probeCalls.Load(); got != 1 {
		t.Fatalf("DB probe calls = %d, want 1 for %d concurrent callers", got, n)
	}
}

// TestIdentityEpochCacheProbeCancelIsDecoupledAcrossWaiters proves (#12031):
// cancelling one waiter's context never aborts the shared probe for peers,
// while cancelling ALL waiters cancels the underlying DB probe context.
func TestIdentityEpochCacheProbeCancelIsDecoupledAcrossWaiters(t *testing.T) {
	t.Parallel()

	t.Run("leader cancel does not fail peer waiter", func(t *testing.T) {
		t.Parallel()
		q := newProbeCoalesceQueryer(1)
		probeGate := make(chan struct{})
		q.probeGates[1] = probeGate
		close(q.loadGate)
		store := newFactStoreWithCache(q, 0)
		cache := store.identityCache
		cache.mu.Lock()
		cache.epoch = identityEpoch{
			count:         1,
			maxObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		cache.facts = []facts.Envelope{{FactID: "fact-peer-ok"}}
		cache.mu.Unlock()

		leaderCtx, cancelLeader := context.WithCancel(context.Background())
		leaderOut := startFlightCaller(leaderCtx, store)
		select {
		case <-q.probeStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("leader probe never started")
		}

		peerOut := startFlightCaller(context.Background(), store)
		deadline := time.Now().Add(5 * time.Second)
		for cache.inFlightProbeWaiters() < 2 {
			if time.Now().After(deadline) {
				close(probeGate)
				t.Fatalf("peer never joined in-flight probe (waiters=%d)", cache.inFlightProbeWaiters())
			}
			time.Sleep(time.Millisecond)
		}

		cancelLeader()
		gotLeader := collectFlightCaller(t, "leader", leaderOut)
		if !errors.Is(gotLeader.err, context.Canceled) {
			close(probeGate)
			t.Fatalf("leader err = %v, want context.Canceled", gotLeader.err)
		}

		// The DB probe context must NOT have been cancelled while peer is alive.
		select {
		case n := <-q.probeCtxDone:
			t.Fatalf("DB probe #%d was cancelled while a peer waiter was still active", n)
		default:
		}

		close(probeGate)
		gotPeer := collectFlightCaller(t, "peer", peerOut)
		requireFactID(t, "peer", gotPeer, "fact-peer-ok")
		if got := q.probeCalls.Load(); got != 1 {
			t.Fatalf("DB probe calls = %d, want 1", got)
		}
	})

	t.Run("cancelling all waiters cancels underlying probe context", func(t *testing.T) {
		t.Parallel()
		q := newProbeCoalesceQueryer(1)
		probeGate := make(chan struct{})
		q.probeGates[1] = probeGate
		close(q.loadGate)
		store := newFactStoreWithCache(q, 0)
		cache := store.identityCache

		ctx1, cancel1 := context.WithCancel(context.Background())
		ctx2, cancel2 := context.WithCancel(context.Background())
		c1 := startFlightCaller(ctx1, store)
		select {
		case <-q.probeStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("probe never started")
		}
		c2 := startFlightCaller(ctx2, store)
		deadline := time.Now().Add(5 * time.Second)
		for cache.inFlightProbeWaiters() < 2 {
			if time.Now().After(deadline) {
				close(probeGate)
				t.Fatalf("second waiter never joined (waiters=%d)", cache.inFlightProbeWaiters())
			}
			time.Sleep(time.Millisecond)
		}

		cancel1()
		if got := collectFlightCaller(t, "c1", c1); !errors.Is(got.err, context.Canceled) {
			t.Fatalf("c1 err = %v, want context.Canceled", got.err)
		}
		select {
		case <-q.probeCtxDone:
			t.Fatal("probe cancelled prematurely after only 1 of 2 waiters cancelled")
		default:
		}

		cancel2()
		if got := collectFlightCaller(t, "c2", c2); !errors.Is(got.err, context.Canceled) {
			t.Fatalf("c2 err = %v, want context.Canceled", got.err)
		}
		select {
		case <-q.probeCtxDone:
		case <-time.After(5 * time.Second):
			close(probeGate)
			t.Fatal("underlying DB probe context was NOT cancelled after all waiters cancelled")
		}
	})
}

// TestIdentityEpochCacheProbeFreshnessBarrierNeverServesStaleProbe proves the
// arbiter-eshu freshness-barrier invariant (#12031): when a load flight finishes
// (or a barrier advances) while an older probe P1 is still in flight, callers
// arriving after the barrier MUST NOT join stale P1. Instead, all concurrent
// post-barrier callers coalesce onto ONE fresh probe P2 while P1's pre-barrier
// waiter still completes normally.
func TestIdentityEpochCacheProbeFreshnessBarrierNeverServesStaleProbe(t *testing.T) {
	t.Parallel()

	q := newProbeCoalesceQueryer(1)
	p1Gate := make(chan struct{})
	p2Gate := make(chan struct{})
	q.probeGates[1] = p1Gate
	q.probeGates[2] = p2Gate
	close(q.loadGate)
	store := newFactStoreWithCache(q, 0)
	cache := store.identityCache
	cache.mu.Lock()
	cache.epoch = identityEpoch{
		count:         2,
		maxObservedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	cache.facts = []facts.Envelope{{FactID: "fact-epoch-2"}}
	cache.mu.Unlock()

	// Start pre-barrier probe P1 (reads epoch 1 when released, or starts
	// before the flight finishes).
	preBarrierDone := make(chan identityEpoch, 1)
	preBarrierErr := make(chan error, 1)
	go func() {
		ep, _, err := cache.probeEpoch(context.Background(), store, 0)
		preBarrierDone <- ep
		preBarrierErr <- err
	}()
	select {
	case n := <-q.probeStarted:
		if n != 1 {
			t.Fatalf("first probe call = %d, want 1", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale pre-barrier probe P1 never started")
	}

	// Simulate a load flight finishing and advancing the freshness barrier,
	// while the DB epoch moves to 2.
	q.epoch.Store(2)
	flight := &identityFlight{done: make(chan struct{})}
	cache.finish(flight, nil)

	// Start 4 post-barrier callers in get() while P1 is STILL parked on p1Gate.
	// None may join stale P1; they must trigger fresh P2 and coalesce onto it.
	const postN = 4
	postCallers := make([]<-chan flightCaller, postN)
	postCallers[0] = startFlightCaller(context.Background(), store)
	select {
	case n := <-q.probeStarted:
		if n != 2 {
			t.Fatalf("post-barrier probe call = %d, want 2", n)
		}
	case <-time.After(5 * time.Second):
		close(p1Gate)
		close(p2Gate)
		t.Fatal("post-barrier caller joined stale P1 instead of starting fresh P2")
	}
	for i := 1; i < postN; i++ {
		postCallers[i] = startFlightCaller(context.Background(), store)
	}
	deadline := time.Now().Add(5 * time.Second)
	for cache.inFlightProbeWaiters() < postN {
		if time.Now().After(deadline) {
			close(p1Gate)
			close(p2Gate)
			t.Fatalf("post-barrier waiters = %d, want %d", cache.inFlightProbeWaiters(), postN)
		}
		time.Sleep(time.Millisecond)
	}

	// Release fresh P2 first (while P1 is STILL blocked!): all 4 post-barrier
	// callers must immediately succeed with epoch 2 from cache.
	close(p2Gate)
	for i, ch := range postCallers {
		requireFactID(t, "post-barrier caller", collectFlightCaller(t, "post", ch), "fact-epoch-2")
		_ = i
	}
	if got := q.probeCalls.Load(); got != 2 {
		close(p1Gate)
		t.Fatalf("DB probe calls = %d, want 2 (1 stale P1 + 1 coalesced fresh P2)", got)
	}

	// Finally release P1 and confirm the pre-barrier caller also completes cleanly.
	close(p1Gate)
	if err := <-preBarrierErr; err != nil {
		t.Fatalf("pre-barrier probe error = %v", err)
	}
	<-preBarrierDone
}

// TestProbeIdentityEpochLSNFencedRoutingAndFallback proves standby offload for
// both FactStore.probeIdentityEpoch and FactStore.ProbeContainerIdentityEpoch
// (#12031):
//  1. Nil lsnReader stays directly on s.database with zero pg_current_wal_lsn()
//     overhead (preserving existing FIFO fakeExecQueryer tests).
//  2. Configured lsnReader captures primary WAL LSN and routes through
//     ReadAtOrAfterLSN, recovering transparently from a standby SQLSTATE 40001
//     conflict via primary retry.
func TestProbeIdentityEpochLSNFencedRoutingAndFallback(t *testing.T) {
	t.Parallel()

	probeTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	conflict40001 := &pgconn.PgError{Code: "40001", Message: "canceling statement due to conflict with recovery"}

	t.Run("nil lsnReader queries primary directly without WAL LSN capture", func(t *testing.T) {
		t.Parallel()
		primaryDB := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				probeQueryRow(7, probeTime, "fp-primary"),
			},
		}
		store := NewFactStore(primaryDB)
		got, err := store.ProbeContainerIdentityEpoch(context.Background())
		if err != nil {
			t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
		}
		if got.EpochCount != 7 || got.EpochFingerprint != "fp-primary" {
			t.Fatalf("got %+v, want count=7 fp=fp-primary", got)
		}
		if len(primaryDB.queries) != 1 {
			t.Fatalf("primary queries = %d, want 1 (no pg_current_wal_lsn when lsnReader is nil)", len(primaryDB.queries))
		}
	})

	t.Run("configured lsnReader routes probe to standby and retries primary on 40001", func(t *testing.T) {
		t.Parallel()
		primaryLSNDB := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{{sql.NullString{String: "0/ABCD1234", Valid: true}}}},
			},
		}
		standbyQ := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{err: conflict40001},
			},
		}
		primaryFallbackQ := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				probeQueryRow(11, probeTime, "fp-standby-recovered"),
			},
		}
		lsnReader := &fakeRetryLSNReader{queryers: []db.Queryer{standbyQ, primaryFallbackQ}}
		store := NewFactStore(primaryLSNDB).WithLSNFencedReader(lsnReader)

		got, err := store.ProbeContainerIdentityEpoch(context.Background())
		if err != nil {
			t.Fatalf("ProbeContainerIdentityEpoch() error = %v", err)
		}
		if got.EpochCount != 11 || got.EpochFingerprint != "fp-standby-recovered" {
			t.Fatalf("got %+v, want count=11 fp=fp-standby-recovered", got)
		}
		if got.EpochMaxObservedAt == nil || !got.EpochMaxObservedAt.Equal(probeTime) {
			t.Fatalf("EpochMaxObservedAt = %v, want %v", got.EpochMaxObservedAt, probeTime)
		}
		if lsnReader.attempts != 2 {
			t.Fatalf("lsnReader attempts = %d, want 2 (standby 40001 -> primary fallback)", lsnReader.attempts)
		}
		if len(primaryLSNDB.queries) != 1 || !strings.Contains(primaryLSNDB.queries[0].query, "pg_current_wal_lsn") {
			t.Fatalf("expected 1 primary WAL LSN capture query, got %+v", primaryLSNDB.queries)
		}
	})
}

// TestIdentityEpochCacheProbeEpochMonotonicAndMinSeqFloor proves probeEpoch
// assigns strictly advancing sequence numbers when minSeq is below probeSeq+1
// and advances probeSeq up to minSeq when a caller requires a higher floor so
// concurrent peers with the same floor coalesce onto one DB probe.
func TestIdentityEpochCacheProbeEpochMonotonicAndMinSeqFloor(t *testing.T) {
	t.Parallel()

	q := newProbeCoalesceQueryer(1)
	close(q.loadGate)
	store := newFactStoreWithCache(q, 0)
	cache := store.identityCache

	_, seq1, err := cache.probeEpoch(context.Background(), store, 0)
	if err != nil {
		t.Fatalf("first probeEpoch error = %v", err)
	}
	if seq1 != 1 {
		t.Fatalf("first probeEpoch seq = %d, want 1", seq1)
	}
	<-q.probeStarted

	_, seq2, err := cache.probeEpoch(context.Background(), store, 0)
	if err != nil {
		t.Fatalf("second probeEpoch error = %v", err)
	}
	if seq2 != 2 {
		t.Fatalf("second probeEpoch seq = %d, want 2", seq2)
	}
	<-q.probeStarted

	gate := make(chan struct{})
	q.probeGates[3] = gate
	type probeRes struct {
		seq uint64
		err error
	}
	c1 := make(chan probeRes, 1)
	go func() {
		_, seq, pErr := cache.probeEpoch(context.Background(), store, 10)
		c1 <- probeRes{seq: seq, err: pErr}
	}()
	select {
	case n := <-q.probeStarted:
		if n != 3 {
			close(gate)
			t.Fatalf("probe call = %d, want 3", n)
		}
	case <-time.After(5 * time.Second):
		close(gate)
		t.Fatal("probe #3 never started")
	}

	c2 := make(chan probeRes, 1)
	go func() {
		_, seq, pErr := cache.probeEpoch(context.Background(), store, 10)
		c2 <- probeRes{seq: seq, err: pErr}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for cache.inFlightProbeWaiters() < 2 {
		if time.Now().After(deadline) {
			close(gate)
			t.Fatalf("waiters on minSeq=10 probe = %d, want 2 (probeCalls=%d)", cache.inFlightProbeWaiters(), q.probeCalls.Load())
		}
		time.Sleep(time.Millisecond)
	}
	close(gate)

	r1 := <-c1
	r2 := <-c2
	if r1.err != nil || r2.err != nil {
		t.Fatalf("minSeq=10 probe errors = (%v, %v), want nil", r1.err, r2.err)
	}
	if r1.seq != 10 || r2.seq != 10 {
		t.Fatalf("minSeq=10 probe seqs = (%d, %d), want (10, 10)", r1.seq, r2.seq)
	}
	if got := q.probeCalls.Load(); got != 3 {
		t.Fatalf("total DB probe calls = %d, want 3", got)
	}
}

type blockingCancelProbeQueryer struct {
	started chan int64
	release chan struct{}
	calls   atomic.Int64
}

func (q *blockingCancelProbeQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected ExecContext")
}

func (q *blockingCancelProbeQueryer) QueryContext(ctx context.Context, _ string, _ ...any) (db.Rows, error) {
	n := q.calls.Add(1)
	q.started <- n
	if n == 1 {
		// Deliberately wait on release instead of ctx.Done so the caller's
		// cancellation path runs before runProbeFlight's finishProbe.
		<-q.release
		return nil, ctx.Err()
	}
	return &queueFakeRows{rows: [][]any{{
		int64(2),
		sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		"fp-fresh",
	}}}, nil
}

// TestIdentityEpochCacheProbeCancelOnlyClearsMatchingFlight proves that
// cancelling the last waiter of an in-flight probe clears c.probeFlight only
// when that flight is still the active probeFlight (never clobbering a newer
// post-barrier probeFlight, and always clearing the cancelled current slot).
func TestIdentityEpochCacheProbeCancelOnlyClearsMatchingFlight(t *testing.T) {
	t.Parallel()

	t.Run("cancelling superseded pre-barrier probe preserves active post-barrier probe", func(t *testing.T) {
		t.Parallel()

		q := newProbeCoalesceQueryer(1)
		p1Gate := make(chan struct{})
		p2Gate := make(chan struct{})
		q.probeGates[1] = p1Gate
		q.probeGates[2] = p2Gate
		close(q.loadGate)
		store := newFactStoreWithCache(q, 0)
		cache := store.identityCache

		ctx1, cancel1 := context.WithCancel(context.Background())
		c1Err := make(chan error, 1)
		go func() {
			_, _, err := cache.probeEpoch(ctx1, store, 0)
			c1Err <- err
		}()
		select {
		case <-q.probeStarted:
		case <-time.After(5 * time.Second):
			close(p1Gate)
			close(p2Gate)
			t.Fatal("pre-barrier probe P1 never started")
		}

		// Advance the barrier and install a newer post-barrier probe P2.
		cache.finish(&identityFlight{done: make(chan struct{})}, nil)
		c2Err := make(chan error, 1)
		go func() {
			_, _, err := cache.probeEpoch(context.Background(), store, 0)
			c2Err <- err
		}()
		select {
		case n := <-q.probeStarted:
			if n != 2 {
				close(p1Gate)
				close(p2Gate)
				t.Fatalf("post-barrier probe call = %d, want 2", n)
			}
		case <-time.After(5 * time.Second):
			close(p1Gate)
			close(p2Gate)
			t.Fatal("post-barrier probe P2 never started")
		}

		// Cancel P1's sole waiter while P2 is c.probeFlight: P2 must remain
		// registered so a peer post-barrier caller still coalesces onto P2.
		cancel1()
		if err := <-c1Err; !errors.Is(err, context.Canceled) {
			close(p1Gate)
			close(p2Gate)
			t.Fatalf("P1 waiter err = %v, want context.Canceled", err)
		}
		if got := cache.inFlightProbeWaiters(); got != 1 {
			close(p1Gate)
			close(p2Gate)
			t.Fatalf("in-flight waiters after cancelling superseded P1 = %d, want 1 (P2 preserved)", got)
		}

		c3Err := make(chan error, 1)
		go func() {
			_, _, err := cache.probeEpoch(context.Background(), store, 0)
			c3Err <- err
		}()
		deadline := time.Now().Add(5 * time.Second)
		for cache.inFlightProbeWaiters() < 2 {
			if time.Now().After(deadline) {
				close(p1Gate)
				close(p2Gate)
				t.Fatalf("peer failed to coalesce onto preserved P2 (waiters=%d calls=%d)",
					cache.inFlightProbeWaiters(), q.probeCalls.Load())
			}
			time.Sleep(time.Millisecond)
		}

		close(p2Gate)
		close(p1Gate)
		if err := <-c2Err; err != nil {
			t.Fatalf("P2 leader err = %v", err)
		}
		if err := <-c3Err; err != nil {
			t.Fatalf("P2 peer err = %v", err)
		}
		if got := q.probeCalls.Load(); got != 2 {
			t.Fatalf("DB probe calls = %d, want 2", got)
		}
	})

	t.Run("cancelling sole waiter of current probe clears active slot immediately", func(t *testing.T) {
		t.Parallel()

		q := &blockingCancelProbeQueryer{
			started: make(chan int64, 4),
			release: make(chan struct{}),
		}
		defer close(q.release)
		store := newFactStoreWithCache(q, 0)
		cache := store.identityCache

		ctx1, cancel1 := context.WithCancel(context.Background())
		c1Err := make(chan error, 1)
		go func() {
			_, _, err := cache.probeEpoch(ctx1, store, 0)
			c1Err <- err
		}()
		select {
		case <-q.started:
		case <-time.After(5 * time.Second):
			t.Fatal("probe #1 never started")
		}

		cancel1()
		if err := <-c1Err; !errors.Is(err, context.Canceled) {
			t.Fatalf("caller 1 err = %v, want context.Canceled", err)
		}
		cache.mu.Lock()
		leaked := cache.probeFlight
		cache.mu.Unlock()
		if leaked != nil {
			t.Fatalf("c.probeFlight remained set after sole waiter cancel, want nil")
		}

		freshCtx, cancelFresh := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelFresh()
		ep, _, err := cache.probeEpoch(freshCtx, store, 0)
		if err != nil {
			t.Fatalf("fresh caller after cancel err = %v, want nil", err)
		}
		if ep.count != 2 || ep.activeFingerprint != "fp-fresh" {
			t.Fatalf("fresh caller epoch = %+v, want count=2 fp-fresh", ep)
		}
		if got := q.calls.Load(); got != 2 {
			t.Fatalf("DB probe calls = %d, want 2", got)
		}
	})
}

type abortingProbeQueryer struct {
	goexit   bool
	panicMsg string
}

func (q abortingProbeQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected ExecContext")
}

func (q abortingProbeQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.goexit {
		runtime.Goexit()
	}
	if q.panicMsg != "" {
		panic(q.panicMsg)
	}
	return nil, errors.New("unconfigured abortingProbeQueryer")
}

// TestIdentityEpochCacheRunProbeFlightAbortedReleasesWaiters proves both
// abnormal exits of runProbeFlight (runtime.Goexit and panic) close pf.done,
// clear c.probeFlight, and surface a descriptive error rather than stranding
// waiters.
func TestIdentityEpochCacheRunProbeFlightAbortedReleasesWaiters(t *testing.T) {
	t.Parallel()

	t.Run("Goexit marks probe aborted and closes done", func(t *testing.T) {
		t.Parallel()

		store := newFactStoreWithCache(abortingProbeQueryer{goexit: true}, 0)
		cache := store.identityCache
		probeCtx, cancel := context.WithCancel(context.Background())
		pf := &identityProbeFlight{
			seq:           1,
			done:          make(chan struct{}),
			activeWaiters: 1,
			cancel:        cancel,
		}
		cache.mu.Lock()
		cache.probeFlight = pf
		cache.mu.Unlock()

		exited := make(chan struct{})
		go func() {
			defer close(exited)
			cache.runProbeFlight(probeCtx, store, pf)
		}()
		<-exited

		select {
		case <-pf.done:
		default:
			t.Fatal("pf.done was not closed after runtime.Goexit inside probe")
		}
		if pf.err == nil || !strings.Contains(pf.err.Error(), "aborted before it finished") {
			t.Fatalf("pf.err = %v, want aborted-before-finished error", pf.err)
		}
		if got := cache.inFlightProbeWaiters(); got != 0 {
			t.Fatalf("in-flight probe waiters = %d, want 0", got)
		}
		if probeCtx.Err() == nil {
			t.Fatal("probeCtx was not cancelled when finishProbe ran after Goexit")
		}
	})

	t.Run("panic marks probe failed and releases waiter", func(t *testing.T) {
		t.Parallel()

		store := newFactStoreWithCache(abortingProbeQueryer{panicMsg: "probe boom"}, 0)
		cache := store.identityCache

		_, _, err := cache.probeEpoch(context.Background(), store, 0)
		if err == nil || !strings.Contains(err.Error(), "identity epoch probe panic: probe boom") {
			t.Fatalf("probeEpoch panic err = %v, want panic message", err)
		}
		if got := cache.inFlightProbeWaiters(); got != 0 {
			t.Fatalf("in-flight probe waiters after panic = %d, want 0", got)
		}
	})
}
