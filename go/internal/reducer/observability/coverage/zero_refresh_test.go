// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"reflect"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage/assets"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// probingAssetsProjector records Project calls and answers the #12436 probe.
type probingAssetsProjector struct {
	recordingAssetsProjector
	has      bool
	probeErr error
	probes   []string
}

func (p *probingAssetsProjector) ProbeScope(_ context.Context, scopeID, _ string) (obsassets.ScopeProbe, error) {
	p.probes = append(p.probes, scopeID)
	return obsassets.ScopeProbe{HasRows: p.has}, p.probeErr
}

// countingObsFactLoader counts fact loads and returns a fixed fact set.
type countingObsFactLoader struct {
	facts []facts.Envelope
	loads int
}

func (l *countingObsFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	l.loads++
	return l.facts, nil
}

func zeroRefreshObsIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-zero", ScopeID: "repo:obs-zero", GenerationID: "gen-2", AttemptCount: 1,
		Domain:  reducercontract.DomainObservabilityCoverageCorrelation,
		Payload: map[string]any{reducercontract.PayloadKeyZeroRefresh: true, "fact_id": ""},
	}
}

func newZeroRefreshMetrics(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

// zeroRefreshOutcomes collects eshu_dp_read_model_zero_refresh_total points
// keyed "lane/outcome".
func zeroRefreshOutcomes(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != "eshu_dp_read_model_zero_refresh_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				lane, _ := point.Attributes.Value("lane")
				outcome, _ := point.Attributes.Value("outcome")
				out[lane.AsString()+"/"+outcome.AsString()] += point.Value
			}
		}
	}
	return out
}

// TestObservabilityZeroRefreshNoPriorRowsSkips is H1: a zero-refresh intent
// whose probe finds no rows acks succeeded with zero writes and never loads
// facts, projects, or touches the graph.
func TestObservabilityZeroRefreshNoPriorRowsSkips(t *testing.T) {
	t.Parallel()

	instruments, reader := newZeroRefreshMetrics(t)
	loader := &countingObsFactLoader{}
	projector := &probingAssetsProjector{has: false}
	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: loader, Writer: noopCoverageWriter{}, AssetsProjector: projector,
		TopologyWriter: topology, Instruments: instruments,
	}
	result, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded || result.CanonicalWrites != 0 || result.IntentID != "intent-zero" {
		t.Fatalf("result = %+v, want succeeded with 0 writes", result)
	}
	if loader.loads != 0 || len(projector.reqs) != 0 || topology.calls != 0 {
		t.Fatalf("loads=%d projects=%d topology=%d, want all 0", loader.loads, len(projector.reqs), topology.calls)
	}
	if !reflect.DeepEqual(projector.probes, []string{"repo:obs-zero"}) {
		t.Fatalf("probes = %v, want [repo:obs-zero]", projector.probes)
	}
	if got := zeroRefreshOutcomes(t, reader); !reflect.DeepEqual(got, map[string]int64{"observability_assets/skipped_no_prior_rows": 1}) {
		t.Fatalf("zero-refresh metrics = %v", got)
	}
}

// TestObservabilityZeroRefreshPriorRowsRefreshes is H2: with prior rows on
// the active generation the topology writer retracts with complete=true and
// zero rows, and the read model then gets a complete empty write.
func TestObservabilityZeroRefreshPriorRowsRefreshes(t *testing.T) {
	t.Parallel()

	instruments, reader := newZeroRefreshMetrics(t)
	loader := &countingObsFactLoader{}
	projector := &probingAssetsProjector{has: true}
	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: loader, Writer: noopCoverageWriter{}, AssetsProjector: projector,
		TopologyWriter: topology, Instruments: instruments,
	}
	result, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result = %+v, want succeeded", result)
	}
	if loader.loads != 1 || len(projector.reqs) != 1 {
		t.Fatalf("loads=%d projects=%d, want 1/1", loader.loads, len(projector.reqs))
	}
	if req := projector.reqs[0]; !req.ReconcileComplete || len(req.Envelopes) != 0 || req.ScopeID != "repo:obs-zero" || req.GenerationID != "gen-2" {
		t.Fatalf("project request = %+v, want complete empty write for repo:obs-zero/gen-2", req)
	}
	if topology.calls != 1 || !topology.complete || len(topology.nodes) != 0 || len(topology.edges) != 0 {
		t.Fatalf("topology calls=%d complete=%v nodes=%d edges=%d, want 1 complete empty", topology.calls, topology.complete, len(topology.nodes), len(topology.edges))
	}
	if got := zeroRefreshOutcomes(t, reader); !reflect.DeepEqual(got, map[string]int64{"observability_assets/refreshed": 1}) {
		t.Fatalf("zero-refresh metrics = %v", got)
	}
}

