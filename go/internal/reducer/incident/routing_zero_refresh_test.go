// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"reflect"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// probingReadModelProjector records Project calls and answers the #12436
// zero-refresh probe.
type probingReadModelProjector struct {
	recordingIncidentReadModelProjector
	has      bool
	probeErr error
	probes   []string
}

func (p *probingReadModelProjector) ProbeScope(_ context.Context, scopeID, _ string) (incidentreadmodel.ScopeProbe, error) {
	p.probes = append(p.probes, scopeID)
	return incidentreadmodel.ScopeProbe{HasRows: p.has}, p.probeErr
}

// countingRoutingLoader counts raw-evidence loads.
type countingRoutingLoader struct {
	raw   IncidentRoutingRawEvidence
	loads int
}

func (l *countingRoutingLoader) LoadIncidentRoutingRawEvidence(context.Context, string, string) (IncidentRoutingRawEvidence, error) {
	l.loads++
	return l.raw, nil
}

func zeroRefreshRoutingIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-zero", ScopeID: "pagerduty:account:zero", GenerationID: "gen-2", AttemptCount: 1,
		Domain:  reducercontract.DomainIncidentRoutingMaterialization,
		Payload: map[string]any{reducercontract.PayloadKeyZeroRefresh: true, "fact_id": ""},
	}
}

func routingZeroRefreshOutcomes(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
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

func routingZeroRefreshInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments, reader
}

func priorGenerationAlways(context.Context, string, string) (bool, error) { return true, nil }

// TestIncidentRoutingZeroRefreshNoPriorRowsSkips is H5 (probe false): the
// handler acks succeeded with zero writes and never loads evidence,
// projects, retracts, or writes topology.
func TestIncidentRoutingZeroRefreshNoPriorRowsSkips(t *testing.T) {
	t.Parallel()

	instruments, reader := routingZeroRefreshInstruments(t)
	loader := &countingRoutingLoader{}
	projector := &probingReadModelProjector{has: false}
	writer := &topologyCapableWriter{}
	handler := IncidentRoutingMaterializationHandler{
		Loader: loader, Writer: writer, ReadModelProjector: projector,
		PriorGenerationCheck: priorGenerationAlways, Instruments: instruments,
	}
	result, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded || result.CanonicalWrites != 0 || result.IntentID != "intent-zero" {
		t.Fatalf("result = %+v, want succeeded with 0 writes", result)
	}
	if loader.loads != 0 || len(projector.reqs) != 0 || writer.retractCalls != 0 || writer.writeCalls != 0 || writer.topologyCalls != 0 {
		t.Fatalf("loads=%d projects=%d retracts=%d writes=%d topology=%d, want all 0",
			loader.loads, len(projector.reqs), writer.retractCalls, writer.writeCalls, writer.topologyCalls)
	}
	if !reflect.DeepEqual(projector.probes, []string{"pagerduty:account:zero"}) {
		t.Fatalf("probes = %v", projector.probes)
	}
	if got := routingZeroRefreshOutcomes(t, reader); !reflect.DeepEqual(got, map[string]int64{"pagerduty/skipped_no_prior_rows": 1}) {
		t.Fatalf("zero-refresh metrics = %v", got)
	}
}

