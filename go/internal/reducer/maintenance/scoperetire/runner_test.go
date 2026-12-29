// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scoperetire

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
)

type recordingLogHandler struct {
	mu      sync.Mutex
	records []slog.Level
}

func (h *recordingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordingLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Level)
	h.mu.Unlock()
	return nil
}
func (h *recordingLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingLogHandler) count(level slog.Level) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, lvl := range h.records {
		if lvl == level {
			n++
		}
	}
	return n
}

type fakeScopeRetireStore struct {
	pending           []*PendingRetirement
	claimCalls        int
	claimErr          error
	lastClaimTTL      time.Duration
	graphRecorded     []string
	purged            []string
	retries           []string
	lastRetryBackoff  time.Duration
	lastRetryDeadline time.Time
	hasRetryDeadline  bool
	purgeErr          error
	recordGraphErr    error
	onClaim           func()
}

func (f *fakeScopeRetireStore) ClaimNextPending(_ context.Context, _ string, ttl time.Duration) (*PendingRetirement, error) {
	f.claimCalls++
	f.lastClaimTTL = ttl
	if f.onClaim != nil {
		f.onClaim()
	}
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if len(f.pending) == 0 {
		return nil, nil
	}
	rec := f.pending[0]
	f.pending = f.pending[1:]
	return rec, nil
}

func (f *fakeScopeRetireStore) RecordGraphRetracted(_ context.Context, id, _ string, _, _ int64, _ string) error {
	f.graphRecorded = append(f.graphRecorded, id)
	return f.recordGraphErr
}

func (f *fakeScopeRetireStore) PurgeStandaloneScope(_ context.Context, id, _ string) (PurgeResult, error) {
	f.purged = append(f.purged, id)
	if f.purgeErr != nil {
		return PurgeResult{}, f.purgeErr
	}
	return PurgeResult{
		RowsDeleted: map[string]int64{"ingestion_scopes": 1},
	}, nil
}

func (f *fakeScopeRetireStore) ScheduleRetry(ctx context.Context, id, _, class string, backoff time.Duration) error {
	f.retries = append(f.retries, id+":"+class)
	f.lastRetryBackoff = backoff
	f.lastRetryDeadline, f.hasRetryDeadline = ctx.Deadline()
	return nil
}

type fakeGraphRetractor struct {
	scopes        []string
	lastBatchSize int
	res           GraphResult
	err           error
}

func (f *fakeGraphRetractor) RetractScope(_ context.Context, scopeID string, batchSize int) (GraphResult, error) {
	f.scopes = append(f.scopes, scopeID)
	f.lastBatchSize = batchSize
	return f.res, f.err
}

type fakeGate struct {
	pausedReason string
	err          error
	acquired     int
	released     int
}

func (g *fakeGate) Acquire(_ context.Context, _ string) (func(), string, error) {
	g.acquired++
	if g.err != nil {
		return nil, "", g.err
	}
	if g.pausedReason != "" {
		return nil, g.pausedReason, nil
	}
	return func() { g.released++ }, "", nil
}