// TestObservabilityZeroRefreshDeltaRepositoryFactStaysPartial is H3: if a
// zero-refresh intent ever reaches a generation whose repository fact is a
// delta, the handler's own delta check keeps the write partial.
func TestObservabilityZeroRefreshDeltaRepositoryFactStaysPartial(t *testing.T) {
	t.Parallel()

	loader := &countingObsFactLoader{facts: []facts.Envelope{{
		FactID: "repo-1", FactKind: load.FactKindRepository,
		Payload: map[string]any{"delta_generation": true},
	}}}
	projector := &probingAssetsProjector{has: true}
	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{FactLoader: loader, Writer: noopCoverageWriter{}, AssetsProjector: projector, TopologyWriter: topology}
	if _, err := handler.Handle(context.Background(), zeroRefreshObsIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(projector.reqs) != 1 || projector.reqs[0].ReconcileComplete || topology.complete {
		t.Fatalf("requests = %+v topology.complete = %v, want partial", projector.reqs, topology.complete)
	}
}

// TestObservabilityZeroRefreshProbeErrorWrapped is H4: a probe failure is
// returned wrapped so the queue classifies and retries it.
func TestObservabilityZeroRefreshProbeErrorWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection reset")
	loader := &countingObsFactLoader{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: loader, Writer: noopCoverageWriter{},
		AssetsProjector: &probingAssetsProjector{probeErr: boom},
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshObsIntent()); !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, boom)
	}
	if loader.loads != 0 {
		t.Fatalf("loads = %d after probe error, want 0", loader.loads)
	}
}

// TestObservabilityFactTriggeredIntentSkipsProbe proves a fact-triggered
// intent (no zero_refresh marker) never probes.
func TestObservabilityFactTriggeredIntentSkipsProbe(t *testing.T) {
	t.Parallel()

	projector := &probingAssetsProjector{has: false}
	handler := ObservabilityCoverageCorrelationHandler{FactLoader: &countingObsFactLoader{}, Writer: noopCoverageWriter{}, AssetsProjector: projector}
	intent := zeroRefreshObsIntent()
	intent.Payload = map[string]any{"fact_id": "f-1"}
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(projector.probes) != 0 || len(projector.reqs) != 1 {
		t.Fatalf("probes=%d projects=%d, want 0/1", len(projector.probes), len(projector.reqs))
	}
}

// TestObservabilityZeroRefreshRedeliveryIdempotent is H6: re-delivering the
// same zero-refresh intent produces identical read-model and topology
// writes.
func TestObservabilityZeroRefreshRedeliveryIdempotent(t *testing.T) {
	t.Parallel()

	projector := &probingAssetsProjector{has: true}
	topology := &recordingTopologyWriter{}
	handler := ObservabilityCoverageCorrelationHandler{FactLoader: &countingObsFactLoader{}, Writer: noopCoverageWriter{}, AssetsProjector: projector, TopologyWriter: topology}
	first, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil {
		t.Fatalf("first Handle() error = %v", err)
	}
	firstTopology := *topology
	second, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil {
		t.Fatalf("second Handle() error = %v", err)
	}
	if len(projector.reqs) != 2 || !reflect.DeepEqual(projector.reqs[0], projector.reqs[1]) {
		t.Fatalf("project requests differ: %#v", projector.reqs)
	}
	if !reflect.DeepEqual(first, second) || firstTopology.complete != topology.complete || len(firstTopology.nodes) != len(topology.nodes) {
		t.Fatalf("redelivery diverged: %+v vs %+v", first, second)
	}
}
