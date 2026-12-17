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
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

func TestPackageManifestBackfillWaitsForCancellationAndDrain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wait := startPackageManifestConsumptionKeyBackfill(ctx, func(runCtx context.Context) error {
		close(started)
		<-runCtx.Done()
		<-release
		close(finished)
		return runCtx.Err()
	}, logger)

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("backfill did not start")
	}
	cancel()
	waited := make(chan struct{})
	go func() {
		wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("cleanup returned before in-flight backfill stopped")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not wait for backfill to stop")
	}
	select {
	case <-finished:
	default:
		t.Fatal("backfill still running after cleanup")
	}
}

func TestPackageManifestBackfillPollInterval(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ran           bool
		ready         bool
		repairPending bool
		err           error
		want          time.Duration
	}{
		{name: "initial backfill", ran: true, ready: false, want: time.Second},
		{name: "ready repair", ran: true, ready: true, want: 30 * time.Second},
		{name: "ready with a pending sbt repair", ran: true, ready: true, repairPending: true, want: time.Second},
		{name: "contended replica with a pending sbt repair", ran: false, repairPending: true, want: 30 * time.Second},
		{name: "failed pass with a pending sbt repair", ran: true, repairPending: true, err: context.DeadlineExceeded, want: 30 * time.Second},
		{name: "contended replica", ran: false, want: 30 * time.Second},
		{name: "failed pass", ran: true, err: context.DeadlineExceeded, want: 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := packageManifestBackfillPollInterval(tc.ran, tc.ready, tc.repairPending, tc.err); got != tc.want {
				t.Fatalf("poll interval = %v, want %v", got, tc.want)
			}
		})
	}
}

type argoCDMaintenanceProbe struct {
	mu       sync.Mutex
	lockArgs [][]driver.Value
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}
	once     sync.Once
	contend  bool
}

func (p *argoCDMaintenanceProbe) Connect(context.Context) (driver.Conn, error) {
	return &argoCDMaintenanceProbeConn{probe: p}, nil
}
func (p *argoCDMaintenanceProbe) Driver() driver.Driver { return supportsLockProbeDriver{} }

type argoCDMaintenanceProbeConn struct{ probe *argoCDMaintenanceProbe }

func (c *argoCDMaintenanceProbeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unsupported")
}
func (c *argoCDMaintenanceProbeConn) Close() error { return nil }
func (c *argoCDMaintenanceProbeConn) Begin() (driver.Tx, error) {
	return argoCDMaintenanceProbeTx{}, nil
}

type argoCDMaintenanceProbeTx struct{}

func (argoCDMaintenanceProbeTx) Commit() error   { return nil }
func (argoCDMaintenanceProbeTx) Rollback() error { return nil }

func (c *argoCDMaintenanceProbeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "pg_try_advisory_lock"):
		vals := make([]driver.Value, len(args))
		for i, a := range args {
			vals[i] = a.Value
		}
		c.probe.mu.Lock()
		c.probe.lockArgs = append(c.probe.lockArgs, vals)
		c.probe.mu.Unlock()
		if c.probe.contend {
			c.probe.once.Do(func() { close(c.probe.started) })
			return &supportsLockProbeRows{value: false}, nil
		}
		return &supportsLockProbeRows{value: true}, nil
	case strings.Contains(query, "pg_advisory_unlock"):
		return &supportsLockProbeRows{value: true}, nil
	case query == backfill.CountActiveUnindexedArgoCDPartitionsQuery:
		return &supportsLockProbeCountRows{count: 0}, nil
	case query == backfill.ListArgoCDManifestScopeIndexParitySampleQuery:
		return &supportsLockProbeEmptyRows{}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

type supportsLockProbeCountRows struct {
	count int64
	done  bool
}

func (r *supportsLockProbeCountRows) Columns() []string { return []string{"count"} }
func (r *supportsLockProbeCountRows) Close() error      { return nil }
func (r *supportsLockProbeCountRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.count
	return nil
}

type supportsLockProbeEmptyRows struct{}