func TestRunnerRunOnceHappyPath(t *testing.T) {
	t.Parallel()

	logHandler := &recordingLogHandler{}
	store := &fakeScopeRetireStore{
		pending: []*PendingRetirement{{
			RetirementID:  "sr_1",
			ScopeID:       "oci-registry://ghcr.io/org/app",
			ScopeIDHash:   "h1",
			CollectorKind: "oci_registry",
		}},
	}
	graph := &fakeGraphRetractor{
		res: GraphResult{
			NodesDeleted:         2,
			RelationshipsDeleted: 4,
			NodesDemoted:         1,
			StepCursor:           "complete",
		},
	}
	sim := clock.NewSimulated(time.Unix(1700000000, 0).UTC())
	store.onClaim = func() { sim.Advance(250 * time.Millisecond) }
	runner := &Runner{
		Store:          store,
		GraphRetractor: graph,
		Config:         Config{LeaseOwner: "reducer-1"},
		Clock:          sim,
		Logger:         slog.New(logHandler),
	}
	res, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !res.Claimed || res.Duration != 250*time.Millisecond || res.GraphNodesDeleted != 2 || res.GraphRelationshipsDeleted != 4 || res.RowsDeleted["ingestion_scopes"] != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if store.lastClaimTTL != 5*time.Minute || graph.lastBatchSize != 500 {
		t.Fatalf("defaults mismatch: ttl=%v batch=%d", store.lastClaimTTL, graph.lastBatchSize)
	}
	if logHandler.count(slog.LevelInfo) != 1 {
		t.Fatalf("info log count = %d, want 1", logHandler.count(slog.LevelInfo))
	}
	if len(graph.scopes) != 1 || len(store.graphRecorded) != 1 || len(store.purged) != 1 || len(store.retries) != 0 {
		t.Fatalf("unexpected calls: graph=%v recorded=%v purged=%v retries=%v", graph.scopes, store.graphRecorded, store.purged, store.retries)
	}

	// Empty queue returns Claimed=false without calling graph or purge.
	idleRes, err := runner.RunOnce(context.Background())
	if err != nil || idleRes.Claimed {
		t.Fatalf("idle RunOnce = (%+v, %v), want Claimed=false, nil", idleRes, err)
	}
	if len(graph.scopes) != 1 {
		t.Fatalf("idle RunOnce unexpectedly invoked graph: %v", graph.scopes)
	}
}

func TestConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	zero := Config{}
	if zero.pollInterval() != 15*time.Second || zero.leaseTTL() != 5*time.Minute || zero.retryBackoff() != 30*time.Second || zero.batchSize() != 500 {
		t.Fatalf("unexpected defaults: %v %v %v %d", zero.pollInterval(), zero.leaseTTL(), zero.retryBackoff(), zero.batchSize())
	}
	neg := Config{PollInterval: -time.Second, LeaseTTL: -time.Second, RetryBackoff: -time.Second, BatchSize: -1}
	if neg.pollInterval() != 15*time.Second || neg.leaseTTL() != 5*time.Minute || neg.retryBackoff() != 30*time.Second || neg.batchSize() != 500 {
		t.Fatalf("negative values did not fall back to defaults: %v %v %v %d", neg.pollInterval(), neg.leaseTTL(), neg.retryBackoff(), neg.batchSize())
	}
	custom := Config{PollInterval: 2 * time.Second, LeaseTTL: 3 * time.Minute, RetryBackoff: 7 * time.Second, BatchSize: 42}
	if custom.pollInterval() != 2*time.Second || custom.leaseTTL() != 3*time.Minute || custom.retryBackoff() != 7*time.Second || custom.batchSize() != 42 {
		t.Fatalf("custom values ignored: %v %v %v %d", custom.pollInterval(), custom.leaseTTL(), custom.retryBackoff(), custom.batchSize())
	}
}

