// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGenerationRetentionRunnerRenewsLeaseDuringLongPass(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	pruner := &blockingPruner{
		fn: func(_ context.Context, _ Policy) (Result, error) {
			time.Sleep(60 * time.Millisecond)
			return Result{GenerationsPruned: 1, RowsPruned: map[string]int64{"scope_generations": 1}}, nil
		},
	}
	runner := &Runner{
		Pruner:       pruner,
		LeaseManager: leaseMgr,
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   "pod-long-pass",
			LeaseTTL:     30 * time.Millisecond,
		},
	}

	res, err := runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, res.LeaseAcquired)
	require.Empty(t, leaseMgr.currentOwner())
	leaseMgr.mu.Lock()
	claims := leaseMgr.claimCalls
	releases := leaseMgr.releaseCalls
	leaseMgr.mu.Unlock()
	require.GreaterOrEqual(t, claims, 2, "heartbeat should renew the lease at least once during a pass longer than TTL/2")
	require.Equal(t, 1, releases)
}

func assertLeaseAbortDuringPrune(
	t *testing.T,
	leaseMgr *fakePartitionLeaseManager,
	leaseOwner string,
	mutateAfterClaim func(),
	expectedWarn string,
	wantReleases int,
) {
	t.Helper()

	var orphanCalls, supersededCalls, relationshipCalls atomic.Int32
	prunerCtxErr := make(chan error, 1)
	pruner := &blockingPruner{
		fn: func(runCtx context.Context, _ Policy) (Result, error) {
			mutateAfterClaim()
			select {
			case <-runCtx.Done():
				prunerCtxErr <- runCtx.Err()
				return Result{}, runCtx.Err()
			case <-time.After(2 * time.Second):
				prunerCtxErr <- nil
				return Result{GenerationsPruned: 1}, nil
			}
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	runner := &Runner{
		Pruner:              pruner,
		LeaseManager:        leaseMgr,
		OrphanSweeper:       &countingOrphanSweeper{calls: &orphanCalls},
		SupersededSweeper:   &countingSupersededSweeper{calls: &supersededCalls},
		RelationshipSweeper: &countingRelationshipSweeper{calls: &relationshipCalls},
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   leaseOwner,
			LeaseTTL:     40 * time.Millisecond,
			Policy: Policy{
				SearchIndexSupersededSweepEnabled: true,
				RelationshipRetentionSweepEnabled: true,
			},
		},
		Logger: logger,
	}

	res, err := runner.RunOnce(context.Background())
	require.Error(t, err)
	require.ErrorIs(t, err, errGenerationRetentionLeaseLost)
	require.False(t, res.LeaseAcquired)
	require.ErrorIs(t, <-prunerCtxErr, context.Canceled, "in-flight prune context must cancel promptly on lease renewal failure or loss")
	require.Zero(t, orphanCalls.Load(), "orphan sweep must not run after lease loss")
	require.Zero(t, supersededCalls.Load(), "superseded sweep must not run after lease loss")
	require.Zero(t, relationshipCalls.Load(), "relationship sweep must not run after lease loss")
	// A renewal refused by another owner leaves nothing to release; an
	// errored renewal may have committed, so the pass releases it (#12560).
	require.Equal(t, wantReleases, leaseMgr.releaseCount(), "releases after lease abort")
	require.Contains(t, logBuf.String(), "level=WARN")
	require.Contains(t, logBuf.String(), expectedWarn)
	require.NotContains(t, logBuf.String(), "generation retention cycle completed")
}

func TestGenerationRetentionRunnerLeaseLostCancelsInFlightPass(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	assertLeaseAbortDuringPrune(t, leaseMgr, "pod-loses-lease", func() {
		leaseMgr.mu.Lock()
		leaseMgr.owner = "other-pod"
		leaseMgr.mu.Unlock()
	}, "generation retention partition lease lost during renewal", 0)
	require.Equal(t, "other-pod", leaseMgr.currentOwner(), "lost-lease runner must not clear the new owner's lease")
}

func TestGenerationRetentionRunnerRenewalErrorCancelsInFlightPass(t *testing.T) {
	t.Parallel()

	t.Run("non_cancel_error", func(t *testing.T) {
		t.Parallel()
		leaseMgr := &fakePartitionLeaseManager{}
		assertLeaseAbortDuringPrune(t, leaseMgr, "pod-renew-err", func() {
			leaseMgr.mu.Lock()
			leaseMgr.claimErr = errors.New("postgres renewal connection reset")
			leaseMgr.mu.Unlock()
		}, "generation retention partition lease renewal failed", 1)
	})

	t.Run("hung_rpc_child_timeout", func(t *testing.T) {
		t.Parallel()
		leaseMgr := &fakePartitionLeaseManager{}
		assertLeaseAbortDuringPrune(t, leaseMgr, "pod-renew-hang", func() {
			leaseMgr.mu.Lock()
			leaseMgr.claimHook = func(ctx context.Context, _ string) (bool, error) {
				<-ctx.Done()
				return false, ctx.Err()
			}
			leaseMgr.mu.Unlock()
		}, "generation retention partition lease renewal failed", 1)
	})
}

// TestRetentionRenewalErrorPreservesUnderlyingCause pins that a failed
// renewal wraps the underlying error alongside
// errGenerationRetentionLeaseRenewalFailed so passCtx's cancel cause and
// the release-failure WARN's claim_error carry the real renewal error
// while errors.Is still matches both sentinels (#12560).
func TestRetentionRenewalErrorPreservesUnderlyingCause(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		renewErr := errors.New("postgres renewal connection reset")
		releaseErr := errors.New("postgres release connection reset")
		leases := &leaseContextManager{
			claimFn: func(_ context.Context, call int) (bool, error) {
				if call == 1 {
					return true, nil
				}
				return false, renewErr
			},
			releaseErr: releaseErr,
		}
		var logs bytes.Buffer
		runner := &Runner{
			LeaseManager: leases,
			Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
			Config:       Config{LeaseOwner: "o-1", LeaseTTL: time.Minute},
		}
		passCtx, acquired, release, err := runner.acquirePartitionLease(context.Background())
		require.NoError(t, err)
		require.True(t, acquired)
		<-passCtx.Done()
		cause := context.Cause(passCtx)
		require.ErrorIs(t, cause, errGenerationRetentionLeaseLost)
		require.ErrorIs(t, cause, errGenerationRetentionLeaseRenewalFailed)
		require.ErrorIs(t, cause, renewErr)
		release()

		var releaseEntry map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			var entry map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &entry))
			if entry["msg"] == "generation retention partition lease release failed; the lease may stay held until its TTL" {
				releaseEntry = entry
				break
			}
		}
		require.NotNil(t, releaseEntry, "expected release failure WARN in logs: %s", logs.String())
		require.Equal(t, "claim_error", releaseEntry["release_trigger"])
		claimErrStr, _ := releaseEntry["claim_error"].(string)
		require.Contains(t, claimErrStr, renewErr.Error())
		assertLeaseCallsBoundedAndScoped(t, leases.leaseCalls())
	})
}

type countingOrphanSweeper struct {
	calls *atomic.Int32
}

func (s *countingOrphanSweeper) SweepSearchIndexOrphans(context.Context, time.Duration, int64) (OrphanSweepResult, error) {
	s.calls.Add(1)
	return OrphanSweepResult{}, nil
}

type countingSupersededSweeper struct {
	calls *atomic.Int32
}

func (s *countingSupersededSweeper) SweepSearchIndexSuperseded(context.Context, time.Duration, int64) (SupersededSweepResult, error) {
	s.calls.Add(1)
	return SupersededSweepResult{}, nil
}

type countingRelationshipSweeper struct {
	calls *atomic.Int32
}

func (s *countingRelationshipSweeper) SweepRelationships(context.Context, RelationshipSweepRequest) (RelationshipSweepResult, error) {
	s.calls.Add(1)
	return RelationshipSweepResult{}, nil
}
