// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/phase/repair"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func TestGraphProjectionPhaseRepairerRunOnceRepublishesMissingReadiness(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 17, 16, 0, 0, 0, time.UTC)
	queue := &fakeGraphProjectionPhaseRepairQueue{
		due: []readiness.PhaseRepair{
			newGraphProjectionPhaseRepairForTest(now),
		},
	}
	publisher := &recordingGraphProjectionPhasePublisher{}
	repairer := repair.Repairer{
		Queue: queue,
		AcceptedGen: func(key model.AcceptanceKey) (string, bool) {
			if key.ScopeID == "scope-a" && key.AcceptanceUnitID == "repo-a" && key.SourceRunID == "run-1" {
				return "gen-1", true
			}
			return "", false
		},
		StateLookup: graphProjectionPhaseLookupFixed(false, false, nil),
		Publisher:   publisher,
		Config:      repair.Config{BatchLimit: 10, RetryDelay: time.Minute},
	}

	repaired, err := repairer.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if got, want := repaired, 1; got != want {
		t.Fatalf("repaired = %d, want %d", got, want)
	}
	if len(publisher.calls) != 1 {
		t.Fatalf("len(publisher.calls) = %d, want 1", len(publisher.calls))
	}
	if len(queue.deleted) != 1 {
		t.Fatalf("len(queue.deleted) = %d, want 1", len(queue.deleted))
	}
	if len(queue.failed) != 0 {
		t.Fatalf("len(queue.failed) = %d, want 0", len(queue.failed))
	}
}

func TestGraphProjectionPhaseRepairerRunOnceRepublishesWorkloadReadinessWithoutAcceptanceRow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 18, 12, 0, 0, 0, time.UTC)
	row := readiness.PhaseRepair{
		Key:           readiness.WorkloadMaterializationRepoReadinessKey("scope-a", "repository:r_1", "gen-1"),
		Phase:         readiness.PhaseWorkloadMaterialization,
		CommittedAt:   now.Add(-time.Minute),
		EnqueuedAt:    now.Add(-30 * time.Second),
		NextAttemptAt: now,
	}
	queue := &fakeGraphProjectionPhaseRepairQueue{due: []readiness.PhaseRepair{row}}
	publisher := &recordingGraphProjectionPhasePublisher{}
	repairer := repair.Repairer{
		Queue: queue,
		AcceptedGen: func(model.AcceptanceKey) (string, bool) {
			return "", false
		},
		StateLookup: graphProjectionPhaseLookupFixed(false, false, nil),
		Publisher:   publisher,
		Config:      repair.Config{BatchLimit: 10, RetryDelay: time.Minute},
	}

	repaired, err := repairer.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if got, want := repaired, 1; got != want {
		t.Fatalf("repaired = %d, want %d", got, want)
	}
	if got, want := len(publisher.calls), 1; got != want {
		t.Fatalf("publisher calls = %d, want %d", got, want)
	}
	if got, want := publisher.calls[0][0].Key, row.Key; got != want {
		t.Fatalf("published key = %+v, want %+v", got, want)
	}
	if got, want := len(queue.deleted), 1; got != want {
		t.Fatalf("deleted repairs = %d, want %d", got, want)
	}
}

func TestGraphProjectionPhaseRepairerRunOnceSkipsStaleGeneration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 17, 16, 0, 0, 0, time.UTC)
	queue := &fakeGraphProjectionPhaseRepairQueue{
		due: []readiness.PhaseRepair{
			newGraphProjectionPhaseRepairForTest(now),
		},
	}
	publisher := &recordingGraphProjectionPhasePublisher{}
	repairer := repair.Repairer{
		Queue: queue,
		AcceptedGen: func(model.AcceptanceKey) (string, bool) {
			return "gen-new", true
		},
		StateLookup: graphProjectionPhaseLookupFixed(false, false, nil),
		Publisher:   publisher,
		Config:      repair.Config{BatchLimit: 10, RetryDelay: time.Minute},
	}

	repaired, err := repairer.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if got, want := repaired, 0; got != want {
		t.Fatalf("repaired = %d, want %d", got, want)
	}
	if len(publisher.calls) != 0 {
		t.Fatalf("len(publisher.calls) = %d, want 0", len(publisher.calls))
	}
	if len(queue.deleted) != 1 {
		t.Fatalf("len(queue.deleted) = %d, want 1", len(queue.deleted))
	}
}