func TestRunnerSchedulesRetryOnGraphOrPurgeFailure(t *testing.T) {
	t.Parallel()

	t.Run("claim failure wraps error", func(t *testing.T) {
		t.Parallel()
		claimErr := errors.New("claim unavailable")
		runner := &Runner{
			Store:          &fakeScopeRetireStore{claimErr: claimErr},
			GraphRetractor: &fakeGraphRetractor{},
			Config:         Config{LeaseOwner: "reducer-1"},
		}
		if _, err := runner.RunOnce(context.Background()); !errors.Is(err, claimErr) {
			t.Fatalf("RunOnce() err = %v, want wrap %v", err, claimErr)
		}
	})

	t.Run("graph failure skips postgres purge and logs warning", func(t *testing.T) {
		t.Parallel()
		logHandler := &recordingLogHandler{}
		graphErr := errors.New("neo4j unavailable")
		store := &fakeScopeRetireStore{
			pending: []*PendingRetirement{{RetirementID: "sr_g", ScopeID: "s_g"}},
		}
		graph := &fakeGraphRetractor{err: graphErr}
		runner := &Runner{
			Store:          store,
			GraphRetractor: graph,
			Config:         Config{LeaseOwner: "reducer-1"},
			Logger:         slog.New(logHandler),
		}
		before := time.Now()
		if _, err := runner.RunOnce(context.Background()); !errors.Is(err, graphErr) {
			t.Fatalf("RunOnce() err = %v, want wrap %v", err, graphErr)
		}
		if len(store.purged) != 0 {
			t.Fatalf("postgres purge ran after graph failure: %v", store.purged)
		}
		if len(store.retries) != 1 || store.retries[0] != "sr_g:graph_retract_failed" {
			t.Fatalf("retries = %v, want [sr_g:graph_retract_failed]", store.retries)
		}
		if store.lastRetryBackoff != 30*time.Second || !store.hasRetryDeadline {
			t.Fatalf("retry metadata mismatch: backoff=%v hasDeadline=%v", store.lastRetryBackoff, store.hasRetryDeadline)
		}
		if rem := store.lastRetryDeadline.Sub(before); rem < 5*time.Second || rem > 15*time.Second {
			t.Fatalf("retry deadline offset = %v, want near 10s", rem)
		}
		if logHandler.count(slog.LevelWarn) != 1 {
			t.Fatalf("warn log count = %d, want 1", logHandler.count(slog.LevelWarn))
		}
	})

	t.Run("record graph progress failure wraps error and skips purge", func(t *testing.T) {
		t.Parallel()
		recErr := errors.New("record failed")
		store := &fakeScopeRetireStore{
			pending:        []*PendingRetirement{{RetirementID: "sr_r", ScopeID: "s_r"}},
			recordGraphErr: recErr,
		}
		runner := &Runner{Store: store, GraphRetractor: &fakeGraphRetractor{}, Config: Config{LeaseOwner: "reducer-1"}}
		if _, err := runner.RunOnce(context.Background()); !errors.Is(err, recErr) {
			t.Fatalf("RunOnce() err = %v, want wrap %v", err, recErr)
		}
		if len(store.purged) != 0 || len(store.retries) != 1 || store.retries[0] != "sr_r:graph_progress_update_failed" {
			t.Fatalf("unexpected purge=%v retries=%v", store.purged, store.retries)
		}
	})

	t.Run("postgres purge failure wraps error and classifies live work", func(t *testing.T) {
		t.Parallel()
		purgeErr := errors.New("deadlock")
		store := &fakeScopeRetireStore{
			pending:  []*PendingRetirement{{RetirementID: "sr_p", ScopeID: "s_p"}},
			purgeErr: purgeErr,
		}
		runner := &Runner{Store: store, GraphRetractor: &fakeGraphRetractor{}, Config: Config{LeaseOwner: "reducer-1"}}
		if _, err := runner.RunOnce(context.Background()); !errors.Is(err, purgeErr) {
			t.Fatalf("RunOnce() err = %v, want wrap %v", err, purgeErr)
		}
		if len(store.retries) != 1 || store.retries[0] != "sr_p:postgres_purge_failed" {
			t.Fatalf("retries = %v, want [sr_p:postgres_purge_failed]", store.retries)
		}

		liveStore := &fakeScopeRetireStore{
			pending:  []*PendingRetirement{{RetirementID: "sr_l", ScopeID: "s_l"}},
			purgeErr: ErrLiveWorkAdmitted,
		}
		liveRunner := &Runner{Store: liveStore, GraphRetractor: &fakeGraphRetractor{}, Config: Config{LeaseOwner: "reducer-1"}}
		if _, err := liveRunner.RunOnce(context.Background()); !errors.Is(err, ErrLiveWorkAdmitted) {
			t.Fatalf("RunOnce() err = %v, want ErrLiveWorkAdmitted", err)
		}
		if len(liveStore.retries) != 1 || liveStore.retries[0] != "sr_l:live_work_admitted" {
			t.Fatalf("retries = %v, want [sr_l:live_work_admitted]", liveStore.retries)
		}
	})
}

