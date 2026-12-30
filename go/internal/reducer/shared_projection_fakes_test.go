// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

type stubSharedIntentReader struct {
	pending        []model.Row
	completedIDs   []string
	limitRequests  []int
	limitResponder func(limit int) []model.Row
}

func (s *stubSharedIntentReader) ListPendingDomainIntents(_ context.Context, _ string, limit int) ([]model.Row, error) {
	s.limitRequests = append(s.limitRequests, limit)
	if s.limitResponder != nil {
		return s.limitResponder(limit), nil
	}
	if limit > 0 && len(s.pending) > limit {
		return append([]model.Row(nil), s.pending[:limit]...), nil
	}
	return append([]model.Row(nil), s.pending...), nil
}

func (s *stubSharedIntentReader) MarkIntentsCompleted(_ context.Context, intentIDs []string, _ time.Time) (int64, error) {
	s.completedIDs = append(s.completedIDs, intentIDs...)
	return int64(len(intentIDs)), nil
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

type stubEdgeWriter struct {
	retractCalls [][]model.Row
	writeCalls   [][]model.Row
}

func (s *stubEdgeWriter) RetractEdges(_ context.Context, _ string, rows []model.Row, _ string) error {
	s.retractCalls = append(s.retractCalls, rows)
	return nil
}

func (s *stubEdgeWriter) WriteEdges(_ context.Context, _ string, rows []model.Row, _ string) (model.WriteReport, error) {
	s.writeCalls = append(s.writeCalls, rows)
	return model.WriteReport{}, nil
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
	_ context.Context,
	key model.AcceptanceKey,
	partitionKey string,
	domain string,
) (bool, error) {
	_, ok := s.fenceKeys[fenceTupleKey(key.ScopeID, key.AcceptanceUnitID, key.SourceRunID, partitionKey, domain)]
	return ok, nil
}

func (s *fenceTrackingIntentStore) HasCompletedAcceptanceUnitSourceRunGenerationPartitionDomainIntents(
	_ context.Context,
	key model.AcceptanceKey,
	generationID string,
	partitionKey string,
	domain string,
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
