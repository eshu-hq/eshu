// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	codedep "github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
)

func acceptedGenerationFixed(generationID string, ok bool) model.AcceptedGenerationLookup {
	return func(model.AcceptanceKey) (string, bool) {
		return generationID, ok
	}
}

type fakeQuarantinedFactWriter struct {
	writes    [][]decode.QuarantinedFactRecord
	failNext  bool
	callCount int
}

func (w *fakeQuarantinedFactWriter) WriteQuarantinedFacts(_ context.Context, records []decode.QuarantinedFactRecord) error {
	w.callCount++
	if w.failNext {
		w.failNext = false
		return errors.New("simulated durable write failure")
	}
	cp := make([]decode.QuarantinedFactRecord, len(records))
	copy(cp, records)
	w.writes = append(w.writes, cp)
	return nil
}

type deployableUnitCorrelationResolutionNotReadyError struct {
	scopeID      string
	generationID string
}

func (e deployableUnitCorrelationResolutionNotReadyError) Error() string {
	return fmt.Sprintf("deployable unit correlation resolution not ready for scope %s generation %s", e.scopeID, e.generationID)
}

func (e deployableUnitCorrelationResolutionNotReadyError) Retryable() bool { return true }

func (e deployableUnitCorrelationResolutionNotReadyError) FailureClass() string {
	return reducercorr.DeployableUnitCorrelationResolutionNotReadyFailureClass
}

func stubProducerLookup(state repo.ProducerState, err error) repo.ProducerLookup {
	return func(context.Context, string, string) (repo.ProducerState, error) {
		return state, err
	}
}

type fakeSharedIntentReader struct {
	mu      sync.Mutex
	intents []model.Row
	marked  []string
}

func (f *fakeSharedIntentReader) ListPendingDomainIntents(_ context.Context, domain string, limit int) ([]model.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var result []model.Row
	for _, row := range f.intents {
		if row.ProjectionDomain == domain && row.CompletedAt == nil {
			result = append(result, row)
			if len(result) >= limit {
				break
			}
		}
	}
	return result, nil
}

func (f *fakeSharedIntentReader) MarkIntentsCompleted(_ context.Context, intentIDs []string, completedAt time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marked = append(f.marked, intentIDs...)
	return int64(len(intentIDs)), nil
}

type fakeLeaseManager struct {
	mu      sync.Mutex
	claims  int
	granted bool
}

func (f *fakeLeaseManager) ClaimPartitionLease(_ context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims++
	return f.granted, nil
}

func (f *fakeLeaseManager) ReleasePartitionLease(_ context.Context, _ string, _, _ int, _ string) error {
	return nil
}

type fakeEdgeWriter struct {
	mu        sync.Mutex
	writes    int
	retracts  int
	writeRows []model.Row
	writeErr  error
}

func (f *fakeEdgeWriter) WriteEdges(_ context.Context, _ string, rows []model.Row, _ string) (model.WriteReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes++
	if f.writeErr != nil {
		return model.WriteReport{}, f.writeErr
	}
	f.writeRows = append(f.writeRows, rows...)
	return model.WriteReport{}, nil
}

func (f *fakeEdgeWriter) RetractEdges(_ context.Context, _ string, _ []model.Row, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retracts++
	return nil
}

type fakeCodeCallIntentStore struct {
	mu           sync.Mutex
	pending      []model.Row
	marked       []string
	leaseGranted bool
	claims       int
}

func (f *fakeCodeCallIntentStore) ListPendingDomainIntents(_ context.Context, _ string, limit int) ([]model.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := append([]model.Row(nil), f.pending...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].IntentID < rows[j].IntentID })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func (f *fakeCodeCallIntentStore) ListPendingAcceptanceUnitIntents(_ context.Context, _ model.AcceptanceKey, _ string, limit int) ([]model.Row, error) {
	return f.ListPendingDomainIntents(context.Background(), "", limit)
}

func (f *fakeCodeCallIntentStore) MarkIntentsCompleted(_ context.Context, intentIDs []string, _ time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marked = append(f.marked, intentIDs...)
	return int64(len(intentIDs)), nil
}

func (f *fakeCodeCallIntentStore) ClaimPartitionLease(_ context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claims++
	return f.leaseGranted, nil
}

func (f *fakeCodeCallIntentStore) ReleasePartitionLease(_ context.Context, _ string, _, _ int, _ string) error {
	return nil
}

type recordingCodeCallProjectionEdgeWriter struct {
	writeCalls   int
	retractCalls int
}

func (r *recordingCodeCallProjectionEdgeWriter) RetractEdges(_ context.Context, _ string, _ []model.Row, _ string) error {
	r.retractCalls++
	return nil
}

func (r *recordingCodeCallProjectionEdgeWriter) WriteEdges(_ context.Context, _ string, _ []model.Row, _ string) (model.WriteReport, error) {
	r.writeCalls++
	return model.WriteReport{}, nil
}

type recordingGraphProjectionPhasePublisher struct {
	calls [][]readiness.PhaseState
	err   error
}

func (r *recordingGraphProjectionPhasePublisher) PublishGraphProjectionPhases(_ context.Context, rows []readiness.PhaseState) error {
	r.calls = append(r.calls, append([]readiness.PhaseState(nil), rows...))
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

type fakeRepoDependencyIntentStore struct {
	mu           sync.Mutex
	leaseGranted bool
	leaseClaims  int
}

func (f *fakeRepoDependencyIntentStore) ListPendingDomainIntents(_ context.Context, _ string, _ int) ([]model.Row, error) {
	return nil, nil
}

func (f *fakeRepoDependencyIntentStore) ListAcceptanceUnitDomainIntents(_ context.Context, _, _ string, _ int) ([]model.Row, error) {
	return nil, nil
}

func (f *fakeRepoDependencyIntentStore) MarkIntentsCompleted(_ context.Context, intentIDs []string, _ time.Time) (int64, error) {
	return int64(len(intentIDs)), nil
}

func (f *fakeRepoDependencyIntentStore) ClaimPartitionLease(_ context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leaseClaims++
	return f.leaseGranted, nil
}

func (f *fakeRepoDependencyIntentStore) ReleasePartitionLease(_ context.Context, _ string, _, _ int, _ string) error {
	return nil
}

func (f *fakeRepoDependencyIntentStore) WithAcceptanceUnit(
	ctx context.Context,
	_ codedep.RepoDependencyAcceptanceUnitGateKey,
	fn func(context.Context, codedep.RepoDependencyProjectionIntentReader) error,
) (bool, error) {
	if err := fn(ctx, f); err != nil {
		return true, err
	}
	return true, nil
}

func readyRepoDependencyWorkloadPrefetch(
	_ context.Context,
	_ []readiness.PhaseKey,
	_ readiness.Phase,
) (readiness.ReadinessLookup, error) {
	return func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return true, true
	}, nil
}

type recordingWorkloadMaterializationReplayer struct {
	mu     sync.Mutex
	calls  int
	err    error
	reject bool
}

func (r *recordingWorkloadMaterializationReplayer) ReplayWorkloadMaterializationForFence(
	_ context.Context,
	_, _, _, _, _ string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return !r.reject, r.err
}

func (r *recordingWorkloadMaterializationReplayer) ReplayWorkloadMaterialization(
	_ context.Context,
	_, _, _ string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return !r.reject, r.err
}