func TestRunnerRespectsMaintenanceGateAndCleanCancel(t *testing.T) {
	t.Parallel()

	t.Run("paused gate skips claim", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeRetireStore{
			pending: []*PendingRetirement{{RetirementID: "sr_1", ScopeID: "s_1"}},
		}
		gate := &fakeGate{pausedReason: "backpressure"}
		ctx, cancel := context.WithCancel(context.Background())
		runner := &Runner{
			Store:          store,
			GraphRetractor: &fakeGraphRetractor{},
			Gate:           gate,
			Config:         Config{LeaseOwner: "reducer-1"},
			Wait: func(_ context.Context, _ time.Duration) error {
				cancel()
				return context.Canceled
			},
		}
		if err := runner.Run(ctx); err != nil {
			t.Fatalf("Run() = %v, want nil on cancel", err)
		}
		if gate.acquired != 1 || len(store.purged) != 0 {
			t.Fatalf("paused gate should skip claim: acquired=%d purged=%v", gate.acquired, store.purged)
		}
	})

	t.Run("active gate acquires and releases on claim then stops on wait error", func(t *testing.T) {
		t.Parallel()
		waitSentinel := errors.New("poll wait boom")
		store := &fakeScopeRetireStore{
			pending: []*PendingRetirement{{RetirementID: "sr_1", ScopeID: "s_1"}},
		}
		gate := &fakeGate{}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		waitCalls := 0
		runner := &Runner{
			Store:          store,
			GraphRetractor: &fakeGraphRetractor{},
			Gate:           gate,
			Config:         Config{LeaseOwner: "reducer-1"},
			Wait: func(_ context.Context, _ time.Duration) error {
				waitCalls++
				if waitCalls >= 2 {
					cancel()
					return context.Canceled
				}
				return waitSentinel
			},
		}
		if err := runner.Run(ctx); !errors.Is(err, waitSentinel) {
			t.Fatalf("Run() err = %v, want wrap %v", err, waitSentinel)
		}
		if gate.acquired != 2 || gate.released != 2 || len(store.purged) != 1 || waitCalls != 1 {
			t.Fatalf("unexpected gate/loop counts: acq=%d rel=%d purged=%v waits=%d", gate.acquired, gate.released, store.purged, waitCalls)
		}
	})

	t.Run("gate error respects context cancellation", func(t *testing.T) {
		t.Parallel()
		runner := &Runner{
			Store:          &fakeScopeRetireStore{},
			GraphRetractor: &fakeGraphRetractor{},
			Gate:           &fakeGate{err: errors.New("gate transient")},
			Config:         Config{LeaseOwner: "reducer-1"},
		}
		res, err := runner.runGatedOnce(context.Background())
		if err != nil || res.Claimed {
			t.Fatalf("non-canceled gate error = (%+v, %v), want Claimed=false, nil", res, err)
		}
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := runner.runGatedOnce(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled gate error = %v, want context.Canceled", err)
		}
	})

	t.Run("already canceled context exits immediately without claiming", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeRetireStore{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runner := &Runner{
			Store:          store,
			GraphRetractor: &fakeGraphRetractor{},
			Config:         Config{LeaseOwner: "reducer-1"},
			Wait:           func(context.Context, time.Duration) error { return errors.New("should not wait") },
		}
		if err := runner.Run(ctx); err != nil {
			t.Fatalf("Run(canceled) = %v, want nil", err)
		}
		if store.claimCalls != 0 {
			t.Fatalf("claimCalls = %d, want 0", store.claimCalls)
		}
	})

	t.Run("run retries on claim error and wraps retry wait error or exits on cancel", func(t *testing.T) {
		t.Parallel()
		waitSentinel := errors.New("retry wait boom")
		waitCalls := 0
		runner := &Runner{
			Store:          &fakeScopeRetireStore{claimErr: errors.New("db down")},
			GraphRetractor: &fakeGraphRetractor{},
			Config:         Config{LeaseOwner: "reducer-1"},
			Wait: func(_ context.Context, _ time.Duration) error {
				waitCalls++
				if waitCalls == 1 {
					return nil
				}
				return waitSentinel
			},
		}
		if err := runner.Run(context.Background()); !errors.Is(err, waitSentinel) {
			t.Fatalf("Run() err = %v, want wrap %v", err, waitSentinel)
		}
		if waitCalls != 2 {
			t.Fatalf("waitCalls = %d, want 2", waitCalls)
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancelStore := &fakeScopeRetireStore{
			claimErr: errors.New("db down"),
			onClaim:  cancel,
		}
		cancelRunner := &Runner{
			Store:          cancelStore,
			GraphRetractor: &fakeGraphRetractor{},
			Config:         Config{LeaseOwner: "reducer-1"},
			Wait:           func(context.Context, time.Duration) error { return errors.New("must not wait after cancel") },
		}
		if err := cancelRunner.Run(ctx); err != nil {
			t.Fatalf("Run() after cancel during error = %v, want nil", err)
		}
	})
}

