// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type waveCommitEvent struct {
	slot     int
	commitAt time.Time
}

type virtualTimer struct {
	deadline time.Time
	ch       chan time.Time
	fired    bool
	stopped  bool
}

// virtualWaveQueryer drives real IdentityEpochCache loads against a
// deterministic virtual clock (zero wall-clock sleeps). Each paginated load
// advances virtual time by loadDuration and applies any scheduled account
// commits whose commitAt falls inside that load window, so overlapping waves
// deterministically trigger epoch moves, retries, torn flights, and waiter
// bounds without OS-scheduler flakiness.
type virtualWaveQueryer struct {
	mu           sync.Mutex
	now          time.Time
	epoch        int64
	lastCommitAt time.Time
	events       []waveCommitEvent
	nextEvent    int
	timers       []*virtualTimer
	loadDuration time.Duration
	probeCalls   atomic.Int64
	loadCalls    atomic.Int64
}

func (q *virtualWaveQueryer) clockNow() time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.now
}

func (q *virtualWaveQueryer) newTimer(d time.Duration) (<-chan time.Time, func() bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	t := &virtualTimer{
		deadline: q.now.Add(d),
		ch:       make(chan time.Time, 1),
	}
	if !t.deadline.After(q.now) {
		t.fired = true
		t.ch <- q.now
	} else {
		q.timers = append(q.timers, t)
	}
	stop := func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		wasActive := !t.fired && !t.stopped
		t.stopped = true
		return wasActive
	}
	return t.ch, stop
}

func (q *virtualWaveQueryer) advanceToLocked(target time.Time) {
	if target.After(q.now) {
		q.now = target
	}
	for q.nextEvent < len(q.events) && !q.events[q.nextEvent].commitAt.After(q.now) {
		q.epoch++
		q.lastCommitAt = q.events[q.nextEvent].commitAt
		q.nextEvent++
	}
	for _, t := range q.timers {
		if !t.fired && !t.stopped && !t.deadline.After(q.now) {
			t.fired = true
			t.ch <- q.now
		}
	}
}

func (q *virtualWaveQueryer) advanceToNextCommit() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.nextEvent >= len(q.events) {
		return false
	}
	q.advanceToLocked(q.events[q.nextEvent].commitAt)
	return true
}

func (q *virtualWaveQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("virtualWaveQueryer: unexpected ExecContext")
}

func (q *virtualWaveQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if !strings.Contains(query, "LIMIT") {
		q.probeCalls.Add(1)
		q.mu.Lock()
		ep := q.epoch
		ts := q.lastCommitAt
		q.mu.Unlock()
		return &queueFakeRows{rows: [][]any{{
			ep,
			sql.NullTime{Time: ts, Valid: true},
			fmt.Sprintf("fp-%d", ep),
		}}}, nil
	}

	n := q.loadCalls.Add(1)
	q.mu.Lock()
	q.advanceToLocked(q.now.Add(q.loadDuration))
	q.mu.Unlock()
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

type identityWaveSimResult struct {
	peakCommitsPerSlot      int
	peakCommitsInLoadWindow int
	wavesExecuted           int
	totalCalls              int
	succeeded               int
	unstableFailures        int
	otherFailures           int
	reloads                 int64
	loadRetries             int64
	hits                    int64
	misses                  int64
	passthroughByReason     map[string]int64
	waitersByOutcome        map[string]int64
}

func runIdentityEpochWaveSimulation(t *testing.T, stagger bool) identityWaveSimResult {
	t.Helper()

	const (
		accountCount      = 36
		callersPerWave    = 4
		scanInterval      = 30 * time.Minute
		reconcileInterval = 30 * time.Second
		loadDuration      = 4 * time.Second
		heartbeatInterval = 30 * time.Second
	)
	base := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

	events := make([]waveCommitEvent, 0, accountCount)
	slotCounts := make(map[int]int)
	for i := range accountCount {
		id := fmt.Sprintf("oci-ecr-prod-%012d", 100000000001+i)
		var phase time.Duration
		if stagger {
			phase = schedule.InstancePhaseOffset(id, scanInterval, reconcileInterval)
		}
		slot := int(phase / reconcileInterval)
		slotCounts[slot]++
		// Within its scheduled 30s slot, each collector completes ingestion and
		// commits its active-set generation flip after a deterministic 1..24s
		// collection offset.
		intraSlot := time.Duration(1+(i*7)%24) * time.Second
		events = append(events, waveCommitEvent{slot: slot, commitAt: base.Add(phase + intraSlot)})
	}
	slices.SortFunc(events, func(a, b waveCommitEvent) int {
		if a.commitAt.Before(b.commitAt) {
			return -1
		}
		if a.commitAt.After(b.commitAt) {
			return 1
		}
		return a.slot - b.slot
	})

	peakPerSlot := 0
	for _, c := range slotCounts {
		if c > peakPerSlot {
			peakPerSlot = c
		}
	}
	peakInLoadWindow := 0
	for _, e := range events {
		inWin := 0
		for _, other := range events {
			if !other.commitAt.Before(e.commitAt) && other.commitAt.Before(e.commitAt.Add(loadDuration)) {
				inWin++
			}
		}
		if inWin > peakInLoadWindow {
			peakInLoadWindow = inWin
		}
	}

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("identity-wave-stagger-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	q := &virtualWaveQueryer{
		now:          base,
		epoch:        1,
		lastCommitAt: base,
		events:       events,
		loadDuration: loadDuration,
	}
	cache, err := NewIdentityEpochCache(inst, 0, WithHeartbeatInterval(heartbeatInterval))
	if err != nil {
		t.Fatalf("NewIdentityEpochCache: %v", err)
	}
	cache.now = q.clockNow
	cache.newTimer = q.newTimer
	store := &FactStore{database: q, identityCache: cache}

	var (
		wavesExecuted    int
		totalCalls       int
		succeeded        atomic.Int64
		unstableFailures atomic.Int64
		otherFailures    atomic.Int64
	)
	for q.advanceToNextCommit() {
		wavesExecuted++
		totalCalls += callersPerWave
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range callersPerWave {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, callErr := store.ListActiveContainerImageIdentityFacts(context.Background())
				if callErr == nil {
					succeeded.Add(1)
					return
				}
				var classified interface{ FailureClass() string }
				if errors.As(callErr, &classified) && classified.FailureClass() == IdentityEpochUnstableFailureClass {
					unstableFailures.Add(1)
					return
				}
				otherFailures.Add(1)
			}()
		}
		close(start)
		wg.Wait()
	}

	return identityWaveSimResult{
		peakCommitsPerSlot:      peakPerSlot,
		peakCommitsInLoadWindow: peakInLoadWindow,
		wavesExecuted:           wavesExecuted,
		totalCalls:              totalCalls,
		succeeded:               int(succeeded.Load()),
		unstableFailures:        int(unstableFailures.Load()),
		otherFailures:           int(otherFailures.Load()),
		reloads:                 sumByAttribute(t, reader, "eshu_dp_identity_cache_reload_total", "")[""],
		loadRetries:             sumByAttribute(t, reader, "eshu_dp_identity_cache_load_retry_total", "")[""],
		hits:                    sumByAttribute(t, reader, "eshu_dp_identity_cache_hit_total", "")[""],
		misses:                  sumByAttribute(t, reader, "eshu_dp_identity_cache_miss_total", "")[""],
		passthroughByReason:     sumByAttribute(t, reader, "eshu_dp_identity_cache_passthrough_total", "reason"),
		waitersByOutcome:        sumByAttribute(t, reader, "eshu_dp_identity_cache_flight_waiter_total", "outcome"),
	}
}

