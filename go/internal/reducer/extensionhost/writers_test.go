// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type statementLog struct {
	mu    sync.Mutex
	stmts []cypher.Statement
	err   error
}

func (s *statementLog) Execute(_ context.Context, stmt cypher.Statement) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stmts = append(s.stmts, stmt)
	return s.err
}

func realWriterHost(t *testing.T, runner Runner, log *statementLog) *Host {
	t.Helper()
	s := hostManifest()
	host, err := NewHost(Config{
		Manifest: testManifest(testProducer, s.labels, s.edges, s.findings), Runner: runner, Grants: allGrants(),
		Nodes: generic.NewGenericNodeWriter(log, 0), Edges: generic.NewGenericEdgeWriter(log, 0),
		Clock: clock.NowFunc(func() time.Time { return testNow }),
	})
	if err != nil {
		t.Fatal(err)
	}
	return host
}

func TestHostWritesThroughGenericWritersWithHostOwnedFences(t *testing.T) {
	log := &statementLog{}
	host := realWriterHost(t, helperRunner(t, "emit", happySpec()), log)
	if _, err := host.Run(context.Background(), testInput()); err != nil {
		t.Fatal(err)
	}
	if len(log.stmts) == 0 {
		t.Fatal("no statements reached the executor")
	}
	sawRetractNode, sawUpsertNode, sawRetractEdge, sawUpsertEdge := false, false, false, false
	for _, stmt := range log.stmts {
		text := stmt.Cypher
		switch {
		case strings.Contains(text, "DELETE rel"):
			sawRetractEdge = true
			for _, predicate := range []string{
				"rel.scope_id IN $scope_ids", "rel.evidence_source = $evidence_source",
				"rel.rule_pack", "(source:Workload {id: row.source_id})-[rel:DEPENDS_ON]->(target:Workload {id: row.target_id})",
			} {
				if !strings.Contains(text, predicate) {
					t.Errorf("edge retract is missing the fence %q: %s", predicate, text)
				}
			}
			if got := stmt.Parameters["evidence_source"]; got != "reducer/plugin/"+testProducer {
				t.Errorf("edge retract evidence_source = %v", got)
			}
			if got := stmt.Parameters["scope_ids"]; !reflect.DeepEqual(got, []string{"scope-1"}) {
				t.Errorf("edge retract scope_ids = %#v", got)
			}
			if got := stmt.Parameters["rule_pack"]; got != testProducer {
				t.Errorf("edge retract rule_pack = %v", got)
			}
		case strings.Contains(text, "DELETE") && strings.Contains(text, ":Workload"):
			sawRetractNode = true
			if strings.Contains(text, "DETACH DELETE") {
				t.Errorf("node retract must be orphan-only, got DETACH DELETE: %s", text)
			}
			for _, predicate := range []string{
				"n.scope_id IN $scope_ids", "n.evidence_source = $evidence_source",
				"n.rule_pack", "NOT EXISTS { (n)--() }",
			} {
				if !strings.Contains(text, predicate) {
					t.Errorf("node retract is missing the fence %q: %s", predicate, text)
				}
			}
			if got := stmt.Parameters["evidence_source"]; got != "reducer/plugin/"+testProducer {
				t.Errorf("retract evidence_source = %v", got)
			}
			if got := stmt.Parameters["scope_ids"]; !reflect.DeepEqual(got, []string{"scope-1"}) {
				t.Errorf("retract scope_ids = %#v", got)
			}
			if got := stmt.Parameters["rule_pack"]; got != testProducer {
				t.Errorf("retract rule_pack = %v", got)
			}
		case strings.Contains(text, "MERGE (source)-[rel:DEPENDS_ON"):
			// The relationship MERGE must key on the host-owned writer key.
			if !strings.Contains(text, "MERGE (source)-[rel:DEPENDS_ON {writer_key: row.writer_key}]->(target)") {
				t.Errorf("edge upsert must MERGE on writer_key: %s", text)
			}
			sawUpsertEdge = true
			for _, guard := range []string{"ON CREATE SET", "ON MATCH SET", "rel.evidence_source = $evidence_source"} {
				if !strings.Contains(text, guard) {
					t.Errorf("edge upsert must preserve a foreign-owned relationship, missing %q: %s", guard, text)
				}
			}
		case strings.Contains(text, "MERGE (n:Workload"):
			sawUpsertNode = true
			if !strings.Contains(text, "ON CREATE SET") {
				t.Errorf("node upsert must preserve a foreign owner: %s", text)
			}
		}
	}
	if !sawRetractNode || !sawUpsertNode || !sawRetractEdge || !sawUpsertEdge {
		t.Fatalf("missing statements: node retract=%v node upsert=%v edge retract=%v edge upsert=%v", sawRetractNode, sawUpsertNode, sawRetractEdge, sawUpsertEdge)
	}
}

