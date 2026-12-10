// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"errors"
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/obscoverage/assets"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

// statefulAssetsProjector models observability_assets_current for one
// scope: ProbeScope answers from rows and active, a successful complete
// empty Project prunes rows, and a failed Project leaves them in place.
type statefulAssetsProjector struct {
	events      *[]string
	rows        bool
	active      string
	projectErrs []error
	superseded  bool
	reqs        []obsassets.Request
}

func (p *statefulAssetsProjector) ProbeScope(_ context.Context, _, generationID string) (obsassets.ScopeProbe, error) {
	*p.events = append(*p.events, "probe")
	return obsassets.ScopeProbe{
		HasRows:            p.rows,
		ActiveGenerationID: p.active,
		Superseded:         p.active != "" && p.active != generationID,
	}, nil
}

func (p *statefulAssetsProjector) Project(_ context.Context, req obsassets.Request) (obsassets.Result, error) {
	*p.events = append(*p.events, "project")
	p.reqs = append(p.reqs, req)
	if len(p.projectErrs) > 0 {
		err := p.projectErrs[0]
		p.projectErrs = p.projectErrs[1:]
		if err != nil {
			return obsassets.Result{}, err
		}
	}
	if p.superseded {
		return obsassets.Result{WriteResult: pgobs.WriteResult{Superseded: true, PruneStatus: pgobs.PruneStatusSuperseded}}, nil
	}
	if req.ReconcileComplete && len(req.Envelopes) == 0 {
		p.rows = false
	}
	return obsassets.Result{Complete: req.ReconcileComplete}, nil
}

// eventTopologyWriter records topology calls into a shared event log and
// fails the leading calls with queued errors.
type eventTopologyWriter struct {
	events   *[]string
	errs     []error
	calls    int
	complete bool
}

func (w *eventTopologyWriter) WriteObservabilityTopology(_ context.Context, _, _ []map[string]any, _, _, _ string, complete bool) error {
	*w.events = append(*w.events, "topology")
	w.calls++
	w.complete = complete
	if len(w.errs) > 0 {
		err := w.errs[0]
		w.errs = w.errs[1:]
		return err
	}
	return nil
}

func zeroRefreshOrderHandler(t *testing.T, projector *statefulAssetsProjector, topology *eventTopologyWriter) (ObservabilityCoverageCorrelationHandler, func() map[string]int64) {
	t.Helper()
	instruments, reader := newZeroRefreshMetrics(t)
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: &countingObsFactLoader{}, Writer: noopCoverageWriter{},
		AssetsProjector: projector, TopologyWriter: topology, Instruments: instruments,
	}
	return handler, func() map[string]int64 { return zeroRefreshOutcomes(t, reader) }
}

// TestObservabilityZeroRefreshGraphFailureRetriesBeforePrune proves a
// transient graph failure on attempt 1 leaves the read-model rows in place,
// so attempt 2 still probes rows, retries the graph retract, and only then
// prunes. Pruning first would make attempt 2 ack skipped_no_prior_rows and
// strand the stale topology.
func TestObservabilityZeroRefreshGraphFailureRetriesBeforePrune(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("neo4j transient")
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2"}
	topology := &eventTopologyWriter{events: &events, errs: []error{boom}}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	if _, err := handler.Handle(context.Background(), zeroRefreshObsIntent()); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if !projector.rows || len(projector.reqs) != 0 {
		t.Fatalf("attempt 1 pruned the read model (rows=%v projects=%d); graph must run first", projector.rows, len(projector.reqs))
	}
	if got := outcomes(); len(got) != 0 {
		t.Fatalf("attempt 1 metrics = %v, want none on error", got)
	}

	result, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil || result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("attempt 2 = %+v, %v; want succeeded", result, err)
	}
	if want := []string{"probe", "topology", "probe", "topology", "project"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if projector.rows || !topology.complete {
		t.Fatalf("after retry rows=%v topology.complete=%v, want pruned and complete retract", projector.rows, topology.complete)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/refreshed": 1}) {
		t.Fatalf("metrics = %v, want one refreshed", got)
	}
}