// TestIdentityEpochCacheMultiAccountWaveStaggerReducesUnstableRetries exercises
// the real IdentityEpochCache with WithHeartbeatInterval against 36 simulated
// ECR/OCI account scopes over a 30m periodic scan window (60 x 30s slots),
// comparing synchronized UTC truncation against schedule.InstancePhaseOffset
// (#12028).
func TestIdentityEpochCacheMultiAccountWaveStaggerReducesUnstableRetries(t *testing.T) {
	t.Parallel()

	before := runIdentityEpochWaveSimulation(t, false)
	after := runIdentityEpochWaveSimulation(t, true)

	t.Logf("BEFORE (synchronized): peakCommitsPerSlot=%d peakCommitsInLoadWindow=%d waves=%d totalCalls=%d succeeded=%d unstableFailures=%d reloads=%d loadRetries=%d hits=%d misses=%d passthrough=%v waiters=%v",
		before.peakCommitsPerSlot, before.peakCommitsInLoadWindow, before.wavesExecuted, before.totalCalls, before.succeeded, before.unstableFailures,
		before.reloads, before.loadRetries, before.hits, before.misses, before.passthroughByReason, before.waitersByOutcome)
	t.Logf("AFTER  (staggered):    peakCommitsPerSlot=%d peakCommitsInLoadWindow=%d waves=%d totalCalls=%d succeeded=%d unstableFailures=%d reloads=%d loadRetries=%d hits=%d misses=%d passthrough=%v waiters=%v",
		after.peakCommitsPerSlot, after.peakCommitsInLoadWindow, after.wavesExecuted, after.totalCalls, after.succeeded, after.unstableFailures,
		after.reloads, after.loadRetries, after.hits, after.misses, after.passthroughByReason, after.waitersByOutcome)

	if before.otherFailures != 0 || after.otherFailures != 0 {
		t.Fatalf("unexpected non-unstable failures: before=%d after=%d", before.otherFailures, after.otherFailures)
	}
	if before.peakCommitsPerSlot != 36 {
		t.Fatalf("before peakCommitsPerSlot = %d, want 36", before.peakCommitsPerSlot)
	}
	if after.peakCommitsPerSlot > 5 {
		t.Fatalf("after peakCommitsPerSlot = %d, want <= 5", after.peakCommitsPerSlot)
	}
	if after.peakCommitsInLoadWindow >= before.peakCommitsInLoadWindow {
		t.Fatalf("after peakCommitsInLoadWindow = %d, want < before %d", after.peakCommitsInLoadWindow, before.peakCommitsInLoadWindow)
	}
	if before.unstableFailures == 0 {
		t.Fatalf("synchronized baseline produced 0 identity_epoch_unstable failures; test failed to reproduce the wave storm")
	}
	if after.unstableFailures != 0 {
		t.Fatalf("staggered wave produced %d identity_epoch_unstable failures, want 0", after.unstableFailures)
	}
	if got := after.passthroughByReason[identityDiscardEpochMoved]; got != 0 {
		t.Fatalf("staggered wave epoch_moved passthroughs = %d, want 0", got)
	}
	if got := after.waitersByOutcome[identityWaiterTornSet]; got != 0 {
		t.Fatalf("staggered wave torn_set waiter outcomes = %d, want 0", got)
	}
}