func (*supportsLockProbeEmptyRows) Columns() []string           { return []string{"scope_id", "generation_id"} }
func (*supportsLockProbeEmptyRows) Close() error                { return nil }
func (*supportsLockProbeEmptyRows) Next(_ []driver.Value) error { return io.EOF }

func (c *argoCDMaintenanceProbeConn) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "SET LOCAL statement_timeout") {
		return driver.RowsAffected(0), nil
	}
	if strings.Contains(query, "argocd_manifest_scope_index") {
		if c.probe.started != nil {
			c.probe.once.Do(func() { close(c.probe.started) })
		}
		if c.probe.release != nil {
			<-ctx.Done()
			<-c.probe.release
			close(c.probe.finished)
			return nil, ctx.Err()
		}
		return driver.RowsAffected(0), nil
	}
	return nil, errors.New("unexpected exec: " + query)
}

var (
	_ driver.QueryerContext = (*argoCDMaintenanceProbeConn)(nil)
	_ driver.ExecerContext  = (*argoCDMaintenanceProbeConn)(nil)
)

func TestStartArgoCDManifestScopeIndexMaintenanceLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("waits_for_in_flight_pass_to_drain_after_cancel", func(t *testing.T) {
		t.Parallel()
		probe := &argoCDMaintenanceProbe{
			started:  make(chan struct{}),
			release:  make(chan struct{}),
			finished: make(chan struct{}),
		}
		database := sql.OpenDB(probe)
		defer database.Close()
		lockPool := sql.OpenDB(probe)
		defer lockPool.Close()

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wait := startArgoCDManifestScopeIndexMaintenance(ctx, database, lockPool, nil, logger, nil)
		select {
		case <-probe.started:
		case <-time.After(2 * time.Second):
			t.Fatal("argocd scope index maintenance did not start")
		}

		cancel()
		waited := make(chan struct{})
		go func() {
			wait()
			close(waited)
		}()
		select {
		case <-waited:
			t.Fatal("wait returned before in-flight maintenance pass stopped")
		case <-time.After(25 * time.Millisecond):
		}

		close(probe.release)
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			t.Fatal("wait did not complete after in-flight pass finished")
		}
		select {
		case <-probe.finished:
		default:
			t.Fatal("in-flight maintenance pass still running after wait returned")
		}

		probe.mu.Lock()
		gotArgs := append([][]driver.Value(nil), probe.lockArgs...)
		probe.mu.Unlock()
		if len(gotArgs) == 0 || len(gotArgs[0]) != 2 || gotArgs[0][0] != int64(argoCDScopeIndexAdvisoryLockClass) || gotArgs[0][1] != int64(argoCDScopeIndexAdvisoryLockID) {
			t.Fatalf("advisory lock args = %#v, want [%d, %d]", gotArgs, argoCDScopeIndexAdvisoryLockClass, argoCDScopeIndexAdvisoryLockID)
		}
		if strings.Contains(logs.String(), "level=ERROR") {
			t.Fatalf("unexpected error log on cancellation: %q", logs.String())
		}
	})

	t.Run("contended_replica_exits_cleanly_on_cancel_without_error", func(t *testing.T) {
		t.Parallel()
		probe := &argoCDMaintenanceProbe{
			started: make(chan struct{}),
			contend: true,
		}
		database := sql.OpenDB(probe)
		defer database.Close()
		lockPool := sql.OpenDB(probe)
		defer lockPool.Close()

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wait := startArgoCDManifestScopeIndexMaintenance(ctx, database, lockPool, nil, logger, nil)
		select {
		case <-probe.started:
		case <-time.After(2 * time.Second):
			t.Fatal("contended replica did not attempt advisory lock")
		}
		cancel()
		waited := make(chan struct{})
		go func() {
			wait()
			close(waited)
		}()
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
			t.Fatal("contended wait did not return after cancel")
		}
		if strings.Contains(logs.String(), "level=ERROR") {
			t.Fatalf("contended replica must not log error: %q", logs.String())
		}
	})

	t.Run("pool_of_one_dedicated_lock_pool_avoids_self_deadlock", func(t *testing.T) {
		t.Parallel()
		dbProbe := &argoCDMaintenanceProbe{}
		lockProbe := &argoCDMaintenanceProbe{}
		database := sql.OpenDB(dbProbe)
		defer database.Close()
		database.SetMaxOpenConns(1)
		lockPool := sql.OpenDB(lockProbe)
		defer lockPool.Close()
		lockPool.SetMaxOpenConns(1)

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		// Signal pass completion once the read pool answers the parity sample query
		// while lockPool holds the session advisory lock.
		wait := startArgoCDManifestScopeIndexMaintenance(ctx, database, lockPool, nil, logger, nil)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			lockProbe.mu.Lock()
			locks := len(lockProbe.lockArgs)
			lockProbe.mu.Unlock()
			if locks > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		wait()

		lockProbe.mu.Lock()
		locks := len(lockProbe.lockArgs)
		lockProbe.mu.Unlock()
		if locks == 0 {
			t.Fatal("lockPool never acquired advisory lock")
		}
		if strings.Contains(logs.String(), "level=ERROR") {
			t.Fatalf("pool-of-one pass logged error (self-deadlock or query failure): %q", logs.String())
		}
	})

	t.Run("rejects_shared_lock_pool", func(t *testing.T) {
		t.Parallel()
		probe := &argoCDMaintenanceProbe{}
		database := sql.OpenDB(probe)
		defer database.Close()

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		wait := startArgoCDManifestScopeIndexMaintenance(context.Background(), database, database, nil, logger, nil)
		wait()
		if !strings.Contains(logs.String(), "dedicated lock pool distinct from shared database") {
			t.Fatalf("expected error log refusing shared lock pool, got: %q", logs.String())
		}
	})
}