func TestHostExecutorFailureSurfacesAsRetryableWrite(t *testing.T) {
	log := &statementLog{err: errBoom}
	host := realWriterHost(t, helperRunner(t, "emit", happySpec()), log)
	_, err := host.Run(context.Background(), testInput())
	if !errors.Is(err, ErrWrite) || !isRetryable(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestHostRetryAfterAWriterFailureConvergesOnTheSameWrites(t *testing.T) {
	failing := &recorder{failOn: "write_edges", failWith: errBoom}
	host := newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), failing, nil)
	if _, err := host.Run(context.Background(), testInput()); !errors.Is(err, ErrWrite) {
		t.Fatalf("first attempt: %v", err)
	}
	retry := &recorder{}
	host = newTestHost(t, helperRunner(t, "emit", happySpec()), allGrants(), retry, nil)
	if _, err := host.Run(context.Background(), testInput()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	// The retry repeats the writes the failed attempt already made and then
	// finishes: same prefix, same rows.
	if !reflect.DeepEqual(retry.names()[:len(failing.names())], failing.names()) {
		t.Fatalf("retry diverged: %v vs %v", retry.names(), failing.names())
	}
	if !reflect.DeepEqual(retry.nodeRows, failing.nodeRows) {
		t.Fatalf("retry rows diverged: %v vs %v", retry.nodeRows, failing.nodeRows)
	}
}

func TestReducerTelemetryMatchesCollectorShape(t *testing.T) {
	t.Parallel()
	pairs := [][2]reflect.Type{
		{reflect.TypeOf(reducer.Telemetry{}), reflect.TypeOf(sdkcollector.Telemetry{})},
		{reflect.TypeOf(reducer.CounterDelta{}), reflect.TypeOf(sdkcollector.CounterDelta{})},
		{reflect.TypeOf(reducer.HistogramDelta{}), reflect.TypeOf(sdkcollector.HistogramDelta{})},
	}
	for _, pair := range pairs {
		a, b := pair[0], pair[1]
		if a.NumField() != b.NumField() {
			t.Fatalf("%s and %s differ in field count", a, b)
		}
		for i := 0; i < a.NumField(); i++ {
			fa, fb := a.Field(i), b.Field(i)
			if fa.Name != fb.Name || fa.Tag != fb.Tag {
				t.Fatalf("%s.%s and %s.%s differ", a, fa.Name, b, fb.Name)
			}
		}
	}
	in := &reducer.Telemetry{
		Counters:   []reducer.CounterDelta{{Name: "eshu_dp_x_total", Unit: "1", Labels: map[string]string{"a": "b"}, Value: 3}},
		Histograms: []reducer.HistogramDelta{{Name: "eshu_dp_y_seconds", Bounds: []float64{1}, BucketCounts: []uint64{1, 0}, Count: 1, Sum: 0.5}},
	}
	out := collectorTelemetry(in)
	if out.Counters[0].Name != "eshu_dp_x_total" || out.Counters[0].Value != 3 || out.Histograms[0].Sum != 0.5 {
		t.Fatalf("converted = %+v", out)
	}
	if collectorTelemetry(nil) != nil {
		t.Fatal("nil telemetry must stay nil")
	}
}

func TestNewHostValidatesConfiguration(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	s := hostManifest()
	base := func() Config {
		return Config{
			Manifest: testManifest(testProducer, s.labels, s.edges, s.findings),
			Runner:   OCIRunner{Image: testDigest}, Grants: allGrants(), Nodes: rec, Edges: rec,
			Clock: clock.NowFunc(func() time.Time { return testNow }),
		}
	}
	bad := map[string]func(*Config){
		"no runner":      func(c *Config) { c.Runner = nil },
		"no node writer": func(c *Config) { c.Nodes = nil },
		"no edge writer": func(c *Config) { c.Edges = nil },
		"wrong type":     func(c *Config) { c.Manifest.Spec.ComponentType = "collector" },
		"digit-led id":   func(c *Config) { c.Manifest.Metadata.ID = "9widgets" },
		"denied surface": func(c *Config) { c.Manifest.Spec.Graph.Labels = []string{"Service"} },
	}
	for name, mutate := range bad {
		cfg := base()
		mutate(&cfg)
		if _, err := NewHost(cfg); err == nil {
			t.Errorf("%s: NewHost accepted an invalid config", name)
		}
	}
	if _, err := NewHost(base()); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
}
