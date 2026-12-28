// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestLoadIaCReachabilityRefreshConfig(t *testing.T) {
	t.Parallel()

	getenvFrom := func(env map[string]string) func(string) string {
		return func(key string) string { return env[key] }
	}

	cfg, err := loadIaCReachabilityRefreshConfig(getenvFrom(nil))
	if err != nil {
		t.Fatalf("default config error = %v", err)
	}
	if cfg.Interval != 15*time.Minute {
		t.Fatalf("default interval = %v, want 15m", cfg.Interval)
	}

	cfg, err = loadIaCReachabilityRefreshConfig(getenvFrom(map[string]string{
		iacReachabilityRefreshIntervalEnv: "45s",
	}))
	if err != nil {
		t.Fatalf("custom config error = %v", err)
	}
	if cfg.Interval != 45*time.Second {
		t.Fatalf("custom interval = %v, want 45s", cfg.Interval)
	}

	for _, raw := range []string{"banana", "0s", "-5m"} {
		if _, err := loadIaCReachabilityRefreshConfig(getenvFrom(map[string]string{
			iacReachabilityRefreshIntervalEnv: raw,
		})); err == nil || !strings.Contains(err.Error(), iacReachabilityRefreshIntervalEnv) {
			t.Fatalf("interval %q error = %v, want an error naming %s", raw, err, iacReachabilityRefreshIntervalEnv)
		}
	}

	// The startup loader must surface the same failure so a bad value
	// stops reducer startup instead of silently keeping the default.
	if _, err := loadMaintenanceStartupConfigs(getenvFrom(map[string]string{
		iacReachabilityRefreshIntervalEnv: "banana",
	})); err == nil || !strings.Contains(err.Error(), iacReachabilityRefreshIntervalEnv) {
		t.Fatalf("loadMaintenanceStartupConfigs error = %v, want an error naming %s", err, iacReachabilityRefreshIntervalEnv)
	}
}

func healthyIaCGate(maxConcurrent int) *maintgate.Gate {
	return maintgate.New(maintgate.Config{
		MaxConcurrent: maxConcurrent,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
	})
}

func stubIaCRefresher(gate *maintgate.Gate, materialize func(context.Context) error) *iacReachabilityRefresher {
	return &iacReachabilityRefresher{
		interval:     time.Hour,
		gate:         gate,
		gateFastPoll: time.Millisecond,
		gateIdlePoll: 5 * time.Millisecond,
		materialize:  materialize,
		tryLeadership: func(ctx context.Context, fn func(context.Context) error) (bool, error) {
			return true, fn(ctx)
		},
	}
}

func TestIaCReachabilityRefreshPassRunsMaterializeUnderGate(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	refresher := stubIaCRefresher(healthyIaCGate(1), func(context.Context) error {
		calls.Add(1)
		return nil
	})
	if paused := refresher.pass(context.Background()); paused {
		t.Fatal("pass returned paused=true under a healthy gate")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("materialize calls = %d, want 1", got)
	}
	// The gate slot must be released when the pass ends: a second pass
	// acquires it again instead of hitting the concurrency limit.
	if paused := refresher.pass(context.Background()); paused {
		t.Fatal("second pass returned paused=true under a healthy gate")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("materialize calls after second pass = %d, want 2 (gate slot leaked)", got)
	}
}

func TestIaCReachabilityRefreshPassSkipsWhenGatePaused(t *testing.T) {
	t.Parallel()

	pausedGate := maintgate.New(maintgate.Config{
		MaxConcurrent: 1,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{IndexBuilding: true}, nil
		},
	})
	var calls atomic.Int32
	refresher := stubIaCRefresher(pausedGate, func(context.Context) error {
		calls.Add(1)
		return nil
	})
	if paused := refresher.pass(context.Background()); !paused {
		t.Fatal("pass returned paused=false while the gate is paused")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("materialize calls = %d, want 0 while the gate is paused", got)
	}
}

func TestIaCReachabilityRefreshPassSkipsWhenGateContended(t *testing.T) {
	t.Parallel()

	gate := healthyIaCGate(1)
	release, reason, err := gate.Acquire(context.Background(), "other_loop")
	if err != nil || reason != "" || release == nil {
		t.Fatalf("hold gate slot = (reason=%q, err=%v), want acquired", reason, err)
	}
	defer release()

	var calls atomic.Int32
	refresher := stubIaCRefresher(gate, func(context.Context) error {
		calls.Add(1)
		return nil
	})
	if paused := refresher.pass(context.Background()); !paused {
		t.Fatal("pass returned paused=false while every gate slot is held")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("materialize calls = %d, want 0 while every gate slot is held", got)
	}
}

