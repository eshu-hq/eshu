// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fixedClock time.Time

func (c fixedClock) Now() time.Time { return time.Time(c) }

type captureLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) hasWarn(substr string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.records {
		if r.Level == slog.LevelWarn && strings.Contains(r.Message, substr) {
			return true
		}
	}
	return false
}

func newTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func collectOutcomeCounts(t *testing.T, reader *sdkmetric.ManualReader, metricName string) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				outcome, _ := dp.Attributes.Value("outcome")
				got[outcome.AsString()] += dp.Value
			}
		}
	}
	return got
}

func TestRunOnceRecordsClaimAndHeartbeatTelemetry(t *testing.T) {
	t.Parallel()
	inst, reader := newTestInstruments(t)

	// 1. Empty claim -> outcome=empty.
	r := newRunner(&fakeStore{})
	r.Instruments = inst
	if _, err := r.RunOnce(context.Background()); err != nil {
		t.Fatalf("empty RunOnce: %v", err)
	}

	// 2. Claim error -> outcome=error and wraps error.
	claimErr := errors.New("claim failed")
	r = newRunner(&fakeStore{claimErr: claimErr})
	r.Instruments = inst
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, claimErr) {
		t.Fatalf("claim err = %v, want %v", err, claimErr)
	}

	// 3. Claimed row -> heartbeat renewed, transient error, then lease_lost.
	store := &fakeStore{rec: claimed(""), parkErr: pgretirement.ErrLeaseLost}
	store.heartbeatFn = func(call int) error {
		switch call {
		case 1:
			return nil
		case 2:
			return errors.New("hb transient")
		default:
			return pgretirement.ErrLeaseLost
		}
	}
	r = newRunner(store)
	r.Instruments = inst
	r.Config.HeartbeatInterval = 2 * time.Millisecond
	r.Stages = []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
			return errors.New("timed out waiting for heartbeat lease_lost cancellation")
		}
	})}
	if _, err := r.RunOnce(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("heartbeat sequence RunOnce err = %v, want context.Canceled", err)
	}

	claims := collectOutcomeCounts(t, reader, "eshu_dp_repository_retirement_runner_claims_total")
	if claims["empty"] != 1 || claims["error"] != 1 || claims["claimed"] != 1 {
		t.Fatalf("claim counts = %v, want empty=1 error=1 claimed=1", claims)
	}
	hbs := collectOutcomeCounts(t, reader, "eshu_dp_repository_retirement_runner_heartbeats_total")
	if hbs["renewed"] != 1 || hbs["error"] != 1 || hbs["lease_lost"] != 1 {
		t.Fatalf("heartbeat counts = %v, want renewed=1 error=1 lease_lost=1", hbs)
	}
}

