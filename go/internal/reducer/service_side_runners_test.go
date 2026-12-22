// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/scoperetire"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	statussummary "github.com/eshu-hq/eshu/go/internal/reducer/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	snapshots "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
)

// countingBeginner counts pass transactions and fails each one, so the
// writer loop runs without a database.
type countingBeginner struct {
	mu    sync.Mutex
	begun int
}

func (b *countingBeginner) Begin(context.Context) (db.Transaction, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.begun++
	return nil, errors.New("no database in this test")
}

func (b *countingBeginner) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.begun
}

// TestServiceStartsStatusSummaryWriter proves Service.startSideRunners runs
// the status summary writer loop beside the other side runners, and that the
// loop stops cleanly on cancel even when every pass fails.
func TestServiceStartsStatusSummaryWriter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	beginner := &countingBeginner{}
	writer := &statussummary.Runner{
		DB: beginner,
		Statement: statussummary.Statement{
			ModelKey:     "active_work_summary",
			SourceSHA256: "digest",
			Compute: func(context.Context, db.Queryer, time.Time) ([]snapshots.Entry, error) {
				return nil, nil
			},
		},
		Wait: func(ctx context.Context, _ time.Duration) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	service := Service{StatusSummaryWriter: writer}
	var wg sync.WaitGroup
	var gotErr error
	service.startSideRunners(ctx, &wg, func(err error) { gotErr = err })

	require.Eventually(t, func() bool { return beginner.count() == 1 }, time.Second, 10*time.Millisecond)
	cancel()
	wg.Wait()
	require.NoError(t, gotErr)
}

// TestServiceWithoutStatusSummaryWriterStartsNothing proves the default (no
// writer, with retired infra inventory and cloud-resource stamp backfills
// removed and reconcile/origin intact) starts no side runner goroutines.
func TestServiceWithoutStatusSummaryWriterStartsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	svc := Service{}
	require.Nil(t, svc.InfraInventoryReconcileRunner)
	require.Nil(t, svc.CloudResourceOriginBackfillRunner)
	svc.startSideRunners(ctx, &wg, func(error) {})
	waited := make(chan struct{})
	go func() { wg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("an empty Service started a side runner")
	}
}

type countingScopeRetireStore struct {
	mu      sync.Mutex
	claimed int
}

func (s *countingScopeRetireStore) ClaimNextPending(context.Context, string, time.Duration) (*scoperetire.PendingRetirement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimed++
	return nil, nil
}

func (s *countingScopeRetireStore) RecordGraphRetracted(context.Context, string, string, int64, int64, string) error {
	return nil
}

func (s *countingScopeRetireStore) PurgeStandaloneScope(context.Context, string, string) (scoperetire.PurgeResult, error) {
	return scoperetire.PurgeResult{}, nil
}

func (s *countingScopeRetireStore) ScheduleRetry(context.Context, string, string, string, time.Duration) error {
	return nil
}

func (s *countingScopeRetireStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimed
}

type noopScopeRetireGraph struct{}

func (noopScopeRetireGraph) RetractScope(context.Context, string, int) (scoperetire.GraphResult, error) {
	return scoperetire.GraphResult{}, nil
}

// TestServiceStartsScopeRetirementRunner proves Service.startSideRunners runs
// ScopeRetirementRunner when configured and stops cleanly on cancel.
func TestServiceStartsScopeRetirementRunner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := &countingScopeRetireStore{}
	runner := &scoperetire.Runner{
		Store:          store,
		GraphRetractor: noopScopeRetireGraph{},
		Config:         scoperetire.Config{LeaseOwner: "test-reducer"},
		Wait: func(ctx context.Context, _ time.Duration) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	service := Service{ScopeRetirementRunner: runner}
	var wg sync.WaitGroup
	var gotErr error
	service.startSideRunners(ctx, &wg, func(err error) { gotErr = err })

	require.Eventually(t, func() bool { return store.count() == 1 }, time.Second, 10*time.Millisecond)
	cancel()
	wg.Wait()
	require.NoError(t, gotErr)
}

type countingRepoRetireStore struct {
	mu      sync.Mutex
	claimed int
}

func (s *countingRepoRetireStore) ClaimNext(context.Context, string, time.Duration) (*pgretirement.ClaimedRetirement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claimed++
	return nil, nil
}

func (s *countingRepoRetireStore) Heartbeat(context.Context, string, string, int64, time.Duration) (time.Time, error) {
	return time.Time{}, nil
}

func (s *countingRepoRetireStore) CompareAndSetPlanHash(context.Context, string, string, int64, string, string) error {
	return nil
}

func (s *countingRepoRetireStore) Park(context.Context, string, string, int64, string, time.Time) error {
	return nil
}

func (s *countingRepoRetireStore) Fail(context.Context, string, string, int64, string, []byte) error {
	return nil
}

func (s *countingRepoRetireStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimed
}

// TestServiceStartsRepositoryRetirementRunner proves Service.startSideRunners
// runs RepositoryRetirementRunner when configured and stops cleanly on cancel.
func TestServiceStartsRepositoryRetirementRunner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	store := &countingRepoRetireStore{}
	runner := &retirementrunner.Runner{
		Store:  store,
		Config: retirementrunner.Config{LeaseOwner: "test-reducer"},
		Wait: func(ctx context.Context, _ time.Duration) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	service := Service{RepositoryRetirementRunner: runner}
	var wg sync.WaitGroup
	var gotErr error
	service.startSideRunners(ctx, &wg, func(err error) { gotErr = err })

	require.Eventually(t, func() bool { return store.count() == 1 }, time.Second, 10*time.Millisecond)
	cancel()
	wg.Wait()
	require.NoError(t, gotErr)
}
