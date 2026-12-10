// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

type recordingTopologyWriter struct {
	calls    int
	nodes    []map[string]any
	edges    []map[string]any
	complete bool
}

func (w *recordingTopologyWriter) WriteObservabilityTopology(_ context.Context, nodes, edges []map[string]any, _, _, _ string, complete bool) error {
	w.calls++
	w.nodes = nodes
	w.edges = edges
	w.complete = complete
	return nil
}

func topologyIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-1", ScopeID: "obs:grafana:prod", GenerationID: "gen-1",
		Domain: reducercontract.DomainObservabilityCoverageCorrelation,
	}
}

func TestCorrelationHandlerProjectsTopologyCompleteGeneration(t *testing.T) {
	t.Parallel()

	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:     &stubFactLoader{envelopes: []facts.Envelope{dashboardEnvelope(), sourceEnvelope()}},
		Writer:         noopCoverageWriter{},
		TopologyWriter: topology,
	}
	if _, err := handler.Handle(context.Background(), topologyIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if topology.calls != 1 {
		t.Fatalf("topology calls = %d, want 1", topology.calls)
	}
	if !topology.complete {
		t.Fatal("collector scope without a repository fact is complete; stale retraction must be allowed")
	}
	if len(topology.nodes) == 0 || len(topology.edges) == 0 {
		t.Fatalf("topology batch empty: nodes=%d edges=%d", len(topology.nodes), len(topology.edges))
	}
}

func TestCorrelationHandlerDeltaGenerationNeverRetractsStale(t *testing.T) {
	t.Parallel()

	deltaRepo := facts.Envelope{
		FactID: "f-repo", FactKind: factload.FactKindRepository,
		Payload: map[string]any{"delta_generation": true},
	}
	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader:     &stubFactLoader{envelopes: []facts.Envelope{dashboardEnvelope(), deltaRepo}},
		Writer:         noopCoverageWriter{},
		TopologyWriter: topology,
	}
	if _, err := handler.Handle(context.Background(), topologyIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if topology.complete {
		t.Fatal("delta generation must project with complete=false so the writer never sweeps stale topology")
	}
}

func TestCorrelationHandlerNilTopologyWriterStaysGraphFree(t *testing.T) {
	t.Parallel()

	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{dashboardEnvelope()}},
		Writer:     noopCoverageWriter{},
	}
	if _, err := handler.Handle(context.Background(), topologyIntent()); err != nil {
		t.Fatalf("Handle with nil topology writer: %v", err)
	}
}
