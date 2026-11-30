// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakePartitionLeaseManager struct {
	mu           sync.Mutex
	owner        string
	claimCalls   int
	releaseCalls int
	claimErr     error
	releaseErr   error
	lastDomain   string
	lastPartID   int
	lastPartCnt  int
	lastTTL      time.Duration
	releaseCtxOK bool
}

func (m *fakePartitionLeaseManager) ClaimPartitionLease(
	_ context.Context,
	domain string,
	partitionID, partitionCount int,
	leaseOwner string,
	leaseTTL time.Duration,
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claimCalls++
	m.lastDomain = domain
	m.lastPartID = partitionID
	m.lastPartCnt = partitionCount
	m.lastTTL = leaseTTL
	if m.claimErr != nil {
		return false, m.claimErr
	}
	if m.owner != "" && m.owner != leaseOwner {
		return false, nil
	}
	m.owner = leaseOwner
	return true, nil
}

func (m *fakePartitionLeaseManager) ReleasePartitionLease(
	ctx context.Context,
	_ string,
	_, _ int,
	leaseOwner string,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseCalls++
	m.releaseCtxOK = ctx.Err() == nil
	if m.releaseErr != nil {
		return m.releaseErr
	}
	if m.owner == leaseOwner {
		m.owner = ""
	}
	return nil
}

func (m *fakePartitionLeaseManager) currentOwner() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.owner
}

func TestGenerationRetentionRunnerRequiresLeaseOwnerWhenLeaseManagerWired(t *testing.T) {
	t.Parallel()

	runner := &Runner{
		Pruner:       &fakeGenerationRetentionPruner{},
		LeaseManager: &fakePartitionLeaseManager{},
	}
	_, err := runner.RunOnce(context.Background())
	require.ErrorContains(t, err, "generation retention lease owner is required")
}

func TestGenerationRetentionRunnerLeaseContentionAndRelease(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	entered := make(chan struct{})
	proceed := make(chan struct{})
	var concurrent atomic.Int32
	var maxConcurrent atomic.Int32

	prunerA := &blockingPruner{
		fn: func(ctx context.Context, _ Policy) (Result, error) {
			cur := concurrent.Add(1)
			for {
				prev := maxConcurrent.Load()
				if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer concurrent.Add(-1)
			close(entered)
			<-proceed
			return Result{GenerationsPruned: 1, RowsPruned: map[string]int64{"scope_generations": 1}}, nil
		},
	}
	prunerB := &fakeGenerationRetentionPruner{
		results: []Result{{GenerationsPruned: 1, RowsPruned: map[string]int64{"scope_generations": 1}}},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	runnerA := &Runner{
		Pruner:       prunerA,
		LeaseManager: leaseMgr,
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   "pod-general",
			LeaseTTL:     5 * time.Minute,
		},
		Logger: logger,
	}
	runnerB := &Runner{
		Pruner:       prunerB,
		LeaseManager: leaseMgr,
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   "pod-vulnerability",
			LeaseTTL:     5 * time.Minute,
		},
		Logger: logger,
	}

	type runOut struct {
		res Result
		err error
	}
	doneA := make(chan runOut, 1)
	go func() {
		res, err := runnerA.RunOnce(context.Background())
		doneA <- runOut{res: res, err: err}
	}()

	<-entered

	// While runnerA holds the lease, runnerB must skip cleanly without pruning.
	resB, errB := runnerB.RunOnce(context.Background())
	require.NoError(t, errB)
	require.False(t, resB.LeaseAcquired)
	require.Equal(t, 0, prunerB.callCount())
	require.Contains(t, logBuf.String(), "generation retention partition lease held by another owner")

	close(proceed)
	outA := <-doneA
	require.NoError(t, outA.err)
	require.True(t, outA.res.LeaseAcquired)
	require.Equal(t, int32(1), maxConcurrent.Load())
	require.Empty(t, leaseMgr.currentOwner())
	require.Equal(t, generationRetentionLeaseDomain, leaseMgr.lastDomain)
	require.Equal(t, 0, leaseMgr.lastPartID)
	require.Equal(t, 1, leaseMgr.lastPartCnt)
	require.Equal(t, 5*time.Minute, leaseMgr.lastTTL)

	// After runnerA releases, runnerB claims and executes cleanly.
	resB2, errB2 := runnerB.RunOnce(context.Background())
	require.NoError(t, errB2)
	require.True(t, resB2.LeaseAcquired)
	require.Equal(t, 1, prunerB.callCount())
	require.Empty(t, leaseMgr.currentOwner())
}

func TestGenerationRetentionRunnerReleasesLeaseOnCanceledContext(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	ctx, cancel := context.WithCancel(context.Background())
	pruner := &blockingPruner{
		fn: func(runCtx context.Context, _ Policy) (Result, error) {
			cancel()
			return Result{}, runCtx.Err()
		},
	}
	runner := &Runner{
		Pruner:       pruner,
		LeaseManager: leaseMgr,
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   "pod-cancel",
		},
	}

	_, err := runner.RunOnce(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, leaseMgr.currentOwner())
	require.True(t, leaseMgr.releaseCtxOK, "lease release must use context.WithoutCancel so canceled pass still releases")
}

