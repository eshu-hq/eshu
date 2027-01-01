// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type nodeWrite struct {
	spec generic.NodeWriteSpec
	rows []map[string]any
	prov generic.Provenance
}

type propWrite struct {
	spec generic.NodePropertyWriteSpec
	rows []map[string]any
}

// fakeGraph records node and property writes and retracts.
type fakeGraph struct {
	nodes        []nodeWrite
	nodeRetracts []generic.NodeRetractSpec
	props        []propWrite
	propRetracts []generic.NodePropertyRetractSpec
	retractErr   error
	writeErr     error
}

func (g *fakeGraph) WriteNodes(_ context.Context, s generic.NodeWriteSpec, rows []map[string]any, p generic.Provenance) error {
	g.nodes = append(g.nodes, nodeWrite{s, rows, p})
	return g.writeErr
}

func (g *fakeGraph) RetractNodesByScope(_ context.Context, s generic.NodeRetractSpec) error {
	g.nodeRetracts = append(g.nodeRetracts, s)
	return g.retractErr
}

func (g *fakeGraph) WriteNodeProperties(_ context.Context, s generic.NodePropertyWriteSpec, rows []map[string]any, _ generic.Provenance) error {
	g.props = append(g.props, propWrite{s, rows})
	return nil
}

func (g *fakeGraph) RetractNodeProperties(_ context.Context, s generic.NodePropertyRetractSpec) error {
	g.propRetracts = append(g.propRetracts, s)
	return nil
}

func graphHandler(t *testing.T, cp CompiledPack, r SnapshotReader, w *fakeWriters, g *fakeGraph) Handler {
	t.Helper()
	h := newHandler(t, &fakeReader{}, w)
	h.Pack, h.Reader, h.Nodes, h.Properties = cp, r, g, g
	return h
}

func compiledGraphPack(t *testing.T) CompiledPack {
	t.Helper()
	cp, err := Compile(graphPack(t), graphEntry(), SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cp
}

func loggingBuckets() *fakeReader {
	return &fakeReader{envs: []facts.Envelope{
		bucket("f-a", "a", "arn:a", "b"), bucket("f-b", "b", "arn:b", ""),
	}}
}

func TestHandlerWritesAndRetractsNodeAndNodePropertiesOutputs(t *testing.T) {
	t.Parallel()
	w, g := &fakeWriters{}, &fakeGraph{}
	if _, err := graphHandler(t, compiledGraphPack(t), loggingBuckets(), w, g).Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if len(g.nodes) != 1 {
		t.Fatalf("node writes = %d, want 1", len(g.nodes))
	}
	nw := g.nodes[0]
	if nw.spec.Label != "CloudResource" || !slices.Equal(nw.spec.IdentityKeys, []string{"uid"}) || !slices.Equal(nw.spec.Properties, []string{"name"}) {
		t.Fatalf("node spec = %+v", nw.spec)
	}
	if !nw.spec.PreserveForeignOwner {
		t.Fatal("node writes must keep a foreign-owned node's provenance")
	}
	if len(nw.rows) != 1 || nw.rows[0]["uid"] != "arn:b" || nw.rows[0]["name"] != "b" {
		t.Fatalf("node rows = %v", nw.rows)
	}
	if len(g.nodeRetracts) != 1 || g.nodeRetracts[0].Label != "CloudResource" || g.nodeRetracts[0].RulePack != "s3_logs_to" ||
		g.nodeRetracts[0].EvidenceSource != nw.prov.EvidenceSource || !slices.Equal(g.nodeRetracts[0].ScopeIDs, []string{"scope-1"}) {
		t.Fatalf("node retracts = %+v", g.nodeRetracts)
	}

	if len(g.props) != 1 || g.props[0].spec.ProvenancePrefix != "rp_" || !slices.Equal(g.props[0].spec.Properties, []string{"log_target"}) {
		t.Fatalf("property writes = %+v", g.props)
	}
	if len(g.propRetracts) != 1 || g.propRetracts[0].ProvenancePrefix != "rp_" || !slices.Equal(g.propRetracts[0].Properties, []string{"log_target"}) ||
		g.propRetracts[0].RulePack != "s3_logs_to" {
		t.Fatalf("property retracts = %+v", g.propRetracts)
	}
	for _, s := range append(slices.Clone(w.edgeSpecs), generic.EdgeWriteSpec{}) {
		if s.EdgeType == "s3_logging_finding" {
			t.Fatal("a finding output reached the graph")
		}
	}
}

// compositeNodePropertiesPack writes node_properties on a composite-keyed
// label whose identity keys the pack also lists in properties.
func compositeNodePropertiesPack(t *testing.T) CompiledPack {
	t.Helper()
	p, _ := pilotPack(t)
	ref := pack.Expr{Ref: "left.attributes.arn"}
	p.Outputs = append(p.Outputs, pack.Output{
		Name: "fn-props", Kind: pack.OutputNodeProperties, Label: "Function",
		IdentityKeys: []string{"name", "path", "line_number"}, ID: &ref,
		Properties: map[string]pack.Expr{"name": ref, "path": ref, "line_number": ref, "note": ref},
	})
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindDerive {
			p.Rules[i].Emit = append(p.Rules[i].Emit, "fn-props")
		}
	}
	e := pilotEntry()
	e.Grants.Labels = append(e.Grants.Labels, "Function")
	e.ProvenancePrefix = "rp_"
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cp
}

