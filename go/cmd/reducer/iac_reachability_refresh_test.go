// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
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
	refresher.pass(context.Background())
	if got := calls.Load(); got != 1 {
		t.Fatalf("materialize calls = %d, want 1", got)
	}
	// The gate slot must be released when the pass ends: a second pass
	// acquires it again instead of hitting the concurrency limit.
	refresher.pass(context.Background())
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
	refresher.pass(context.Background())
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
	refresher.pass(context.Background())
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
		database := sql.OpenDB(probe)
		defer func() { _ = database.Close() }()

		var calls atomic.Int32
		refresher := newIaCReachabilityRefresher(iacReachabilityRefreshConfig{Interval: time.Hour}, database, nil, nil, nil, healthyIaCGate(1))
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
		database := sql.OpenDB(probe)
		defer func() { _ = database.Close() }()

		var calls atomic.Int32
		refresher := newIaCReachabilityRefresher(iacReachabilityRefreshConfig{Interval: time.Hour}, database, nil, nil, nil, healthyIaCGate(1))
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
	refresher.pass(context.Background())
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
	if !strings.Contains(maintBody, "startIaCReachabilityRefresh(ctx, iacReachabilityRefreshCfg, db, tracer, instruments, logger, gate)") {
		t.Fatalf("startGeneralMaintenanceLoops does not start the IaC reachability refresh with the shared gate:\n%s", maintBody)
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
}