func TestGenerationRetentionRunnerRunSleepsOnLeaseContention(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{owner: "other-pod"}
	pruner := &fakeGenerationRetentionPruner{}
	var waits []time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runner := &Runner{
		Pruner:       pruner,
		LeaseManager: leaseMgr,
		Config: Config{
			PollInterval:  30 * time.Minute,
			BatchCooldown: 5 * time.Second,
			LeaseOwner:    "this-pod",
		},
		Wait: func(_ context.Context, d time.Duration) error {
			waits = append(waits, d)
			cancel()
			return context.Canceled
		},
	}

	require.NoError(t, runner.Run(ctx))
	require.Equal(t, 0, pruner.callCount())
	require.Equal(t, []time.Duration{30 * time.Minute}, waits)
}

func TestGenerationRetentionRunnerBatchCooldownYieldsAndHonorsCancel(t *testing.T) {
	t.Parallel()

	t.Run("waits BatchCooldown between pruned batches", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pruner := &fakeGenerationRetentionPruner{
			results: []Result{
				{GenerationsPruned: 3, RowsPruned: map[string]int64{"scope_generations": 3}},
				{GenerationsPruned: 2, RowsPruned: map[string]int64{"scope_generations": 2}},
				{GenerationsPruned: 0, RowsPruned: map[string]int64{}},
			},
		}
		var waits []time.Duration
		runner := &Runner{
			Pruner: pruner,
			Config: Config{
				PollInterval:  time.Hour,
				BatchCooldown: 5 * time.Second,
			},
			Wait: func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				if d == time.Hour {
					cancel()
					return context.Canceled
				}
				return nil
			},
		}

		require.NoError(t, runner.Run(ctx))
		require.Equal(t, 3, pruner.callCount())
		require.Equal(t, []time.Duration{5 * time.Second, 5 * time.Second, time.Hour}, waits)
	})

	t.Run("stops cleanly when ctx cancels during BatchCooldown", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		pruner := &fakeGenerationRetentionPruner{
			results: []Result{
				{GenerationsPruned: 4, RowsPruned: map[string]int64{"scope_generations": 4}},
				{GenerationsPruned: 4, RowsPruned: map[string]int64{"scope_generations": 4}},
			},
		}
		var waits []time.Duration
		runner := &Runner{
			Pruner: pruner,
			Config: Config{
				PollInterval:  time.Hour,
				BatchCooldown: 5 * time.Second,
			},
			Wait: func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				cancel()
				return context.Canceled
			},
		}

		require.NoError(t, runner.Run(ctx))
		require.Equal(t, 1, pruner.callCount())
		require.Equal(t, []time.Duration{5 * time.Second}, waits)
	})

	t.Run("propagates non-cancel wait error during BatchCooldown", func(t *testing.T) {
		t.Parallel()
		pruner := &fakeGenerationRetentionPruner{
			results: []Result{
				{GenerationsPruned: 1, RowsPruned: map[string]int64{"scope_generations": 1}},
			},
		}
		boom := errors.New("wait failed")
		runner := &Runner{
			Pruner: pruner,
			Config: Config{
				PollInterval:  time.Hour,
				BatchCooldown: 5 * time.Second,
			},
			Wait: func(context.Context, time.Duration) error {
				return boom
			},
		}

		err := runner.Run(context.Background())
		require.ErrorIs(t, err, boom)
	})
}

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

func TestGenerationRetentionRunnerLeaseLostCancelsInFlightPass(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	var orphanCalls atomic.Int32
	var supersededCalls atomic.Int32
	var relationshipCalls atomic.Int32

	prunerCtxErr := make(chan error, 1)
	pruner := &blockingPruner{
		fn: func(runCtx context.Context, _ Policy) (Result, error) {
			// Simulate another worker taking ownership before the TTL/2 renewal fires.
			leaseMgr.mu.Lock()
			leaseMgr.owner = "other-pod"
			leaseMgr.mu.Unlock()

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
			LeaseOwner:   "pod-loses-lease",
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
	require.False(t, res.LeaseAcquired)
	require.ErrorIs(t, <-prunerCtxErr, context.Canceled, "in-flight prune context must cancel promptly when lease renewal returns false")
	require.Zero(t, orphanCalls.Load(), "orphan sweep must not run after lease loss")
	require.Zero(t, supersededCalls.Load(), "superseded sweep must not run after lease loss")
	require.Zero(t, relationshipCalls.Load(), "relationship sweep must not run after lease loss")
	require.Equal(t, "other-pod", leaseMgr.currentOwner(), "lost-lease runner must not clear the new owner's lease")
	require.Contains(t, logBuf.String(), "level=WARN")
	require.Contains(t, logBuf.String(), "generation retention partition lease lost during renewal")
	require.NotContains(t, logBuf.String(), "generation retention cycle completed")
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

type blockingPruner struct {
	fn func(context.Context, Policy) (Result, error)
}

func (p *blockingPruner) PruneSupersededGenerations(ctx context.Context, policy Policy) (Result, error) {
	return p.fn(ctx, policy)
}
