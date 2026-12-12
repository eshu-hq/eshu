// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

var errLateRetentionRenewal = errors.New("renewal failed after stop")

// lateRetentionOutcome is what a retention pass did with a renewal that
// returned only after its release began stopping the heartbeat.
type lateRetentionOutcome struct {
	releases int
	logs     string
	calls    []leaseCall
}

// runLateRetentionRenewalAfterStop claims the lease, holds the first
// renewal in flight, calls the pass's release, and only once the release
// has cancelled the heartbeat (synctest.Wait: the release goroutine is
// durably blocked waiting for the renewal) lets the renewal return granted
// and err.
func runLateRetentionRenewalAfterStop(t *testing.T, granted bool, err error) lateRetentionOutcome {
	t.Helper()
	started, gate := make(chan struct{}), make(chan struct{})
	var once sync.Once
	leases := &leaseContextManager{claimFn: func(_ context.Context, call int) (bool, error) {
		if call == 1 {
			return true, nil
		}
		once.Do(func() { close(started) })
		<-gate
		return granted, err
	}}
	var logs bytes.Buffer
	runner := &Runner{
		LeaseManager: leases,
		Logger:       slog.New(slog.NewTextHandler(&logs, nil)),
		Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
	}
	_, acquired, release, acquireErr := runner.acquirePartitionLease(context.Background())
	require.NoError(t, acquireErr)
	require.True(t, acquired)
	<-started
	released := make(chan struct{})
	go func() {
		release()
		close(released)
	}()
	synctest.Wait()
	close(gate)
	<-released
	_, _, releases, _ := leases.snapshot()
	return lateRetentionOutcome{releases: releases, logs: logs.String(), calls: leases.leaseCalls()}
}

// TestRetentionHeartbeatReportsRefusalAfterStop pins current behaviour: a
// refusal means another owner holds the lease, so even after stop the pass
// logs the lost-lease WARN and skips its release (#12560).
func TestRetentionHeartbeatReportsRefusalAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		got := runLateRetentionRenewalAfterStop(t, false, nil)
		require.Contains(t, got.logs, "generation retention partition lease lost during renewal")
		require.Zero(t, got.releases, "a lease another owner holds must not be released")
		assertLeaseCallsBoundedAndScoped(t, got.calls)
	})
}

// TestRetentionHeartbeatDropsRenewalErrorAfterStop pins current behaviour:
// a renewal error after stop proves nothing, so it is dropped and the pass
// runs its ordinary owner-scoped release.
func TestRetentionHeartbeatDropsRenewalErrorAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		got := runLateRetentionRenewalAfterStop(t, false, errLateRetentionRenewal)
		require.NotContains(t, got.logs, "generation retention partition lease renewal failed")
		require.NotContains(t, got.logs, "level=WARN", "a renewal that failed after stop must not warn")
		require.Equal(t, 1, got.releases)
		assertLeaseCallsBoundedAndScoped(t, got.calls)
	})
}