func TestIaCReachabilityRefreshAdvisoryLockElection(t *testing.T) {
	t.Parallel()

	if iacReachabilityAdvisoryLockClass != 5318 || iacReachabilityAdvisoryLockID != 13460 {
		t.Fatalf("advisory lock = (%d, %d), want (5318, 13460)", iacReachabilityAdvisoryLockClass, iacReachabilityAdvisoryLockID)
	}

	t.Run("elected replica materializes and unlocks", func(t *testing.T) {
		t.Parallel()
		probe := &supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)}
		lockPool := sql.OpenDB(probe)
		defer func() { _ = lockPool.Close() }()
		sharedDB := sql.OpenDB(&supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)})
		defer func() { _ = sharedDB.Close() }()

		var calls atomic.Int32
		refresher := newIaCReachabilityRefresher(iacReachabilityRefreshConfig{Interval: time.Hour}, sharedDB, lockPool, nil, nil, nil, healthyIaCGate(1))
		refresher.materialize = func(context.Context) error {
			calls.Add(1)
			return nil
		}
		refresher.pass(context.Background())
		if got := calls.Load(); got != 1 {
			t.Fatalf("materialize calls = %d, want 1 for the elected replica", got)
		}
		statements := strings.Join(probe.statements(), "\n")
		if !strings.Contains(statements, "pg_try_advisory_lock") || !strings.Contains(statements, "pg_advisory_unlock") {
			t.Fatalf("lock statements = %q, want try-lock then unlock", statements)
		}
	})

	t.Run("contended replica skips without materializing", func(t *testing.T) {
		t.Parallel()
		probe := &supportsLockProbe{lock: lockReply(false), unlock: lockReply(true)}
		lockPool := sql.OpenDB(probe)
		defer func() { _ = lockPool.Close() }()
		sharedDB := sql.OpenDB(&supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)})
		defer func() { _ = sharedDB.Close() }()

		var calls atomic.Int32
		refresher := newIaCReachabilityRefresher(iacReachabilityRefreshConfig{Interval: time.Hour}, sharedDB, lockPool, nil, nil, nil, healthyIaCGate(1))
		refresher.materialize = func(context.Context) error {
			calls.Add(1)
			return nil
		}
		refresher.pass(context.Background())
		if got := calls.Load(); got != 0 {
			t.Fatalf("materialize calls = %d, want 0 for a contended replica", got)
		}
	})
}

func TestIaCReachabilityRefreshPassFailureIsLoggedNotFatal(t *testing.T) {
	t.Parallel()

	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	refresher := stubIaCRefresher(healthyIaCGate(1), func(context.Context) error {
		return errors.New("materialize boom")
	})
	refresher.logger = logger
	if paused := refresher.pass(context.Background()); paused {
		t.Fatal("failed pass returned paused=true")
	}
	if !strings.Contains(logs.String(), "iac reachability refresh pass failed") || !strings.Contains(logs.String(), "materialize boom") {
		t.Fatalf("logs = %q, want the failed pass logged with its error", logs.String())
	}
}

