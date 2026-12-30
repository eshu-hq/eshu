// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
)

func payloadStr(payload map[string]any, key string) string {
	return payloadcore.PayloadStr(payload, key)
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

func acceptedGenerationFixed(generationID string, ok bool) model.AcceptedGenerationLookup {
	return func(model.AcceptanceKey) (string, bool) {
		return generationID, ok
	}
}

func readinessLookupFixed(ready, ok bool) readiness.ReadinessLookup {
	return func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return ready, ok
	}
}

type stubFactLoader struct {
	envelopes []facts.Envelope
	calls     int
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

type recordingRepoDependencyIntentWriter struct {
	rows [][]model.Row
}

func (r *recordingRepoDependencyIntentWriter) UpsertIntents(_ context.Context, rows []model.Row) error {
	r.rows = append(r.rows, append([]model.Row(nil), rows...))
	return nil
}

func (r *recordingRepoDependencyIntentWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req repo.RepoDependencyGenerationReplace,
) (repo.RepoDependencyGenerationReplaceResult, error) {
	rows := append(append([]model.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return repo.RepoDependencyGenerationReplaceResult{}, nil
	}
	return repo.RepoDependencyGenerationReplaceResult{}, r.UpsertIntents(ctx, rows)
}

type recordingWorkloadMaterializationReplayer struct {
	mu     sync.Mutex
	calls  []workloadMaterializationReplayCall
	err    error
	reject bool
}

type workloadMaterializationReplayCall struct {
	scopeID      string
	generationID string
	entityKey    string
	repoID       string
	fence        string
	fenced       bool
}

func (r *recordingWorkloadMaterializationReplayer) ReplayWorkloadMaterializationForFence(
	_ context.Context, scopeID, generationID, entityKey, repoID, fence string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, workloadMaterializationReplayCall{
		scopeID: scopeID, generationID: generationID, entityKey: entityKey,
		repoID: repoID, fence: fence, fenced: true,
	})
	return !r.reject, r.err
}

func (r *recordingWorkloadMaterializationReplayer) ReplayWorkloadMaterialization(
	_ context.Context, scopeID, generationID, entityKey string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, workloadMaterializationReplayCall{
		scopeID: scopeID, generationID: generationID, entityKey: entityKey,
	})
	return !r.reject, r.err
}

type recordingCodeCallProjectionEdgeWriter struct {
	retractCalls []recordedProjectionCall
	writeCalls   []recordedProjectionCall
}

type recordedProjectionCall struct {
	rows           []model.Row
	evidenceSource string
}

func (r *recordingCodeCallProjectionEdgeWriter) RetractEdges(_ context.Context, _ string, rows []model.Row, evidenceSource string) error {
	r.retractCalls = append(r.retractCalls, recordedProjectionCall{
		rows: append([]model.Row(nil), rows...), evidenceSource: evidenceSource,
	})
	return nil
}

func (r *recordingCodeCallProjectionEdgeWriter) WriteEdges(_ context.Context, _ string, rows []model.Row, evidenceSource string) (model.WriteReport, error) {
	r.writeCalls = append(r.writeCalls, recordedProjectionCall{
		rows: append([]model.Row(nil), rows...), evidenceSource: evidenceSource,
	})
	return model.WriteReport{}, nil
}

type flakyCodeCallProjectionEdgeWriter struct {
	recordingCodeCallProjectionEdgeWriter
	err             error
	retractFailures int
	writeFailures   int
}

func (r *flakyCodeCallProjectionEdgeWriter) RetractEdges(ctx context.Context, domain string, rows []model.Row, evidenceSource string) error {
	if r.retractFailures > 0 {
		r.retractFailures--
		return r.err
	}
	return r.recordingCodeCallProjectionEdgeWriter.RetractEdges(ctx, domain, rows, evidenceSource)
}

func (r *flakyCodeCallProjectionEdgeWriter) WriteEdges(ctx context.Context, domain string, rows []model.Row, evidenceSource string) (model.WriteReport, error) {
	if r.writeFailures > 0 {
		r.writeFailures--
		return model.WriteReport{}, r.err
	}
	return r.recordingCodeCallProjectionEdgeWriter.WriteEdges(ctx, domain, rows, evidenceSource)
}

type blockingCodeCallProjectionEdgeWriter struct {
	recordingCodeCallProjectionEdgeWriter
	release <-chan struct{}
}

