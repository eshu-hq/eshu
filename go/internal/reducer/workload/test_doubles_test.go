// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factscloud "github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
)

func awsResourceEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: factscloud.AWSResourceFactKind,
		Payload:  payload,
	}
}

func readyLookup(ready, found bool) gpphase.ReadinessLookup {
	return func(_ gpphase.PhaseKey, _ gpphase.Phase) (bool, bool) {
		return ready, found
	}
}

type stubFactLoader struct {
	envelopes         []facts.Envelope
	calls             int
	mayHoldCandidates bool
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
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

type staleRepoGenerationRetract struct {
	keyspace     gpphase.Keyspace
	scopeID      string
	generationID string
	repoIDs      []string
}

type recordingPresenceWriter struct {
	upserts      [][]gpphase.EndpointPresenceRow
	retracts     [][]string
	staleRetract []staleRepoGenerationRetract
	err          error
}

func (w *recordingPresenceWriter) Upsert(_ context.Context, rows []gpphase.EndpointPresenceRow) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]gpphase.EndpointPresenceRow, len(rows))
	copy(cp, rows)
	w.upserts = append(w.upserts, cp)
	return nil
}

func (w *recordingPresenceWriter) Retract(_ context.Context, _ gpphase.Keyspace, uids []string) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]string, len(uids))
	copy(cp, uids)
	w.retracts = append(w.retracts, cp)
	return nil
}

func (w *recordingPresenceWriter) RetractStaleRepoGenerations(
	_ context.Context, keyspace gpphase.Keyspace, scopeID, generationID string, repoIDs []string,
) error {
	if w.err != nil {
		return w.err
	}
	cp := make([]string, len(repoIDs))
	copy(cp, repoIDs)
	w.staleRetract = append(w.staleRetract, staleRepoGenerationRetract{
		keyspace: keyspace, scopeID: scopeID, generationID: generationID, repoIDs: cp,
	})
	return nil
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
