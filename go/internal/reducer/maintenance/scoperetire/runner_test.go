// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scoperetire

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeScopeRetireStore struct {
	pending        []*PendingRetirement
	graphRecorded  []string
	purged         []string
	retries        []string
	purgeErr       error
	recordGraphErr error
}

func (f *fakeScopeRetireStore) ClaimNextPending(_ context.Context, _ string, _ time.Duration) (*PendingRetirement, error) {
	if len(f.pending) == 0 {
		return nil, nil
	}
	rec := f.pending[0]
	f.pending = f.pending[1:]
	return rec, nil
}

func (f *fakeScopeRetireStore) RecordGraphRetracted(_ context.Context, id, _ string, _, _ int64, _ string) error {
	f.graphRecorded = append(f.graphRecorded, id)
	return f.recordGraphErr
}

func (f *fakeScopeRetireStore) PurgeStandaloneScope(_ context.Context, id, _ string) (PurgeResult, error) {
	f.purged = append(f.purged, id)
	if f.purgeErr != nil {
		return PurgeResult{}, f.purgeErr
	}
	return PurgeResult{
		RowsDeleted: map[string]int64{"ingestion_scopes": 1},
	}, nil
}

func (f *fakeScopeRetireStore) ScheduleRetry(_ context.Context, id, _, class string, _ time.Duration) error {
	f.retries = append(f.retries, id+":"+class)
	return nil
}

type fakeGraphRetractor struct {
	scopes []string
	res    GraphResult
	err    error
}

func (f *fakeGraphRetractor) RetractScope(_ context.Context, scopeID string, _ int) (GraphResult, error) {
	f.scopes = append(f.scopes, scopeID)
	return f.res, f.err
}

type fakeGate struct {
	pausedReason string
	acquired     int
	released     int
}

func (g *fakeGate) Acquire(_ context.Context, _ string) (func(), string, error) {
	g.acquired++
	if g.pausedReason != "" {
		return nil, g.pausedReason, nil
	}
	return func() { g.released++ }, "", nil
}

func TestRunnerRunOnceHappyPath(t *testing.T) {
	t.Parallel()

	store := &fakeScopeRetireStore{
		pending: []*PendingRetirement{{
			RetirementID:  "sr_1",
			ScopeID:       "oci-registry://ghcr.io/org/app",
			ScopeIDHash:   "h1",
			CollectorKind: "oci_registry",
		}},
	}
	graph := &fakeGraphRetractor{
		res: GraphResult{
			NodesDeleted:         2,
			RelationshipsDeleted: 4,
			NodesDemoted:         1,
			StepCursor:           "complete",
		},
	}
	runner := &Runner{
		Store:          store,
		GraphRetractor: graph,
		Config:         Config{LeaseOwner: "reducer-1"},
	}
	res, err := runner.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if !res.Claimed || res.GraphNodesDeleted != 2 || res.GraphRelationshipsDeleted != 4 || res.RowsDeleted["ingestion_scopes"] != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(graph.scopes) != 1 || len(store.graphRecorded) != 1 || len(store.purged) != 1 || len(store.retries) != 0 {
		t.Fatalf("unexpected calls: graph=%v recorded=%v purged=%v retries=%v", graph.scopes, store.graphRecorded, store.purged, store.retries)
	}
}

func TestRunnerSchedulesRetryOnGraphOrPurgeFailure(t *testing.T) {
	t.Parallel()

	t.Run("graph failure skips postgres purge", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeRetireStore{
			pending: []*PendingRetirement{{RetirementID: "sr_g", ScopeID: "s_g"}},
		}
		graph := &fakeGraphRetractor{err: errors.New("neo4j unavailable")}
		runner := &Runner{Store: store, GraphRetractor: graph, Config: Config{LeaseOwner: "reducer-1"}}
		if _, err := runner.RunOnce(context.Background()); err == nil {
			t.Fatal("RunOnce() = nil, want error")
		}
		if len(store.purged) != 0 {
			t.Fatalf("postgres purge ran after graph failure: %v", store.purged)
		}
		if len(store.retries) != 1 || store.retries[0] != "sr_g:graph_retract_failed" {
			t.Fatalf("retries = %v, want [sr_g:graph_retract_failed]", store.retries)
		}
	})

	t.Run("postgres purge failure schedules retry", func(t *testing.T) {
		t.Parallel()
		store := &fakeScopeRetireStore{
			pending:  []*PendingRetirement{{RetirementID: "sr_p", ScopeID: "s_p"}},
			purgeErr: errors.New("deadlock"),
		}
		graph := &fakeGraphRetractor{}
		runner := &Runner{Store: store, GraphRetractor: graph, Config: Config{LeaseOwner: "reducer-1"}}
		if _, err := runner.RunOnce(context.Background()); err == nil {
			t.Fatal("RunOnce() = nil, want error")
		}
		if len(store.retries) != 1 || store.retries[0] != "sr_p:postgres_purge_failed" {
			t.Fatalf("retries = %v, want [sr_p:postgres_purge_failed]", store.retries)
		}
	})
}

func TestRunnerRespectsMaintenanceGateAndCleanCancel(t *testing.T) {
	t.Parallel()

	store := &fakeScopeRetireStore{
		pending: []*PendingRetirement{{RetirementID: "sr_1", ScopeID: "s_1"}},
	}
	gate := &fakeGate{pausedReason: "backpressure"}
	ctx, cancel := context.WithCancel(context.Background())
	runner := &Runner{
		Store:          store,
		GraphRetractor: &fakeGraphRetractor{},
		Gate:           gate,
		Config:         Config{LeaseOwner: "reducer-1"},
		Wait: func(_ context.Context, _ time.Duration) error {
			cancel()
			return context.Canceled
		},
	}
	if err := runner.Run(ctx); err != nil {
		t.Fatalf("Run() = %v, want nil on cancel", err)
	}
	if gate.acquired != 1 || len(store.purged) != 0 {
		t.Fatalf("paused gate should skip claim: acquired=%d purged=%v", gate.acquired, store.purged)
	}
}

func TestRunnerRejectsNilGraphRetractor(t *testing.T) {
	t.Parallel()

	store := &fakeScopeRetireStore{
		pending: []*PendingRetirement{{RetirementID: "sr_nil_graph", ScopeID: "oci-registry://ghcr.io/org/app"}},
	}
	runner := &Runner{
		Store:          store,
		GraphRetractor: nil,
		Config:         Config{LeaseOwner: "reducer-1"},
	}
	if _, err := runner.RunOnce(context.Background()); !errors.Is(err, ErrGraphRetractorRequired) {
		t.Fatalf("RunOnce with nil GraphRetractor err = %v, want ErrGraphRetractorRequired", err)
	}
	if len(store.purged) != 0 {
		t.Fatalf("PurgeStandaloneScope ran with nil GraphRetractor: %v", store.purged)
	}
	if err := runner.Run(context.Background()); !errors.Is(err, ErrGraphRetractorRequired) {
		t.Fatalf("Run with nil GraphRetractor err = %v, want ErrGraphRetractorRequired", err)
	}
	if len(store.purged) != 0 {
		t.Fatalf("Run called PurgeStandaloneScope with nil GraphRetractor: %v", store.purged)
	}
}