func TestIaCReachabilityRefreshStopsOnContextCancel(t *testing.T) {
	t.Parallel()

	passed := make(chan struct{}, 1)
	refresher := stubIaCRefresher(healthyIaCGate(1), func(context.Context) error {
		select {
		case passed <- struct{}{}:
		default:
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	wait := startIaCReachabilityRefresher(ctx, refresher)

	select {
	case <-passed:
	case <-time.After(5 * time.Second):
		t.Fatal("first refresh pass did not run at startup")
	}
	cancel()
	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("wait() did not return promptly after context cancel")
	}
}

// TestStartGeneralMaintenanceLoopsWiresIaCReachabilityRefresh pins the
// production wiring: the loop starts from startGeneralMaintenanceLoops
// (so ESHU_REDUCER_MAINTENANCE_ENABLED gates it), receives the shared
// gate and the startup-loaded interval config, and its wait function is
// waited on during shutdown.
func TestStartGeneralMaintenanceLoopsWiresIaCReachabilityRefresh(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	runSrc, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	maintBody, ok := extractFuncBody(string(runSrc), "func startGeneralMaintenanceLoops(")
	if !ok {
		t.Fatal("func startGeneralMaintenanceLoops( not found in run.go")
	}
	if !strings.Contains(maintBody, "startIaCReachabilityRefresh(ctx, iacReachabilityRefreshCfg, db, iacReachabilityLockPool, tracer, instruments, logger, gate)") {
		t.Fatalf("startGeneralMaintenanceLoops does not start the IaC reachability refresh with the dedicated lock pool separately from db and the shared gate:\n%s", maintBody)
	}
	if !strings.Contains(maintBody, "waitIaCReachabilityRefresh()") {
		t.Fatalf("startGeneralMaintenanceLoops shutdown does not wait for the IaC reachability refresh:\n%s", maintBody)
	}
	runBody, ok := extractFuncBody(string(runSrc), "func run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	if !strings.Contains(runBody, "startupCfg.iacReachabilityRefresh") {
		t.Fatalf("run does not pass the startup-loaded IaC refresh config:\n%s", runBody)
	}
	if !strings.Contains(runBody, "openIaCReachabilityLockPool(parent, startupCfg.maintenanceEnabled, os.Getenv)") {
		t.Fatalf("run does not open the dedicated IaC reachability lock pool:\n%s", runBody)
	}
	if !strings.Contains(runBody, "iacReachabilityLockPool, graphBackend") {
		t.Fatalf("run does not thread iacReachabilityLockPool through startGeneralMaintenanceLoops:\n%s", runBody)
	}
	const deferHead = "defer func() {\n\t\tstop()\n"
	start := strings.Index(runBody, deferHead)
	if start == -1 {
		t.Fatalf("run has no shutdown defer beginning with stop():\n%s", runBody)
	}
	block := runBody[start:]
	if end := strings.Index(block, "\n\t}()"); end != -1 {
		block = block[:end]
	}
	waitIdx := strings.Index(block, "waitGeneralMaintenance()")
	closeIdx := strings.Index(block, "closeIaCReachabilityLockPool(iacReachabilityLockPool)")
	if waitIdx == -1 || closeIdx == -1 || closeIdx < waitIdx {
		t.Fatalf("shutdown defer must close iacReachabilityLockPool after waitGeneralMaintenance():\n%s", block)
	}
}

// TestStartIaCReachabilityRefreshRefusesSharedLockPool pins the guard:
// the loop must not start when the lock pool is the shared database (or
// missing), because the pinned advisory-lock session would starve the
// materializer on a MaxOpenConns=1 shared pool.
func TestStartIaCReachabilityRefreshRefusesSharedLockPool(t *testing.T) {
	t.Parallel()

	sharedDB := sql.OpenDB(&supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)})
	defer func() { _ = sharedDB.Close() }()

	for name, lockPool := range map[string]*sql.DB{"shared pool": sharedDB, "nil pool": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs syncBuffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			wait := startIaCReachabilityRefresh(context.Background(), iacReachabilityRefreshConfig{Interval: time.Hour}, sharedDB, lockPool, nil, nil, logger, healthyIaCGate(1))
			done := make(chan struct{})
			go func() { wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("wait() blocked: the refresh loop started despite the shared lock pool")
			}
			if !strings.Contains(logs.String(), "requires a dedicated lock pool distinct from shared database") {
				t.Fatalf("logs = %q, want the dedicated-lock-pool refusal", logs.String())
			}
		})
	}
}

// oneRowProbe answers every query with a single int64(1) row, standing in
// for the shared runtime pool in the pool-of-one regression below.
type oneRowProbe struct{}

func (oneRowProbe) Connect(context.Context) (driver.Conn, error) { return oneRowProbeConn{}, nil }
func (oneRowProbe) Driver() driver.Driver                        { return oneRowProbeDriver{} }

type oneRowProbeDriver struct{}

func (oneRowProbeDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("open through the connector")
}

type oneRowProbeConn struct{}

func (oneRowProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}
func (oneRowProbeConn) Close() error { return nil }
func (oneRowProbeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transaction not supported")
}

func (oneRowProbeConn) QueryContext(_ context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	return &oneRowProbeRows{}, nil
}

var _ driver.QueryerContext = oneRowProbeConn{}