func TestGraphProjectionPhaseRepairerRunOnceMarksFailedPublicationForRetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 17, 16, 0, 0, 0, time.UTC)
	queue := &fakeGraphProjectionPhaseRepairQueue{
		due: []readiness.PhaseRepair{
			newGraphProjectionPhaseRepairForTest(now),
		},
	}
	publisher := &recordingGraphProjectionPhasePublisher{
		err: errors.New("publish failed"),
	}
	repairer := repair.Repairer{
		Queue: queue,
		AcceptedGen: func(key model.AcceptanceKey) (string, bool) {
			if key.ScopeID == "scope-a" && key.AcceptanceUnitID == "repo-a" && key.SourceRunID == "run-1" {
				return "gen-1", true
			}
			return "", false
		},
		StateLookup: graphProjectionPhaseLookupFixed(false, false, nil),
		Publisher:   publisher,
		Config:      repair.Config{BatchLimit: 10, RetryDelay: 2 * time.Minute},
	}

	repaired, err := repairer.RunOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("RunOnce() error = %v, want nil after repair backoff", err)
	}
	if got, want := repaired, 0; got != want {
		t.Fatalf("repaired = %d, want %d", got, want)
	}
	if len(queue.failed) != 1 {
		t.Fatalf("len(queue.failed) = %d, want 1", len(queue.failed))
	}
	if got, want := queue.failed[0].nextAttemptAt, now.Add(2*time.Minute); !got.Equal(want) {
		t.Fatalf("nextAttemptAt = %v, want %v", got, want)
	}
	if len(queue.deleted) != 0 {
		t.Fatalf("len(queue.deleted) = %d, want 0", len(queue.deleted))
	}
}

func newGraphProjectionPhaseRepairForTest(now time.Time) readiness.PhaseRepair {
	return readiness.PhaseRepair{
		Key: readiness.PhaseKey{
			ScopeID:          "scope-a",
			AcceptanceUnitID: "repo-a",
			SourceRunID:      "run-1",
			GenerationID:     "gen-1",
			Keyspace:         readiness.KeyspaceCodeEntitiesUID,
		},
		Phase:         readiness.PhaseSemanticNodesCommitted,
		CommittedAt:   now.Add(-time.Minute),
		EnqueuedAt:    now.Add(-30 * time.Second),
		NextAttemptAt: now,
	}
}

type fakeGraphProjectionPhaseRepairQueue struct {
	due     []readiness.PhaseRepair
	deleted []readiness.PhaseRepair
	failed  []failedGraphProjectionRepair
}

type failedGraphProjectionRepair struct {
	repair        readiness.PhaseRepair
	nextAttemptAt time.Time
	lastError     string
}

func (f *fakeGraphProjectionPhaseRepairQueue) Enqueue(context.Context, []readiness.PhaseRepair) error {
	return nil
}

func (f *fakeGraphProjectionPhaseRepairQueue) ListDue(context.Context, time.Time, int) ([]readiness.PhaseRepair, error) {
	cloned := make([]readiness.PhaseRepair, len(f.due))
	copy(cloned, f.due)
	return cloned, nil
}

func (f *fakeGraphProjectionPhaseRepairQueue) Delete(_ context.Context, repairs []readiness.PhaseRepair) error {
	f.deleted = append(f.deleted, repairs...)
	return nil
}

func (f *fakeGraphProjectionPhaseRepairQueue) MarkFailed(_ context.Context, repair readiness.PhaseRepair, nextAttemptAt time.Time, lastError string) error {
	f.failed = append(f.failed, failedGraphProjectionRepair{
		repair:        repair,
		nextAttemptAt: nextAttemptAt,
		lastError:     lastError,
	})
	return nil
}

type recordingGraphProjectionPhasePublisher struct {
	calls [][]readiness.PhaseState
	err   error
}

func (r *recordingGraphProjectionPhasePublisher) PublishGraphProjectionPhases(_ context.Context, rows []readiness.PhaseState) error {
	cloned := make([]readiness.PhaseState, len(rows))
	copy(cloned, rows)
	r.calls = append(r.calls, cloned)
	return r.err
}

type fakeGraphProjectionPhaseStateLookup struct {
	ready bool
	found bool
	err   error
}

func (f fakeGraphProjectionPhaseStateLookup) Lookup(_ context.Context, _ readiness.PhaseKey, _ readiness.Phase) (bool, bool, error) {
	return f.ready, f.found, f.err
}

func graphProjectionPhaseLookupFixed(ready bool, found bool, err error) fakeGraphProjectionPhaseStateLookup {
	return fakeGraphProjectionPhaseStateLookup{ready: ready, found: found, err: err}
}
