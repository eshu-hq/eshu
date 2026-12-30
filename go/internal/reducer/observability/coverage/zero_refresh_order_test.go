// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	obsassets "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage/assets"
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

// zeroRefreshObsAttempt is the zero-refresh intent as the reducer queue
// claims it on the given attempt (attempt_count is 1 on the first claim and
// increments on every counting retry or lease-expiry reclaim).
func zeroRefreshObsAttempt(attempt int) reducercontract.Intent {
	intent := zeroRefreshObsIntent()
	intent.AttemptCount = attempt
	return intent
}

// TestObservabilityZeroRefreshGraphFailureRetriesAfterPrune proves the
// read model prunes FIRST under the advisory-locked active-generation fence,
// and that a transient graph failure after that prune still converges:
// attempt 2 probes no rows but, being a retry, bypasses the
// skipped_no_prior_rows fast exit, reruns the idempotent zero-row prune and
// the topology retract, and counts refreshed exactly once.
func TestObservabilityZeroRefreshGraphFailureRetriesAfterPrune(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("neo4j transient")
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2"}
	topology := &eventTopologyWriter{events: &events, errs: []error{boom}}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	if _, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(1)); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if want := []string{"probe", "project", "topology"}; !reflect.DeepEqual(events, want) || projector.rows {
		t.Fatalf("attempt 1 events=%v rows=%v, want %v and pruned", events, projector.rows, want)
	}
	if got := outcomes(); len(got) != 0 {
		t.Fatalf("attempt 1 metrics = %v, want none on error", got)
	}

	result, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(2))
	if err != nil || result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("attempt 2 = %+v, %v; want succeeded", result, err)
	}
	if want := []string{"probe", "project", "topology", "probe", "project", "topology"}; !reflect.DeepEqual(events, want) {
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
// failure on attempt 1 makes no graph call and leaves rows, so attempt 2
// prunes and then retracts the topology.
func TestObservabilityZeroRefreshPruneFailureRetries(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("postgres transient")
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2", projectErrs: []error{boom}}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	if _, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(1)); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if want := []string{"probe", "project"}; !reflect.DeepEqual(events, want) || !projector.rows {
		t.Fatalf("attempt 1 events=%v rows=%v, want %v and rows kept", events, projector.rows, want)
	}
	if got := outcomes(); len(got) != 0 {
		t.Fatalf("attempt 1 metrics = %v, want none on error", got)
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(2)); err != nil {
		t.Fatalf("attempt 2 error = %v", err)
	}
	if want := []string{"probe", "project", "probe", "project", "topology"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if projector.rows {
		t.Fatal("rows remain after successful retry")
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/refreshed": 1}) {
		t.Fatalf("metrics = %v, want one refreshed", got)
	}
}

// TestObservabilityZeroRefreshCoverageWriteFailureRetries proves a coverage
// writer failure after the prune and the topology retract does not strand
// the retry: attempt 2 probes no rows, bypasses skipped_no_prior_rows, and
// counts refreshed exactly once when the writer succeeds.
func TestObservabilityZeroRefreshCoverageWriteFailureRetries(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("coverage write transient")
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2"}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)
	writer := &countingCoverageWriter{events: &events, errs: []error{boom}}
	handler.Writer = writer

	if _, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(1)); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if got := outcomes(); len(got) != 0 || projector.rows {
		t.Fatalf("attempt 1 metrics=%v rows=%v, want none and pruned", got, projector.rows)
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(2)); err != nil {
		t.Fatalf("attempt 2 error = %v", err)
	}
	want := []string{"probe", "project", "topology", "coverage", "probe", "project", "topology", "coverage"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/refreshed": 1}) {
		t.Fatalf("metrics = %v, want one refreshed and no skipped_no_prior_rows", got)
	}
}

// TestObservabilityZeroRefreshSupersededSkipsGraph proves a zero-refresh
// intent whose generation is no longer active acks superseded before any
// fact load, graph call, or read-model write on the first claim and on a
// retry alike, and never counts refreshed.
func TestObservabilityZeroRefreshSupersededSkipsGraph(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		attempt int
		rows    bool
	}{
		{name: "first attempt with rows", attempt: 1, rows: true},
		{name: "retry with rows", attempt: 2, rows: true},
		{name: "retry after prune", attempt: 2, rows: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var events []string
			projector := &statefulAssetsProjector{events: &events, rows: tc.rows, active: "gen-3"}
			topology := &eventTopologyWriter{events: &events}
			handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)
			loader := handler.FactLoader.(*countingObsFactLoader)

			result, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(tc.attempt))
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if result.Status != reducercontract.ResultStatusSuperseded || result.CanonicalWrites != 0 || result.IntentID != "intent-zero" {
				t.Fatalf("result = %+v, want superseded with 0 writes", result)
			}
			if !reflect.DeepEqual(events, []string{"probe"}) || loader.loads != 0 || projector.rows != tc.rows {
				t.Fatalf("events=%v loads=%d rows=%v, want probe only", events, loader.loads, projector.rows)
			}
			if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"observability_assets/superseded": 1}) {
				t.Fatalf("metrics = %v, want one superseded", got)
			}
		})
	}
}

// TestObservabilityZeroRefreshProjectSupersededNotRefreshed proves a
// generation superseded between the probe and the fenced read-model write
// acks superseded with zero graph calls, so a newer generation's topology
// is never retracted, and never counts refreshed.
func TestObservabilityZeroRefreshProjectSupersededNotRefreshed(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulAssetsProjector{events: &events, rows: true, active: "gen-2", superseded: true}
	topology := &eventTopologyWriter{events: &events}
	handler, outcomes := zeroRefreshOrderHandler(t, projector, topology)

	result, err := handler.Handle(context.Background(), zeroRefreshObsAttempt(1))
	if err != nil || result.Status != reducercontract.ResultStatusSuperseded {
		t.Fatalf("Handle() = %+v, %v; want superseded", result, err)
	}
	if want := []string{"probe", "project"}; !reflect.DeepEqual(events, want) || topology.calls != 0 {
		t.Fatalf("events=%v topology calls=%d, want %v and no graph call", events, topology.calls, want)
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

// countingCoverageWriter counts coverage fact writes, records them into an
// optional shared event log, and fails the leading writes with queued
// errors.
type countingCoverageWriter struct {
	calls  int
	events *[]string
	errs   []error
}

func (w *countingCoverageWriter) WriteObservabilityCoverageCorrelations(context.Context, ObservabilityCoverageCorrelationWrite) (ObservabilityCoverageCorrelationWriteResult, error) {
	w.calls++
	if w.events != nil {
		*w.events = append(*w.events, "coverage")
	}
	if len(w.errs) > 0 {
		err := w.errs[0]
		w.errs = w.errs[1:]
		return ObservabilityCoverageCorrelationWriteResult{}, err
	}
	return ObservabilityCoverageCorrelationWriteResult{}, nil
}