// TestObservabilityZeroRefreshPruneFailureRetries proves a read-model
// failure after a successful graph retract leaves rows, so attempt 2 reruns
// the idempotent retract and then prunes.
func TestObservabilityZeroRefreshPruneFailureRetries(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("postgres transient")
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2", projectErrs: []error{boom}}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	if _, err := handler.Handle(context.Background(), zeroRefreshObsIntent()); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if !projector.rows {
		t.Fatal("attempt 1 rows pruned despite projector error")
	}
	if got := outcomes(); len(got) != 0 {
		t.Fatalf("attempt 1 metrics = %v, want none on error", got)
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshObsIntent()); err != nil {
		t.Fatalf("attempt 2 error = %v", err)
	}
	if want := []string{"probe", "topology", "project", "probe", "topology", "project"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if projector.rows {
		t.Fatal("rows remain after successful retry")
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/refreshed": 1}) {
		t.Fatalf("metrics = %v, want one refreshed", got)
	}
}

// TestObservabilityZeroRefreshSupersededSkipsGraph proves a zero-refresh
// intent whose generation is no longer active acks superseded before any
// fact load, graph call, or read-model write, and never counts refreshed.
func TestObservabilityZeroRefreshSupersededSkipsGraph(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-3"}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)
	loader := handler.FactLoader.(*countingObsFactLoader)

	result, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSuperseded || result.CanonicalWrites != 0 || result.IntentID != "intent-zero" {
		t.Fatalf("result = %+v, want superseded with 0 writes", result)
	}
	if !reflect.DeepEqual(events, []string{"probe"}) || loader.loads != 0 || !projector.rows {
		t.Fatalf("events=%v loads=%d rows=%v, want probe only", events, loader.loads, projector.rows)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/superseded": 1}) {
		t.Fatalf("metrics = %v, want one superseded", got)
	}
}

// TestObservabilityZeroRefreshProjectSupersededNotRefreshed proves a
// generation superseded between the probe and the write acks superseded and
// never counts refreshed.
func TestObservabilityZeroRefreshProjectSupersededNotRefreshed(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2", superseded: true}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	result, err := handler.Handle(context.Background(), zeroRefreshObsIntent())
	if err != nil || result.Status != reducercontract.ResultStatusSuperseded {
		t.Fatalf("Handle() = %+v, %v; want superseded", result, err)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/superseded": 1}) {
		t.Fatalf("metrics = %v, want one superseded and no refreshed", got)
	}
}

// TestObservabilityFactTriggeredProjectSupersededSkipsGraph proves the
// fact-triggered path returns superseded as soon as the read-model write
// reports it, before any graph write or coverage fact write.
func TestObservabilityFactTriggeredProjectSupersededSkipsGraph(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulAssetsProjector{events: &events, rows: true, superseded: true}
	topology := &eventTopologyWriter{events: &events}
	writer := &countingCoverageWriter{}
	handler := ObservabilityCoverageCorrelationHandler{
		FactLoader: &countingObsFactLoader{}, Writer: writer,
		AssetsProjector: projector, TopologyWriter: topology,
	}
	intent := zeroRefreshObsIntent()
	intent.Payload = map[string]any{"fact_id": "f-1"}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil || result.Status != reducercontract.ResultStatusSuperseded || result.CanonicalWrites != 0 {
		t.Fatalf("Handle() = %+v, %v; want superseded with 0 writes", result, err)
	}
	if !reflect.DeepEqual(events, []string{"project"}) || writer.calls != 0 {
		t.Fatalf("events=%v coverage writes=%d, want project only", events, writer.calls)
	}
}

// countingCoverageWriter counts coverage fact writes.
type countingCoverageWriter struct{ calls int }

func (w *countingCoverageWriter) WriteObservabilityCoverageCorrelations(context.Context, ObservabilityCoverageCorrelationWrite) (ObservabilityCoverageCorrelationWriteResult, error) {
	w.calls++
	return ObservabilityCoverageCorrelationWriteResult{}, nil
}
