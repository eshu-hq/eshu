// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

var errLateRollupRenewal = errors.New("renewal failed after stop")

// lateRenewalOutcome is what the rollup heartbeat did with a renewal that
// returned only after stop: whether it cancelled the tick's work context,
// what it logged, and the lease calls the store saw.
type lateRenewalOutcome struct {
	workCancelled bool
	logs          string
	calls         []leaseCall
}

// runLateRollupRenewalAfterStop starts the heartbeat with a one-minute TTL
// (so the renewal cap, not the TTL, bounds the renewal), holds its first
// renewal in flight, requests stop, and only once stop has cancelled the
// heartbeat (synctest.Wait: the stop goroutine is durably blocked waiting
// for the renewal) lets the renewal return granted and err.
func runLateRollupRenewalAfterStop(t *testing.T, granted bool, err error) lateRenewalOutcome {
	t.Helper()
	workCtx, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextManager{claimFn: func(context.Context, int) (bool, error) {
		once.Do(func() { close(started) })
		<-gate
		return granted, err
	}}
	var logs bytes.Buffer
	m := leaseContextMaintainer(nil, leases)
	m.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	stop := m.startLeaseHeartbeat(workCtx, cancelWork, "o-1", time.Minute)
	<-started
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	synctest.Wait()
	close(gate)
	<-stopped
	return lateRenewalOutcome{workCancelled: workCtx.Err() != nil, logs: logs.String(), calls: leases.leaseCalls()}
}

// TestRollupHeartbeatReportsRefusalAfterStop: a refusal means another
// owner holds the rollup lease, and stop waits for the renewal before the
// release, so this owner's release cannot cause it. The lost-lease WARN and
// the work cancel must still happen after stop (#12560).
func TestRollupHeartbeatReportsRefusalAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		got := runLateRollupRenewalAfterStop(t, false, nil)
		if !strings.Contains(got.logs, "lost advisory catalog rollup lease during tick") {
			t.Fatalf("logs = %q, want the lost-lease WARN for a renewal refused after stop", got.logs)
		}
		if !got.workCancelled {
			t.Fatal("work context live after a renewal refused after stop, want it cancelled")
		}
		assertLeaseCallsBoundedAndScoped(t, got.calls)
	})
}

// TestRollupHeartbeatDropsRenewalErrorAfterStop: no renewal error proves
// the lease was lost, no work remains after stop, and the owner-scoped
// release that follows settles the row, so a late error is dropped.
func TestRollupHeartbeatDropsRenewalErrorAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		got := runLateRollupRenewalAfterStop(t, false, errLateRollupRenewal)
		if strings.Contains(got.logs, "rollup lease") {
			t.Fatalf("logs = %q, want no renewal log for a renewal that failed after stop", got.logs)
		}
		if got.workCancelled {
			t.Fatal("work context cancelled by a renewal that failed after stop, want it live")
		}
		assertLeaseCallsBoundedAndScoped(t, got.calls)
	})
}