// TestRunWiresArgoCDScopeIndexDedicatedLockPoolAndShutdownOrder pins the
// production wiring (#11942 F1): run must open argoCDScopeIndexLockPool via
// openArgoCDScopeIndexLockPool, thread it (never db) through
// startGeneralMaintenanceLoops into startArgoCDManifestScopeIndexMaintenance, and
// close it via closeArgoCDScopeIndexLockPool after waitGeneralMaintenance() in
// the shutdown defer.
func TestRunWiresArgoCDScopeIndexDedicatedLockPoolAndShutdownOrder(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	dir := filepath.Dir(filename)
	runSrc, err := os.ReadFile(filepath.Join(dir, "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	runBody, ok := extractFuncBody(string(runSrc), "func run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	if !strings.Contains(runBody, "openArgoCDScopeIndexLockPool(") {
		t.Fatal("run does not call openArgoCDScopeIndexLockPool(")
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
	closeIdx := strings.Index(block, "closeArgoCDScopeIndexLockPool(")
	if waitIdx == -1 || closeIdx == -1 || closeIdx < waitIdx {
		t.Fatalf("shutdown defer must close argoCDScopeIndexLockPool after waitGeneralMaintenance():\n%s", block)
	}

	maintCall := regexp.MustCompile(`startGeneralMaintenanceLoops\([^)]*\)`)
	call := maintCall.FindString(runBody)
	if call == "" || !strings.Contains(call, "argoCDScopeIndexLockPool") {
		t.Fatalf("startGeneralMaintenanceLoops call does not pass argoCDScopeIndexLockPool: %q", call)
	}

	maintBody, ok := extractFuncBody(string(runSrc), "func startGeneralMaintenanceLoops(")
	if !ok {
		t.Fatal("func startGeneralMaintenanceLoops( not found in run.go")
	}
	if !strings.Contains(maintBody, "startArgoCDManifestScopeIndexMaintenance(ctx, db, argoCDScopeIndexLockPool,") {
		t.Fatalf("startGeneralMaintenanceLoops does not pass argoCDScopeIndexLockPool separately from db:\n%s", maintBody)
	}
	if !strings.Contains(runBody, "gate := newGeneralMaintenanceGate(db, instruments, logger)") {
		t.Fatalf("run must construct one shared maintenance gate:\n%s", runBody)
	}
	if !strings.Contains(runBody, "Gate: gate,") {
		t.Fatalf("run must pass the shared gate to the secret-lines repairer:\n%s", runBody)
	}
	if !strings.Contains(runBody, "buildObservedReducerService(parent, db, neo4jExecutor, cypherExecutor, neo4jReader, graphReader, os.Getenv, tracer, instruments, meter, logger, gate)") {
		t.Fatalf("run must pass the shared gate to buildObservedReducerService:\n%s", runBody)
	}
	for _, wantCall := range []string{
		"runPackageManifestConsumptionKeyBackfillWithGate(runCtx, db, instruments, logger, gate)",
		"runSecurityAlertKeyBackfillWithGate(runCtx, db, securityAlertKeyBackfillCfg, instruments, logger, gate)",
		"runRelationshipReferenceKeyBackfillWithGate(runCtx, db, relationshipReferenceKeyBackfillCfg, instruments, logger, gate)",
		"runFactRecordsDomainFamilyBackfill(runCtx, db, domainFamilyBackfillCfg, instruments, logger, gate)",
		"runFactRecordsPartitionShadowBackfill(runCtx, db, partitionShadowBackfillCfg, logger, gate)",
		"startArgoCDManifestScopeIndexMaintenance(ctx, db, argoCDScopeIndexLockPool, instruments, logger, gate)",
		"startRelationshipMaintenanceBackstop(ctx, backstopEnabled, backstopCfg, db, instruments, logger, gate)",
		"startSearchDocumentSweeper(ctx, db, logger, gate)",
		"startConfigStateDriftCatchUpSweeper(ctx, db, instruments, logger, gate)",
	} {
		if !strings.Contains(maintBody, wantCall) {
			t.Fatalf("startGeneralMaintenanceLoops missing shared-gate call %q:\n%s", wantCall, maintBody)
		}
	}
}

func TestMaintenanceGatePausePollAndAcquireBehavior(t *testing.T) {
	t.Parallel()

	if got := maintGatePausePollInterval(maintgate.PauseReasonConcurrencyLimit, 2*time.Second, 5*time.Minute); got != 2*time.Second {
		t.Fatalf("concurrency_limit poll = %v, want 2s", got)
	}
	if got := maintGatePausePollInterval(maintgate.PauseReasonIndexBuild, 2*time.Second, 5*time.Minute); got != time.Minute {
		t.Fatalf("index_build poll = %v, want 1m cap", got)
	}
	if got := maintGatePausePollInterval(maintgate.PauseReasonReplayLag, time.Second, 30*time.Second); got != 30*time.Second {
		t.Fatalf("replay_lag poll = %v, want 30s idle", got)
	}

	// Paused gate sleeps and returns paused=true without holding a slot;
	// nil DB gate fails closed without panicking.
	nilDBGate := newGeneralMaintenanceGate(nil, nil, nil)
	if _, reason, err := nilDBGate.Acquire(context.Background(), "test_loop"); err == nil || reason != maintgate.PauseReasonProbeError {
		t.Fatalf("newGeneralMaintenanceGate(nil).Acquire = (reason=%q, err=%v), want probe_error", reason, err)
	}

	pausedGate := maintgate.New(maintgate.Config{
		MaxConcurrent: 1,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{IndexBuilding: true}, nil
		},
	})
	rel, paused, err := acquireMaintenanceGate(context.Background(), pausedGate, "test_loop", time.Millisecond, 5*time.Millisecond)
	if err != nil || !paused || rel != nil {
		t.Fatalf("paused acquireMaintenanceGate = (rel=%v, paused=%v, err=%v), want (false, true, nil)", rel != nil, paused, err)
	}

	healthyGate := maintgate.New(maintgate.Config{
		MaxConcurrent: 1,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
	})
	rel, paused, err = acquireMaintenanceGate(context.Background(), healthyGate, "test_loop", time.Millisecond, 5*time.Millisecond)
	if err != nil || paused || rel == nil {
		t.Fatalf("healthy acquireMaintenanceGate = (rel=%v, paused=%v, err=%v), want (true, false, nil)", rel != nil, paused, err)
	}
	rel()
}
