// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// recorder is a NodeWriter and EdgeWriter that records calls in order.
type recorder struct {
	mu       sync.Mutex
	calls    []string
	failOn   string
	failWith error
	nodeRows [][]map[string]any
	provs    []generic.Provenance
}

func (r *recorder) record(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, name)
	if r.failOn == name {
		return r.failWith
	}
	return nil
}

func (r *recorder) WriteNodes(_ context.Context, _ generic.NodeWriteSpec, rows []map[string]any, prov generic.Provenance) error {
	r.mu.Lock()
	r.nodeRows = append(r.nodeRows, rows)
	r.provs = append(r.provs, prov)
	r.mu.Unlock()
	return r.record("write_nodes")
}

func (r *recorder) RetractNodes(context.Context, generic.NodeRetractSpec, []map[string]any) error {
	return r.record("retract_nodes")
}

func (r *recorder) WriteEdges(context.Context, generic.EdgeWriteSpec, []map[string]any, generic.Provenance) error {
	return r.record("write_edges")
}

func (r *recorder) RetractEdgesByPairs(context.Context, generic.EdgePairRetractSpec, []map[string]any) error {
	return r.record("retract_edges")
}

func (r *recorder) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func allGrants() staticGrants {
	return staticGrants{grants: []reducercontract.ReducerGrant{
		liveGrant(reducercontract.ReducerSurfaceLabel, "Workload"),
		liveGrant(reducercontract.ReducerSurfaceEdgeType, "DEPENDS_ON"),
	}}
}

func testClaim() reducer.Claim {
	return reducer.Claim{
		ComponentID: testProducer, InstanceID: "inst-1", Domain: testDomain,
		Scope: reducer.Scope{ID: "scope-1", Kind: testScope}, GenerationID: "gen-1",
		WorkItemID: "work-1", FencingToken: "fence-1", Attempt: 1, Deadline: testNow.Add(time.Hour),
	}
}

func testInput() Input {
	return Input{Claim: testClaim(), Facts: []reducer.Fact{{
		Kind: "acme.widget", SchemaVersion: "1.0.0", StableKey: "w1", ObservedAt: testNow,
		Payload: map[string]any{"name": "w1"},
	}}}
}

// hostManifest declares core Workload and DEPENDS_ON plus a namespaced label
// and finding kind.
func hostManifest() testManifestSurfaces {
	return testManifestSurfaces{
		labels:   []string{"Workload", "dev_acme_widgets_Widget"},
		edges:    []string{"DEPENDS_ON"},
		findings: []string{"dev.acme.widgets.stale"},
	}
}

type testManifestSurfaces struct{ labels, edges, findings []string }

func newTestHost(t *testing.T, runner Runner, grants GrantSource, rec *recorder, mutate func(*Config)) *Host {
	t.Helper()
	s := hostManifest()
	cfg := Config{
		Manifest: testManifest(testProducer, s.labels, s.edges, s.findings),
		Runner:   runner, Grants: grants, Nodes: rec, Edges: rec,
		Clock: clock.NowFunc(func() time.Time { return testNow }), MaxExecutionDuration: time.Hour,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	h, err := NewHost(cfg)
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	return h
}

func assertNoWrites(t *testing.T, rec *recorder) {
	t.Helper()
	if got := rec.names(); len(got) != 0 {
		t.Fatalf("writes happened on a failed claim: %v", got)
	}
}

func isRetryable(err error) bool { return Retryable(err) }

var errBoom = errors.New("boom")

// runnerFunc adapts a function to Runner.
type runnerFunc func(ctx context.Context, request []byte, stdout, stderr io.Writer) error

func (f runnerFunc) Run(ctx context.Context, request []byte, stdout, stderr io.Writer) error {
	return f(ctx, request, stdout, stderr)
}

// testMeter returns a meter and a function that reads every recorded metric
// as name -> attribute-set -> value.
func testMeter(t *testing.T) (metric.Meter, func() map[string]map[string]float64) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	collect := func() map[string]map[string]float64 {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		out := map[string]map[string]float64{}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				series := map[string]float64{}
				switch data := m.Data.(type) {
				case metricdata.Sum[int64]:
					for _, dp := range data.DataPoints {
						series[dp.Attributes.Encoded(attribute.DefaultEncoder())] += float64(dp.Value)
					}
				case metricdata.Sum[float64]:
					for _, dp := range data.DataPoints {
						series[dp.Attributes.Encoded(attribute.DefaultEncoder())] += dp.Value
					}
				case metricdata.Histogram[float64]:
					for _, dp := range data.DataPoints {
						series[dp.Attributes.Encoded(attribute.DefaultEncoder())] += float64(dp.Count)
					}
				}
				out[m.Name] = series
			}
		}
		return out
	}
	return provider.Meter("test"), collect
}