func TestRunOnceStopsHeartbeatBeforeParkAndFail(t *testing.T) {
	t.Parallel()
	inst, reader := newTestInstruments(t)

	// Case 1: Park blocks past several HeartbeatIntervals; heartbeat must stop before Park.
	var inPark atomic.Bool
	var hbDuringPark atomic.Int64
	store := &fakeStore{rec: claimed("")}
	store.heartbeatFn = func(int) error {
		if inPark.Load() {
			hbDuringPark.Add(1)
			return pgretirement.ErrLeaseLost
		}
		return nil
	}
	store.parkFn = func(ctx context.Context, _ time.Time) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 5*time.Second || time.Until(deadline) > 11*time.Second {
			return errors.New("unexpected park terminalWriteBound deadline")
		}
		inPark.Store(true)
		defer inPark.Store(false)
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	r := newRunner(store)
	r.Instruments = inst
	r.Config.HeartbeatInterval = 2 * time.Millisecond
	if res, err := r.RunOnce(context.Background()); err != nil || !res.Parked {
		t.Fatalf("park race test: res=%+v err=%v", res, err)
	}
	if hbDuringPark.Load() != 0 {
		t.Fatalf("heartbeat fired %d times during Park", hbDuringPark.Load())
	}

	// Case 2: Plan-hash mismatch Fail blocks past several HeartbeatIntervals; heartbeat must stop before Fail.
	var inFail atomic.Bool
	var hbDuringFail atomic.Int64
	store = &fakeStore{rec: claimed("plan-old")}
	store.heartbeatFn = func(int) error {
		if inFail.Load() {
			hbDuringFail.Add(1)
			return pgretirement.ErrLeaseLost
		}
		return nil
	}
	store.failFn = func(string) error {
		inFail.Store(true)
		defer inFail.Store(false)
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	r = newRunner(store)
	r.Instruments = inst
	r.PlanHash = "plan-new"
	r.Config.HeartbeatInterval = 2 * time.Millisecond
	if res, err := r.RunOnce(context.Background()); err != nil || !res.Failed {
		t.Fatalf("fail race test: res=%+v err=%v", res, err)
	}
	if hbDuringFail.Load() != 0 {
		t.Fatalf("heartbeat fired %d times during Fail", hbDuringFail.Load())
	}
	hbs := collectOutcomeCounts(t, reader, "eshu_dp_repository_retirement_runner_heartbeats_total")
	if hbs["lease_lost"] != 0 {
		t.Fatalf("healthy self-release emitted false lease_lost = %d", hbs["lease_lost"])
	}
}

func TestRunEmitsStartupWarnWhenStagesEmpty(t *testing.T) {
	t.Parallel()
	logs := &captureLogHandler{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := newRunner(&fakeStore{})
	r.Logger = slog.New(logs)
	waitCalls := 0
	r.Wait = func(context.Context, time.Duration) error {
		waitCalls++
		cancel()
		return context.Canceled
	}
	if err := r.Run(ctx); err != nil {
		t.Fatalf("Run empty stages: %v", err)
	}
	if waitCalls != 1 {
		t.Fatalf("waitCalls = %d, want 1", waitCalls)
	}
	if !logs.hasWarn("empty stage list") {
		t.Fatal("expected startup WARN log for empty stage list")
	}

	// With stages present, no startup WARN.
	logsWithStages := &captureLogHandler{}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	r2 := newRunner(&fakeStore{})
	r2.Logger = slog.New(logsWithStages)
	r2.Stages = []runner.Stage{stageFunc(func(context.Context, *pgretirement.ClaimedRetirement) error { return nil })}
	r2.Wait = func(context.Context, time.Duration) error {
		cancel2()
		return context.Canceled
	}
	if err := r2.Run(ctx2); err != nil {
		t.Fatalf("Run with stages: %v", err)
	}
	if logsWithStages.hasWarn("empty stage list") {
		t.Fatal("unexpected empty-stage startup WARN when stages are wired")
	}
}

type scriptedGate struct {
	mu       sync.Mutex
	calls    int
	released int
	acquire  func(call int, loop string) (string, error)
}

func (g *scriptedGate) Acquire(_ context.Context, loop string) (func(), string, error) {
	g.mu.Lock()
	g.calls++
	call := g.calls
	fn := g.acquire
	g.mu.Unlock()
	reason, err := fn(call, loop)
	if err != nil || reason != "" {
		return nil, reason, err
	}
	return func() {
		g.mu.Lock()
		g.released++
		g.mu.Unlock()
	}, "", nil
}

func TestRunHonorsMaintenanceGate(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	gate := &scriptedGate{}
	var seenLoop string
	gate.acquire = func(call int, loop string) (string, error) {
		seenLoop = loop
		switch call {
		case 1:
			return "index_build", nil
		case 2:
			return "", errors.New("probe boom")
		default:
			return "", nil
		}
	}
	waits := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := newRunner(store)
	r.Gate = gate
	r.Wait = func(context.Context, time.Duration) error {
		waits++
		if waits >= 3 {
			cancel()
			return context.Canceled
		}
		return nil
	}
	if err := r.Run(ctx); err != nil {
		t.Fatalf("Run with gate: %v", err)
	}
	if waits != 3 {
		t.Fatalf("waits = %d, want 3", waits)
	}
	if seenLoop != runner.LoopRepositoryRetirement {
		t.Fatalf("gate loop = %q, want %q", seenLoop, runner.LoopRepositoryRetirement)
	}
	if store.claimCalls != 1 || gate.released != 1 {
		t.Fatalf("claimCalls=%d released=%d; want 1, 1 (paused and errored acquisitions must skip ClaimNext)",
			store.claimCalls, gate.released)
	}

	// Gate error after ctx cancel exits immediately without waiting.
	ctxCancel, doCancel := context.WithCancel(context.Background())
	cancelGate := &scriptedGate{acquire: func(int, string) (string, error) {
		doCancel()
		return "", context.Canceled
	}}
	cancelWaits := 0
	rCancel := newRunner(&fakeStore{})
	rCancel.Gate = cancelGate
	rCancel.Wait = func(context.Context, time.Duration) error {
		cancelWaits++
		return nil
	}
	if err := rCancel.Run(ctxCancel); err != nil {
		t.Fatalf("Run with cancelled gate: %v", err)
	}
	if cancelWaits != 0 {
		t.Fatalf("cancelled gate still called Wait %d times", cancelWaits)
	}
}

func TestRunConfigDefaultsHeartbeatClampAndRetryLoop(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	store := &fakeStore{}
	cycleErr := errors.New("transient claim err")
	waitErr := errors.New("wait broken")
	store.claimFn = func(call int, _ time.Duration) (*pgretirement.ClaimedRetirement, error) {
		switch call {
		case 1:
			return nil, cycleErr
		case 2:
			return claimed(""), nil
		default:
			return nil, nil
		}
	}
	logs := &captureLogHandler{}
	var waitDurations []time.Duration
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r := &runner.Runner{
		Store:  store,
		Config: runner.Config{LeaseOwner: "owner-a"},
		Clock:  fixedClock(fixedNow),
		Logger: slog.New(logs),
		Wait: func(_ context.Context, d time.Duration) error {
			waitDurations = append(waitDurations, d)
			if len(waitDurations) >= 2 {
				return waitErr
			}
			return nil
		},
	}
	err := r.Run(ctx)
	if !errors.Is(err, waitErr) {
		t.Fatalf("Run wait error = %v, want %v", err, waitErr)
	}
	// Retry-wait error after a failing cycle wraps waitErr too.
	retryErrRunner := &runner.Runner{
		Store:  &fakeStore{claimErr: cycleErr},
		Config: runner.Config{LeaseOwner: "owner-a"},
		Wait:   func(context.Context, time.Duration) error { return waitErr },
	}
	if err := retryErrRunner.Run(context.Background()); !errors.Is(err, waitErr) {
		t.Fatalf("Run retry-wait error = %v, want %v", err, waitErr)
	}
	if !logs.hasWarn("cycle failed") {
		t.Fatal("expected WARN log on cycle failure")
	}
	if len(store.claimTTLs) != 3 || store.claimTTLs[0] != 5*time.Minute {
		t.Fatalf("default claim TTLs = %v, want 5m", store.claimTTLs)
	}
	if len(store.parked) != 1 || !store.parked[0].Equal(fixedNow.Add(30*time.Second)) {
		t.Fatalf("default park backoff = %v, want %v", store.parked, fixedNow.Add(30*time.Second))
	}
	if len(waitDurations) != 2 || waitDurations[0] != 15*time.Second || waitDurations[1] != 15*time.Second {
		t.Fatalf("default poll wait durations = %v, want [15s 15s]", waitDurations)
	}

	// HeartbeatInterval >= LeaseTTL clamps to LeaseTTL/3 so renewal fires inside TTL.
	hbSeen := make(chan struct{}, 1)
	hbStore := &fakeStore{rec: claimed("")}
	hbStore.heartbeatFn = func(int) error {
		select {
		case hbSeen <- struct{}{}:
		default:
		}
		return nil
	}
	clamped := &runner.Runner{
		Store: hbStore,
		Config: runner.Config{
			LeaseOwner:        "owner-a",
			LeaseTTL:          30 * time.Millisecond,
			HeartbeatInterval: 30 * time.Millisecond,
		},
		Stages: []runner.Stage{stageFunc(func(ctx context.Context, _ *pgretirement.ClaimedRetirement) error {
			select {
			case <-hbSeen:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(25 * time.Millisecond):
				return errors.New("heartbeat was not clamped below LeaseTTL")
			}
		})},
	}
	if _, err := clamped.RunOnce(context.Background()); err != nil {
		t.Fatalf("clamped heartbeat RunOnce: %v", err)
	}

	// Invalid runner rejected by Run.
	if err := (&runner.Runner{}).Run(context.Background()); !errors.Is(err, runner.ErrStoreRequired) {
		t.Fatalf("Run validation err = %v, want ErrStoreRequired", err)
	}
}