func TestHandlerCompositeNodePropertiesNeverWriteOrRemoveIdentityKeys(t *testing.T) {
	t.Parallel()
	w, g := &fakeWriters{}, &fakeGraph{}
	if _, err := graphHandler(t, compositeNodePropertiesPack(t), loggingBuckets(), w, g).Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(g.props) != 1 || len(g.propRetracts) != 1 {
		t.Fatalf("property writes=%d retracts=%d, want 1 each", len(g.props), len(g.propRetracts))
	}
	if got := g.props[0].spec.Properties; !slices.Equal(got, []string{"note"}) {
		t.Fatalf("write Properties = %v, want identity keys stripped", got)
	}
	if got := g.propRetracts[0].Properties; !slices.Equal(got, []string{"note"}) {
		t.Fatalf("retract Properties = %v, want identity keys stripped so REMOVE never erases them", got)
	}
	if got := g.props[0].spec.IdentityKeys; !slices.Equal(got, []string{"name", "path", "line_number"}) {
		t.Fatalf("identity keys = %v", got)
	}
	row := g.props[0].rows[0]
	for _, k := range []string{"name", "path", "line_number"} {
		if row[k] == nil {
			t.Fatalf("row %v lost identity key %q", row, k)
		}
	}
}

func metricPoints(t *testing.T, reader sdkmetric.Reader, name string) []metricdata.DataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric %s is %T, want Sum[int64]", name, m.Data)
			}
			return sum.DataPoints
		}
	}
	return nil
}

func pointValue(points []metricdata.DataPoint[int64], want map[string]string) int64 {
	var total int64
	for _, p := range points {
		match := true
		for k, v := range want {
			if got, ok := p.Attributes.Value(attribute.Key(k)); !ok || got.AsString() != v {
				match = false
			}
		}
		if match {
			total += p.Value
		}
	}
	return total
}

func TestHandlerRecordsOutputSkipAndStageMetrics(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("rulepack-test"))
	if err != nil {
		t.Fatal(err)
	}
	w, g := &fakeWriters{}, &fakeGraph{}
	h := graphHandler(t, compiledGraphPack(t), loggingBuckets(), w, g)
	h.Instruments = inst
	if _, err := h.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	outputs := metricPoints(t, reader, "eshu_dp_rule_pack_outputs_total")
	for _, mode := range []string{"node", "edge", "node_properties"} {
		for _, outcome := range []string{"written", "retracted"} {
			if got := pointValue(outputs, map[string]string{"outcome": outcome, "resolution_mode": mode}); got != 1 {
				t.Errorf("outputs_total{outcome=%s,resolution_mode=%s} = %d, want 1", outcome, mode, got)
			}
		}
	}
	skipped := metricPoints(t, reader, "eshu_dp_rule_pack_skipped_total")
	if got := pointValue(skipped, map[string]string{"skip_reason": "finding_unwritten"}); got != 1 {
		t.Errorf("skipped_total{finding_unwritten} = %d, want 1", got)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	stages := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if hist, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "eshu_dp_rule_pack_stage_duration_seconds" {
				for _, p := range hist.DataPoints {
					if v, ok := p.Attributes.Value("stage"); ok {
						stages[v.AsString()] = true
					}
				}
			}
		}
	}
	for _, stage := range []string{"readiness", "load", "evaluate", "admission", "retract", "write"} {
		if !stages[stage] {
			t.Errorf("stage_duration_seconds has no %q sample (got %v)", stage, stages)
		}
	}
}