// TestIncidentRoutingZeroRefreshPriorRowsRefreshes is H5 (probe true):
// routing evidence is retracted and topology is written complete with zero
// rows, and then the read models get a complete empty write.
func TestIncidentRoutingZeroRefreshPriorRowsRefreshes(t *testing.T) {
	t.Parallel()

	instruments, reader := routingZeroRefreshInstruments(t)
	loader := &countingRoutingLoader{}
	projector := &probingReadModelProjector{has: true}
	writer := &topologyCapableWriter{}
	handler := IncidentRoutingMaterializationHandler{
		Loader: loader, Writer: writer, ReadModelProjector: projector,
		PriorGenerationCheck: priorGenerationAlways, Instruments: instruments,
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if loader.loads != 1 || len(projector.reqs) != 1 || !projector.reqs[0].ReconcileComplete || len(projector.reqs[0].Envelopes) != 0 {
		t.Fatalf("loads=%d requests=%+v, want 1 complete empty projection", loader.loads, projector.reqs)
	}
	if writer.retractCalls != 1 || !reflect.DeepEqual(writer.retractScopeIDs, []string{"pagerduty:account:zero"}) || writer.writeCalls != 0 {
		t.Fatalf("retracts=%d scopes=%v writes=%d, want 1 retract and no write", writer.retractCalls, writer.retractScopeIDs, writer.writeCalls)
	}
	if writer.topologyCalls != 1 || !writer.topologyComplete || len(writer.topologyNodes) != 0 || len(writer.topologyEdges) != 0 {
		t.Fatalf("topology calls=%d complete=%v, want 1 complete empty batch", writer.topologyCalls, writer.topologyComplete)
	}
	if got := routingZeroRefreshOutcomes(t, reader); !reflect.DeepEqual(got, map[string]int64{"pagerduty/refreshed": 1}) {
		t.Fatalf("zero-refresh metrics = %v", got)
	}
}

// TestIncidentRoutingZeroRefreshDeltaStaysPartial is H5's H3 analogue.
func TestIncidentRoutingZeroRefreshDeltaStaysPartial(t *testing.T) {
	t.Parallel()

	loader := &countingRoutingLoader{raw: IncidentRoutingRawEvidence{Facts: []facts.Envelope{{
		FactID: "repo-1", FactKind: factload.FactKindRepository, Payload: map[string]any{"delta_generation": true},
	}}}}
	projector := &probingReadModelProjector{has: true}
	handler := IncidentRoutingMaterializationHandler{Loader: loader, Writer: &topologyCapableWriter{}, ReadModelProjector: projector}
	if _, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(projector.reqs) != 1 || projector.reqs[0].ReconcileComplete {
		t.Fatalf("requests = %+v, want partial", projector.reqs)
	}
}

// TestIncidentRoutingZeroRefreshProbeErrorWrapped is H5's H4 analogue.
func TestIncidentRoutingZeroRefreshProbeErrorWrapped(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection reset")
	loader := &countingRoutingLoader{}
	handler := IncidentRoutingMaterializationHandler{Loader: loader, Writer: &topologyCapableWriter{}, ReadModelProjector: &probingReadModelProjector{probeErr: boom}}
	if _, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent()); !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, boom)
	}
	if loader.loads != 0 {
		t.Fatalf("loads = %d after probe error, want 0", loader.loads)
	}
}

// TestIncidentRoutingZeroRefreshRedeliveryIdempotent is H6 for the
// PagerDuty lane: a second delivery issues the same projection request and
// the same retract.
func TestIncidentRoutingZeroRefreshRedeliveryIdempotent(t *testing.T) {
	t.Parallel()

	projector := &probingReadModelProjector{has: true}
	writer := &topologyCapableWriter{}
	handler := IncidentRoutingMaterializationHandler{Loader: &countingRoutingLoader{}, Writer: writer, ReadModelProjector: projector}
	first, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent())
	if err != nil {
		t.Fatalf("first Handle() error = %v", err)
	}
	second, err := handler.Handle(context.Background(), zeroRefreshRoutingIntent())
	if err != nil {
		t.Fatalf("second Handle() error = %v", err)
	}
	if len(projector.reqs) != 2 || !reflect.DeepEqual(projector.reqs[0], projector.reqs[1]) {
		t.Fatalf("projection requests differ: %#v", projector.reqs)
	}
	if first.CanonicalWrites != second.CanonicalWrites || first.EvidenceSummary != second.EvidenceSummary || writer.retractCalls != 2 {
		t.Fatalf("redelivery diverged: %+v vs %+v retracts=%d", first, second, writer.retractCalls)
	}
}
