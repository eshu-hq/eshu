// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// concurrentSingleflightQueryer is a query-text-routing fake used by
// TestIdentityEpochCacheConcurrentSingleflight. Under #12031, concurrent get()
// callers coalesce onto one shared DB epoch probe without holding
// IdentityEpochCache.mu across DB I/O, and then share one singleflight load.
// Holding the first probe on probeGate until all 32 callers have registered on
// the probe flight (while mu is free!) proves both invariants deterministically:
//  1. mu is NOT held across DB I/O (otherwise callers 2..32 could never lock
//     mu to join the probe flight and the waiter count would stall at 1).
//  2. All 32 concurrent callers coalesce onto 1 DB pre-load probe and 1 DB load.
type concurrentSingleflightQueryer struct {
	mu                sync.Mutex
	probeCalls        int
	loadCalls         int
	firstProbeEntered chan struct{}
	probeGate         chan struct{}
	factRow           []any
	probeRow          []any
}

func (q *concurrentSingleflightQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("concurrentSingleflightQueryer: unexpected ExecContext call")
}

func (q *concurrentSingleflightQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "LIMIT") {
		q.mu.Lock()
		q.loadCalls++
		n := q.loadCalls
		q.mu.Unlock()
		if n > 1 {
			return nil, fmt.Errorf("load page query called %d times, want at most 1 (singleflight broken)", n)
		}
		return &queueFakeRows{rows: [][]any{q.factRow}}, nil
	}

	q.mu.Lock()
	q.probeCalls++
	n := q.probeCalls
	q.mu.Unlock()

	if n == 1 {
		close(q.firstProbeEntered)
		<-q.probeGate
	}

	return &queueFakeRows{rows: [][]any{q.probeRow}}, nil
}

func TestIdentityEpochCacheConcurrentSingleflight(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1", "scope-1", "gen-1",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}

	q := &concurrentSingleflightQueryer{
		firstProbeEntered: make(chan struct{}),
		probeGate:         make(chan struct{}),
		factRow:           factRow,
		probeRow:          []any{int64(1), sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}, ""},
	}

	store := newFactStoreWithCache(q, 0)
	cache := store.identityCache

	const numGoroutines = 32
	var wg sync.WaitGroup
	wg.Add(numGoroutines)
	results := make([][]facts.Envelope, numGoroutines)
	errs := make([]error, numGoroutines)

	for i := range numGoroutines {
		go func(idx int) {
			defer wg.Done()
			loaded, err := store.ListActiveContainerImageIdentityFacts(context.Background())
			results[idx] = loaded
			errs[idx] = err
		}(i)
	}

	select {
	case <-q.firstProbeEntered:
	case <-time.After(5 * time.Second):
		close(q.probeGate)
		t.Fatal("first probe never entered QueryContext")
	}

	// Non-serialization + coalescing proof: all 32 callers must join the single
	// in-flight probe without blocking behind mu across DB I/O.
	deadline := time.Now().Add(5 * time.Second)
	for cache.inFlightProbeWaiters() < numGoroutines {
		if time.Now().After(deadline) {
			close(q.probeGate)
			wg.Wait()
			t.Fatalf("in-flight probe waiters = %d, want %d (mu held across probe or coalescing broken)", cache.inFlightProbeWaiters(), numGoroutines)
		}
		time.Sleep(time.Millisecond)
	}
	close(q.probeGate)
	wg.Wait()

	for i := range numGoroutines {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if len(results[i]) != 1 {
			t.Fatalf("goroutine %d: len = %d, want 1", i, len(results[i]))
		}
	}

	q.mu.Lock()
	loadCalls, probeCalls := q.loadCalls, q.probeCalls
	q.mu.Unlock()
	if loadCalls != 1 {
		t.Fatalf("load page queries = %d, want 1 (singleflight)", loadCalls)
	}
	// 1 coalesced pre-load probe for all 32 callers + 1 leader post-load validation probe = 2.
	if probeCalls != 2 {
		t.Fatalf("probe queries = %d, want 2 (1 coalesced pre-load probe + 1 post-load validation probe)", probeCalls)
	}
	t.Logf("probeCalls=%d loadCalls=%d", probeCalls, loadCalls)
}