type oneRowProbeRows struct{ done bool }

func (r *oneRowProbeRows) Columns() []string { return []string{"value"} }
func (r *oneRowProbeRows) Close() error      { return nil }
func (r *oneRowProbeRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	dest[0] = int64(1)
	r.done = true
	return nil
}

// TestIaCReachabilityRefreshPassNoDeadlockWithPoolsOfOne is the
// MaxOpenConns=1 regression: the advisory lock pins the lock pool's only
// connection for the whole pass while the materializer queries through a
// separate MaxOpenConns=1 shared pool. Binding the lock to the shared
// pool (the old wiring) blocks that query forever.
func TestIaCReachabilityRefreshPassNoDeadlockWithPoolsOfOne(t *testing.T) {
	t.Parallel()

	lockPool := sql.OpenDB(&supportsLockProbe{lock: lockReply(true), unlock: lockReply(true)})
	lockPool.SetMaxOpenConns(1)
	lockPool.SetMaxIdleConns(0)
	defer func() { _ = lockPool.Close() }()
	sharedDB := sql.OpenDB(oneRowProbe{})
	sharedDB.SetMaxOpenConns(1)
	sharedDB.SetMaxIdleConns(0)
	defer func() { _ = sharedDB.Close() }()

	refresher := newIaCReachabilityRefresher(iacReachabilityRefreshConfig{Interval: time.Hour}, sharedDB, lockPool, nil, nil, nil, healthyIaCGate(1))
	var calls atomic.Int32
	var materializeErr atomic.Value
	refresher.materialize = func(ctx context.Context) error {
		calls.Add(1)
		var value int64
		err := sharedDB.QueryRowContext(ctx, "SELECT 1").Scan(&value)
		if err != nil {
			materializeErr.Store(err)
		}
		return err
	}

	done := make(chan struct{})
	go func() { refresher.pass(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("pass deadlocked with MaxOpenConns=1 pools: the advisory lock must come from the dedicated lock pool")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("materialize calls = %d, want 1", got)
	}
	if err, _ := materializeErr.Load().(error); err != nil {
		t.Fatalf("materialize query on the shared pool failed while the lock was held: %v", err)
	}
}

// TestIaCReachabilityRefreshPassTimeoutReleasesGate proves a wedged pass
// is cut off by the per-pass timeout and hands its maintgate slot back,
// instead of pinning the shared gate until shutdown.
func TestIaCReachabilityRefreshPassTimeoutReleasesGate(t *testing.T) {
	t.Parallel()

	var wedge atomic.Bool
	wedge.Store(true)
	var calls atomic.Int32
	refresher := stubIaCRefresher(healthyIaCGate(1), func(ctx context.Context) error {
		calls.Add(1)
		if wedge.Load() {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	refresher.passTimeout = 50 * time.Millisecond

	done := make(chan struct{})
	go func() { refresher.pass(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("wedged pass did not return after its per-pass timeout")
	}
	wedge.Store(false)
	refresher.pass(context.Background())
	if got := calls.Load(); got != 2 {
		t.Fatalf("materialize calls = %d, want 2 (gate slot leaked by the timed-out pass)", got)
	}
	if defaultIaCReachabilityPassTimeout != 10*time.Minute {
		t.Fatalf("defaultIaCReachabilityPassTimeout = %v, want 10m", defaultIaCReachabilityPassTimeout)
	}
}

func TestIaCReachabilityRefreshRetriesPromptlyAfterGatePause(t *testing.T) {
	t.Parallel()

	gate := healthyIaCGate(1)
	release, reason, err := gate.Acquire(context.Background(), "other_loop")
	if err != nil || reason != "" || release == nil {
		t.Fatalf("hold gate slot = (reason=%q, err=%v), want acquired", reason, err)
	}
	var logs syncBuffer
	ran := make(chan struct{}, 1)
	refresher := stubIaCRefresher(gate, func(context.Context) error {
		select {
		case ran <- struct{}{}:
		default:
		}
		return nil
	})
	refresher.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	wait := startIaCReachabilityRefresher(ctx, refresher)
	defer func() { cancel(); wait() }()

	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(logs.String(), "paused by maintenance gate"); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("refresher did not observe the contended maintgate pause before release")
		}
	}
	release()
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("refresher slept for full interval instead of retrying after maintgate pause")
	}
}
