// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"sort"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

type stubFactLoader struct {
	envelopes         []facts.Envelope
	calls             int
	mayHoldCandidates bool
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

func (f *stubFactLoader) ScopeMayHoldWorkloadCandidates(_ context.Context, _, _ string) (bool, error) {
	return f.mayHoldCandidates, nil
}

type recordingCypherExecutor struct {
	calls []recordedCypherCall
}

type recordedCypherCall struct {
	cypher string
	params map[string]any
}

func (r *recordingCypherExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	r.calls = append(r.calls, recordedCypherCall{cypher: stmt.Cypher, params: stmt.Parameters})
	return nil
}

func (r *recordingCypherExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	for _, statement := range statements {
		if err := r.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

type fakeNeo4jExecutor struct {
	calls     []fakeExecutorCall
	groups    [][]contractwrite.Statement
	errOnCall int
	err       error
}

type fakeExecutorCall struct {
	Cypher     string
	Parameters map[string]any
}

func (f *fakeNeo4jExecutor) Execute(_ context.Context, stmt contractwrite.Statement) error {
	f.calls = append(f.calls, fakeExecutorCall{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
	if f.errOnCall > 0 && len(f.calls) == f.errOnCall {
		return f.err
	}
	return nil
}

func (f *fakeNeo4jExecutor) ExecuteGroup(ctx context.Context, statements []contractwrite.Statement) error {
	f.groups = append(f.groups, append([]contractwrite.Statement(nil), statements...))
	for _, statement := range statements {
		if err := f.Execute(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

type recordingGraphProjectionPhasePublisher struct {
	calls [][]gpphase.PhaseState
	err   error
}

func (r *recordingGraphProjectionPhasePublisher) PublishGraphProjectionPhases(_ context.Context, rows []gpphase.PhaseState) error {
	cloned := make([]gpphase.PhaseState, len(rows))
	copy(cloned, rows)
	r.calls = append(r.calls, cloned)
	return r.err
}

type fakeProjectedSourceLedger struct {
	listUIDs       []string
	listErr        error
	recordCalls    int
	recordErr      error
	recordedUIDs   []string
	recordedSource string
	recordedScope  string
	recordedGen    string
	pruneCalls     int
	pruneErr       error
	prunedScope    []string
	callOrder      []string
}

func (f *fakeProjectedSourceLedger) RecordProjectedSources(
	_ context.Context, evidenceSource, scopeID, generationID string, sourceUIDs []string, _ time.Time,
) error {
	f.recordCalls++
	f.recordedUIDs = append(f.recordedUIDs, sourceUIDs...)
	f.recordedSource = evidenceSource
	f.recordedScope = scopeID
	f.recordedGen = generationID
	f.callOrder = append(f.callOrder, "record")
	return f.recordErr
}

func (f *fakeProjectedSourceLedger) ListSourceUIDsForScopes(_ context.Context, _ string, scopeIDs []string) ([]string, error) {
	f.callOrder = append(f.callOrder, "list")
	if f.listErr != nil {
		return nil, f.listErr
	}
	f.prunedScope = scopeIDs
	return f.listUIDs, nil
}

func (f *fakeProjectedSourceLedger) PruneForScopes(_ context.Context, _ string, _ []string) error {
	f.pruneCalls++
	f.callOrder = append(f.callOrder, "prune")
	return f.pruneErr
}

type statefulProjectedSourceLedger struct {
	rows map[string]map[string]struct{}
}

func newStatefulProjectedSourceLedger() *statefulProjectedSourceLedger {
	return &statefulProjectedSourceLedger{rows: make(map[string]map[string]struct{})}
}

func (l *statefulProjectedSourceLedger) key(evidenceSource, scopeID string) string {
	return evidenceSource + "|" + scopeID
}

func (l *statefulProjectedSourceLedger) RecordProjectedSources(
	_ context.Context, evidenceSource, scopeID, _ string, sourceUIDs []string, _ time.Time,
) error {
	key := l.key(evidenceSource, scopeID)
	set, ok := l.rows[key]
	if !ok {
		set = make(map[string]struct{})
		l.rows[key] = set
	}
	for _, uid := range sourceUIDs {
		set[uid] = struct{}{}
	}
	return nil
}

func (l *statefulProjectedSourceLedger) ListSourceUIDsForScopes(
	_ context.Context, evidenceSource string, scopeIDs []string,
) ([]string, error) {
	seen := make(map[string]struct{})
	for _, scopeID := range scopeIDs {
		for uid := range l.rows[l.key(evidenceSource, scopeID)] {
			seen[uid] = struct{}{}
		}
	}
	uids := make([]string, 0, len(seen))
	for uid := range seen {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	return uids, nil
}

func (l *statefulProjectedSourceLedger) PruneForScopes(_ context.Context, evidenceSource string, scopeIDs []string) error {
	for _, scopeID := range scopeIDs {
		delete(l.rows, l.key(evidenceSource, scopeID))
	}
	return nil
}

type usesWaitLedger struct {
	rows    map[string]crossscope.ReadinessWait
	upserts int
}

func (l *usesWaitLedger) GetReadinessWait(_ context.Context, scopeID string, domain reducercontract.Domain) (crossscope.ReadinessWait, bool, error) {
	row, ok := l.rows[scopeID+"|"+string(domain)]
	return row, ok, nil
}

func (l *usesWaitLedger) UpsertReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	l.upserts++
	key := wait.ScopeID + "|" + string(wait.Domain)
	if existing, ok := l.rows[key]; ok {
		if wait.AnchorEpoch < existing.AnchorEpoch {
			return nil
		}
		if wait.AnchorEpoch == existing.AnchorEpoch && existing.FirstDeferredAt.Before(wait.FirstDeferredAt) {
			wait.FirstDeferredAt = existing.FirstDeferredAt
		}
		wait.RowVersion = existing.RowVersion + 1
	} else {
		wait.RowVersion = 0
	}
	wait.ClearedAt = time.Time{}
	l.rows[key] = wait
	return nil
}

func (l *usesWaitLedger) ClearReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	key := wait.ScopeID + "|" + string(wait.Domain)
	existing, ok := l.rows[key]
	if !ok || existing.AnchorEpoch != wait.AnchorEpoch || existing.RowVersion != wait.RowVersion {
		return nil
	}
	l.rows[key] = crossscope.ReadinessWait{
		ScopeID: wait.ScopeID, Domain: wait.Domain, FirstDeferredAt: wait.ClearedAt,
		AnchorEpoch: existing.AnchorEpoch + 1, RowVersion: existing.RowVersion + 1,
		CommittedGenerationID:   wait.CommittedGenerationID,
		CommittedCycleStartedAt: wait.CommittedCycleStartedAt, ClearedAt: wait.ClearedAt, UpdatedAt: wait.ClearedAt,
	}
	return nil
}

type stubAffectedGraph struct {
	rows []map[string]any
	err  error
}

func (s *stubAffectedGraph) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return s.rows, s.err
}

type fakeBackfillStateMarker struct {
	complete     map[string]bool
	markComplete map[string]time.Time
}

func newFakeBackfillStateMarker() *fakeBackfillStateMarker {
	return &fakeBackfillStateMarker{
		complete:     make(map[string]bool),
		markComplete: make(map[string]time.Time),
	}
}

func (m *fakeBackfillStateMarker) IsComplete(_ context.Context, key string) (bool, error) {
	return m.complete[key], nil
}

func (m *fakeBackfillStateMarker) MarkComplete(_ context.Context, key string, at time.Time) error {
	m.markComplete[key] = at
	return nil
}

func splitPipeKey(key string) [3]string {
	var parts [3]string
	si := 0
	for i := 0; i < 3; i++ {
		next := -1
		for j := si; j < len(key); j++ {
			if key[j] == '|' {
				next = j
				break
			}
		}
		if next < 0 {
			parts[i] = key[si:]
			return parts
		}
		parts[i] = key[si:next]
		si = next + 1
	}
	return parts
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func metricHasAttrs(rm metricdata.ResourceMetrics, metricName string, attrs map[string]string) bool {
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != metricName {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				matches := true
				for key, want := range attrs {
					got, ok := point.Attributes.Value(attribute.Key(key))
					if !ok || got.AsString() != want {
						matches = false
						break
					}
				}
				if matches && point.Value > 0 {
					return true
				}
			}
		}
	}
	return false
}

func reducerCounterValue(t *testing.T, rm metricdata.ResourceMetrics, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s data = %T, want metricdata.Sum[int64]", metricName, m.Data)
			}
			for _, dp := range sum.DataPoints {
				if hasAttrs(dp.Attributes.ToSlice(), wantAttrs) {
					return dp.Value
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %v not found", metricName, wantAttrs)
	return 0
}

func reducerHistogramCount(t *testing.T, rm metricdata.ResourceMetrics, metricName string, wantAttrs map[string]string) uint64 {
	t.Helper()
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != metricName {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("metric %s data = %T, want metricdata.Histogram[float64]", metricName, m.Data)
			}
			for _, dp := range histogram.DataPoints {
				if hasAttrs(dp.Attributes.ToSlice(), wantAttrs) {
					return dp.Count
				}
			}
		}
	}
	t.Fatalf("metric %s with attrs %v not found", metricName, wantAttrs)
	return 0
}

func hasAttrs(actual []attribute.KeyValue, want map[string]string) bool {
	if len(actual) != len(want) {
		return false
	}
	for _, attr := range actual {
		if want[string(attr.Key)] != attr.Value.AsString() {
			return false
		}
	}
	return true
}
