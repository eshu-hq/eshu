// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
)

type shardedMaintainerFakeLease struct {
	mu       sync.Mutex
	claimed  map[int]int
	released map[int]int
	counts   map[int]int
}

func (f *shardedMaintainerFakeLease) ClaimPartitionLease(_ context.Context, _ string, partitionID, partitionCount int, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimed == nil {
		f.claimed = map[int]int{}
		f.released = map[int]int{}
		f.counts = map[int]int{}
	}
	f.claimed[partitionID]++
	f.counts[partitionID] = partitionCount
	return true, nil
}

func (f *shardedMaintainerFakeLease) ReleasePartitionLease(_ context.Context, _ string, partitionID, _ int, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released[partitionID]++
	return nil
}

type shardedMaintainerFakeRebuilder struct {
	mu           sync.Mutex
	seen         map[int]int
	boundedOnce  map[int]bool
	doneShards   atomic.Int32
	allDone      chan struct{}
	targetShards int32
}

func (f *shardedMaintainerFakeRebuilder) ResweepWinners(context.Context) (winners.SupplyChainImpactWinnersResweep, error) {
	return winners.SupplyChainImpactWinnersResweep{}, nil
}

func (f *shardedMaintainerFakeRebuilder) ResweepWinnersKeyed(context.Context) (winners.SupplyChainImpactWinnersResweep, error) {
	return winners.SupplyChainImpactWinnersResweep{}, nil
}

func (f *shardedMaintainerFakeRebuilder) ResweepWinnersKeyedShard(_ context.Context, shardID, shardCount int) (winners.SupplyChainImpactWinnersResweep, error) {
	f.mu.Lock()
	if f.seen == nil {
		f.seen = map[int]int{}
		f.boundedOnce = map[int]bool{}
	}
	f.seen[shardID]++
	bounded := false
	if !f.boundedOnce[shardID] {
		f.boundedOnce[shardID] = true
		bounded = true
	}
	calls := f.seen[shardID]
	f.mu.Unlock()
	if calls == 2 {
		if f.doneShards.Add(1) == f.targetShards {
			close(f.allDone)
		}
	}
	return winners.SupplyChainImpactWinnersResweep{
		Path:       "keyed",
		ShardID:    shardID,
		ShardCount: shardCount,
		Bounded:    bounded,
		Watermark:  time.Now().UTC(),
	}, nil
}

type shardedMaintainerFakeContract struct{}

func (shardedMaintainerFakeContract) WinnersContract(context.Context) (winners.SupplyChainImpactWinnersContract, error) {
	return winners.SupplyChainImpactWinnersContract{Present: true, HasVersion: true, StoredVersion: 9, BinaryVersion: 9}, nil
}

func (shardedMaintainerFakeContract) ResweepWinnersUnlessCurrent(context.Context) (winners.SupplyChainImpactWinnersResweep, error) {
	return winners.SupplyChainImpactWinnersResweep{Skipped: true, ContractCurrent: true}, nil
}

func (shardedMaintainerFakeContract) ResweepWinnersUnlessNewer(context.Context) (winners.SupplyChainImpactWinnersResweep, error) {
	return winners.SupplyChainImpactWinnersResweep{Skipped: true}, nil
}

func TestSupplyChainImpactWinnersShardedMaintainerRunsAllShardsWithPartitionLeases(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lease := &shardedMaintainerFakeLease{}
	rebuilder := &shardedMaintainerFakeRebuilder{
		allDone:      make(chan struct{}),
		targetShards: 16,
	}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder:      rebuilder,
		KeyedRebuilder: rebuilder,
		Contract:       shardedMaintainerFakeContract{},
		LeaseManager:   lease,
		ShardCount:     16,
		Interval:       50 * time.Millisecond,
		Sleep: func(ctx context.Context, d time.Duration) error {
			if d == 0 {
				return ctx.Err()
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}

	errCh := make(chan error, 1)
	go func() { errCh <- m.Run(ctx) }()

	select {
	case <-rebuilder.allDone:
		cancel()
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for all 16 shards to complete bounded + idle ticks")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	lease.mu.Lock()
	defer lease.mu.Unlock()
	rebuilder.mu.Lock()
	defer rebuilder.mu.Unlock()
	for shard := 0; shard < 16; shard++ {
		if rebuilder.seen[shard] < 2 {
			t.Errorf("shard %d ran %d times, want >= 2 (bounded immediate re-tick)", shard, rebuilder.seen[shard])
		}
		if lease.counts[shard] != 16 {
			t.Errorf("shard %d partitionCount = %d, want 16", shard, lease.counts[shard])
		}
		if lease.claimed[shard] != lease.released[shard] {
			t.Errorf("shard %d claimed=%d released=%d; lease leaked", shard, lease.claimed[shard], lease.released[shard])
		}
	}
}