func (r *blockingCodeCallProjectionEdgeWriter) WriteEdges(ctx context.Context, domain string, rows []model.Row, evidenceSource string) (model.WriteReport, error) {
	select {
	case <-r.release:
	case <-ctx.Done():
		return model.WriteReport{}, ctx.Err()
	}
	return r.recordingCodeCallProjectionEdgeWriter.WriteEdges(ctx, domain, rows, evidenceSource)
}

type stubLeaseManager struct {
	claimResult bool
	released    bool
}

func (s *stubLeaseManager) ClaimPartitionLease(_ context.Context, _ string, _, _ int, _ string, _ time.Duration) (bool, error) {
	return s.claimResult, nil
}

func (s *stubLeaseManager) ReleasePartitionLease(_ context.Context, _ string, _, _ int, _ string) error {
	s.released = true
	return nil
}

type fenceTrackingIntentStore struct {
	pending   []model.Row
	byID      map[string]model.Row
	completed map[string]struct{}
	fenceKeys map[string]struct{}
}

func newFenceTrackingIntentStore(intents []model.Row) *fenceTrackingIntentStore {
	byID := make(map[string]model.Row, len(intents))
	for _, intent := range intents {
		byID[intent.IntentID] = intent
	}
	return &fenceTrackingIntentStore{
		pending:   intents,
		byID:      byID,
		completed: make(map[string]struct{}),
		fenceKeys: make(map[string]struct{}),
	}
}

func (s *fenceTrackingIntentStore) ListPendingDomainIntents(_ context.Context, domain string, limit int) ([]model.Row, error) {
	out := make([]model.Row, 0, len(s.pending))
	for _, intent := range s.pending {
		if intent.ProjectionDomain != domain {
			continue
		}
		if _, done := s.completed[intent.IntentID]; done {
			continue
		}
		out = append(out, intent)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *fenceTrackingIntentStore) MarkIntentsCompleted(_ context.Context, intentIDs []string, _ time.Time) (int64, error) {
	for _, id := range intentIDs {
		s.completed[id] = struct{}{}
		intent, ok := s.byID[id]
		if !ok {
			continue
		}
		s.fenceKeys[fenceTupleKey(intent.ScopeID, intent.AcceptanceUnitID, intent.SourceRunID, intent.PartitionKey, intent.ProjectionDomain)] = struct{}{}
	}
	return int64(len(intentIDs)), nil
}

func (s *fenceTrackingIntentStore) HasCompletedAcceptanceUnitSourceRunPartitionDomainIntents(
	_ context.Context, key model.AcceptanceKey, partitionKey, domain string,
) (bool, error) {
	_, ok := s.fenceKeys[fenceTupleKey(key.ScopeID, key.AcceptanceUnitID, key.SourceRunID, partitionKey, domain)]
	return ok, nil
}

func (s *fenceTrackingIntentStore) HasCompletedAcceptanceUnitSourceRunGenerationPartitionDomainIntents(
	_ context.Context, key model.AcceptanceKey, generationID, partitionKey, domain string,
) (bool, error) {
	for intentID, intent := range s.byID {
		if intent.ScopeID != key.ScopeID ||
			intent.AcceptanceUnitID != key.AcceptanceUnitID ||
			intent.SourceRunID != key.SourceRunID ||
			intent.GenerationID != generationID ||
			intent.PartitionKey != partitionKey ||
			intent.ProjectionDomain != domain {
			continue
		}
		if _, done := s.completed[intentID]; done {
			return true, nil
		}
	}
	return false, nil
}

func fenceTupleKey(scope, au, run, partitionKey, domain string) string {
	return scope + "\x00" + au + "\x00" + run + "\x00" + partitionKey + "\x00" + domain
}

func packageRegistryPackageFact(packageID, ecosystem, normalizedName, namespace string, observedAt time.Time) facts.Envelope {
	return facts.Envelope{
		FactID:        "package-fact:" + packageID,
		FactKind:      chain.PackageRegistryPackageFactKind,
		ObservedAt:    observedAt,
		IsTombstone:   false,
		SourceRef:     facts.Ref{SourceSystem: "package_registry"},
		StableFactKey: "package:" + packageID,
		Payload: map[string]any{
			"package_id":      packageID,
			"ecosystem":       ecosystem,
			"normalized_name": normalizedName,
			"namespace":       namespace,
		},
	}
}