func TestRunnerValidationWaitAndContextHelpers(t *testing.T) {
	t.Parallel()

	boundWait := func(context.Context, time.Duration) error { return errors.New("unexpected loop wait") }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	// Missing store.
	noStore := &Runner{GraphRetractor: &fakeGraphRetractor{}, Config: Config{LeaseOwner: "reducer-1"}, Wait: boundWait}
	if _, err := noStore.RunOnce(ctx); !errors.Is(err, ErrStoreRequired) {
		t.Fatalf("nil Store err = %v, want ErrStoreRequired", err)
	}

	// Missing lease owner.
	noOwner := &Runner{Store: &fakeScopeRetireStore{}, GraphRetractor: &fakeGraphRetractor{}, Wait: boundWait}
	if _, err := noOwner.RunOnce(ctx); err == nil {
		t.Fatal("empty LeaseOwner: got nil error, want error")
	}

	// Missing GraphRetractor.
	store := &fakeScopeRetireStore{
		pending: []*PendingRetirement{{RetirementID: "sr_nil_graph", ScopeID: "oci-registry://ghcr.io/org/app"}},
	}
	runner := &Runner{
		Store:          store,
		GraphRetractor: nil,
		Config:         Config{LeaseOwner: "reducer-1"},
		Wait:           boundWait,
	}
	if _, err := runner.RunOnce(ctx); !errors.Is(err, ErrGraphRetractorRequired) {
		t.Fatalf("RunOnce with nil GraphRetractor err = %v, want ErrGraphRetractorRequired", err)
	}
	if err := runner.Run(ctx); !errors.Is(err, ErrGraphRetractorRequired) {
		t.Fatalf("Run with nil GraphRetractor err = %v, want ErrGraphRetractorRequired", err)
	}
	if len(store.purged) != 0 {
		t.Fatalf("PurgeStandaloneScope ran with nil GraphRetractor: %v", store.purged)
	}

	// Default timer wait (Wait == nil) handles both timer completion and cancellation.
	timerRunner := &Runner{}
	if err := timerRunner.wait(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("timer wait = %v, want nil", err)
	}
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := timerRunner.wait(canceledCtx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled timer wait = %v, want context.Canceled", err)
	}

	// isContextDone covers Canceled, DeadlineExceeded, ctx.Err(), and non-context errors.
	if !isContextDone(context.Background(), context.Canceled) {
		t.Fatal("isContextDone(Canceled) = false, want true")
	}
	if !isContextDone(context.Background(), context.DeadlineExceeded) {
		t.Fatal("isContextDone(DeadlineExceeded) = false, want true")
	}
	if !isContextDone(canceledCtx, errors.New("other")) {
		t.Fatal("isContextDone(canceledCtx, other) = false, want true")
	}
	if isContextDone(context.Background(), errors.New("other")) {
		t.Fatal("isContextDone(active, other) = true, want false")
	}
}
