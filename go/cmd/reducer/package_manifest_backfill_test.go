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
	"strings"
	"sync"
	"testing"
	"time"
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
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func (c *argoCDMaintenanceProbeConn) ExecContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "SET LOCAL statement_timeout") {
		return driver.RowsAffected(0), nil
	}
	if strings.Contains(query, "argocd_manifest_scope_index") {
		c.probe.once.Do(func() { close(c.probe.started) })
		<-ctx.Done()
		<-c.probe.release
		close(c.probe.finished)
		return nil, ctx.Err()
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

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wait := startArgoCDManifestScopeIndexMaintenance(ctx, database, nil, logger)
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

		var logs syncBuffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		wait := startArgoCDManifestScopeIndexMaintenance(ctx, database, nil, logger)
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
}