func TestHandlerNotReadyRecordsSkipMetric(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("rulepack-test"))
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, &fakeReader{}, &fakeWriters{})
	h.ReadinessLookup = readyLookup(false)
	h.Instruments = inst
	if _, err := h.Handle(context.Background(), testIntent(1)); err == nil {
		t.Fatal("expected a not-ready deferral")
	}
	if got := pointValue(metricPoints(t, reader, "eshu_dp_rule_pack_skipped_total"), map[string]string{"skip_reason": "readiness_not_ready"}); got != 1 {
		t.Fatalf("skipped_total{readiness_not_ready} = %d, want 1", got)
	}
}

func TestHandlerWrapsWriterErrorsFromRetractAndWrite(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("graph backend down")
	for name, g := range map[string]*fakeGraph{
		"retract": {retractErr: sentinel},
		"write":   {writeErr: sentinel},
	} {
		_, err := graphHandler(t, compiledGraphPack(t), loggingBuckets(), &fakeWriters{}, g).Handle(context.Background(), testIntent(1))
		if !errors.Is(err, sentinel) {
			t.Errorf("%s: err = %v, want it to wrap the writer error so retry classification sees it", name, err)
		}
	}
}

// TestHandlerOutputPropsIgnoreOtherOutputsOfSameKindOrLabel places a
// node_properties output on a different label, and a node output on the same
// label, ahead of the composite-key Function output; neither may leak
// properties into the Function write.
func TestHandlerOutputPropsIgnoreOtherOutputsOfSameKindOrLabel(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	ref := pack.Expr{Ref: "left.attributes.arn"}
	p.Outputs = append(p.Outputs,
		pack.Output{
			Name: "cr-props", Kind: pack.OutputNodeProperties, Label: "CloudResource", ID: &pack.Expr{Ref: "right.attributes.arn"},
			Properties: map[string]pack.Expr{"other_label_prop": {Ref: "right.attributes.name"}},
		},
		pack.Output{
			Name: "fn-props", Kind: pack.OutputNodeProperties, Label: "Function",
			IdentityKeys: []string{"name", "path", "line_number"}, ID: &ref,
			Properties: map[string]pack.Expr{"name": ref, "path": ref, "line_number": ref, "note": ref},
		},
	)
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindDerive {
			p.Rules[i].Emit = append(p.Rules[i].Emit, "cr-props", "fn-props")
		}
	}
	e := pilotEntry()
	e.Grants.Labels = append(e.Grants.Labels, "Function")
	e.ProvenancePrefix = "rp_"
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	g := &fakeGraph{}
	if _, err := graphHandler(t, cp, loggingBuckets(), &fakeWriters{}, g).Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	var sawFn bool
	for _, pw := range g.props {
		if pw.spec.Label == "Function" {
			sawFn = true
			if !slices.Equal(pw.spec.Properties, []string{"note"}) {
				t.Fatalf("Function Properties = %v, want [note]", pw.spec.Properties)
			}
		}
	}
	if !sawFn {
		t.Fatal("no Function node_properties write observed")
	}
}

func TestHandlerSkipMetricCountsNonAdmittedStatesNotAdmitted(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("rulepack-test"))
	if err != nil {
		t.Fatal(err)
	}
	h := graphHandler(t, compiledGraphPack(t), loggingBuckets(), &fakeWriters{}, &fakeGraph{})
	h.Instruments = inst
	if _, err := h.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	skipped := metricPoints(t, reader, "eshu_dp_rule_pack_skipped_total")
	if got := pointValue(skipped, map[string]string{"skip_reason": "admitted"}); got != 0 {
		t.Errorf("skipped_total{admitted} = %d, want 0", got)
	}
	var other int64
	for _, pt := range skipped {
		if v, ok := pt.Attributes.Value("skip_reason"); ok && v.AsString() != "admitted" && v.AsString() != "finding_unwritten" && v.AsString() != "shadowed" {
			other += pt.Value
		}
	}
	if other == 0 {
		t.Errorf("no non-admitted state counted: %v", skipped)
	}
}
