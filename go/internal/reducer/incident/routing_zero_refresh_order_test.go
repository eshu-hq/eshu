// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	incidentreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/incident/readmodel"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// statefulReadModelProjector models pagerduty_entities_current and
// incidents_current for one scope: ProbeScope answers from rows and active,
// a successful complete empty Project prunes rows, and a failed Project
// leaves them in place.
type statefulReadModelProjector struct {
	events      *[]string
	rows        bool
	active      string
	projectErrs []error
	superseded  bool
}

func (p *statefulReadModelProjector) ProbeScope(_ context.Context, _, generationID string) (incidentreadmodel.ScopeProbe, error) {
	*p.events = append(*p.events, "probe")
	return incidentreadmodel.ScopeProbe{
		HasRows:            p.rows,
		ActiveGenerationID: p.active,
		Superseded:         p.active != "" && p.active != generationID,
	}, nil
}

func (p *statefulReadModelProjector) Project(_ context.Context, req incidentreadmodel.Request) (incidentreadmodel.Result, error) {
	*p.events = append(*p.events, "project")
	if len(p.projectErrs) > 0 {
		err := p.projectErrs[0]
		p.projectErrs = p.projectErrs[1:]
		if err != nil {
			return incidentreadmodel.Result{}, err
		}
	}
	if p.superseded {
		return incidentreadmodel.Result{WriteResult: pgpd.WriteResult{Superseded: true, PruneStatus: pgpd.PruneStatusSuperseded}}, nil
	}
	if req.ReconcileComplete && len(req.Envelopes) == 0 {
		p.rows = false
	}
	return incidentreadmodel.Result{Complete: req.ReconcileComplete}, nil
}

// eventRoutingWriter records routing retract/write and PagerDuty topology
// calls into a shared event log and fails leading retracts or topology
// writes with queued errors.
type eventRoutingWriter struct {
	events      *[]string
	writeErrs   []error
	retractErrs []error
	topologyErr []error
}

func (w *eventRoutingWriter) WriteIncidentRoutingEvidence(context.Context, []map[string]any, string, string, string) error {
	*w.events = append(*w.events, "write")
	return popErr(&w.writeErrs)
}

func (w *eventRoutingWriter) RetractIncidentRoutingEvidence(context.Context, []string, string, string) error {
	*w.events = append(*w.events, "retract")
	return popErr(&w.retractErrs)
}

func (w *eventRoutingWriter) WritePagerDutyTopology(context.Context, []map[string]any, []map[string]any, string, string, string, bool) error {
	*w.events = append(*w.events, "topology")
	return popErr(&w.topologyErr)
}

func popErr(errs *[]error) error {
	if len(*errs) == 0 {
		return nil
	}
	err := (*errs)[0]
	*errs = (*errs)[1:]
	return err
}

func routingOrderHandler(t *testing.T, projector *statefulReadModelProjector, writer *eventRoutingWriter) (IncidentRoutingMaterializationHandler, *countingRoutingLoader, func() map[string]int64) {
	t.Helper()
	instruments, reader := routingZeroRefreshInstruments(t)
	loader := &countingRoutingLoader{}
	handler := IncidentRoutingMaterializationHandler{
		Loader: loader, Writer: writer, ReadModelProjector: projector,
		PriorGenerationCheck: priorGenerationAlways, Instruments: instruments,
	}
	return handler, loader, func() map[string]int64 { return routingZeroRefreshOutcomes(t, reader) }
}

// zeroRefreshRoutingAttempt is the zero-refresh intent as the reducer queue
// claims it on the given attempt (attempt_count is 1 on the first claim and
// increments on every counting retry or lease-expiry reclaim).
func zeroRefreshRoutingAttempt(attempt int) reducercontract.Intent {
	intent := zeroRefreshRoutingIntent()
	intent.AttemptCount = attempt
	return intent
}

// TestIncidentRoutingZeroRefreshGraphFailureRetriesAfterPrune proves the
// read models prune FIRST under the advisory-locked active-generation fence,
// and that a transient graph failure (retract or topology) after that prune
// still converges: attempt 2 probes no rows but, being a retry, bypasses the
// skipped_no_prior_rows fast exit, reruns the idempotent zero-row prune and
// the graph phase, and counts refreshed exactly once.
func TestIncidentRoutingZeroRefreshGraphFailureRetriesAfterPrune(t *testing.T) {
	t.Parallel()

	boom := errors.New("neo4j transient")
	for _, tc := range []struct {
		name   string
		writer func(*[]string) *eventRoutingWriter
		first  []string
	}{
		{name: "retract fails", writer: func(e *[]string) *eventRoutingWriter {
			return &eventRoutingWriter{events: e, retractErrs: []error{boom}}
		}, first: []string{"probe", "project", "retract"}},
		{name: "topology fails", writer: func(e *[]string) *eventRoutingWriter {
			return &eventRoutingWriter{events: e, topologyErr: []error{boom}}
		}, first: []string{"probe", "project", "retract", "topology"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var events []string
			projector := &statefulReadModelProjector{events: &events, rows: true, active: "gen-2"}
			handler, _, outcomes := routingOrderHandler(t, projector, tc.writer(&events))

			if _, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(1)); !errors.Is(err, boom) {
				t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
			}
			if !reflect.DeepEqual(events, tc.first) || projector.rows {
				t.Fatalf("attempt 1 events=%v rows=%v, want %v and pruned", events, projector.rows, tc.first)
			}
			if got := outcomes(); len(got) != 0 {
				t.Fatalf("attempt 1 metrics = %v, want none on error", got)
			}
			result, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(2))
			if err != nil || result.Status != reducercontract.ResultStatusSucceeded {
				t.Fatalf("attempt 2 = %+v, %v; want succeeded", result, err)
			}
			want := append(append([]string{}, tc.first...), "probe", "project", "retract", "topology")
			if !reflect.DeepEqual(events, want) || projector.rows {
				t.Fatalf("events=%v rows=%v, want %v and pruned", events, projector.rows, want)
			}
			if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"pagerduty/refreshed": 1}) {
				t.Fatalf("metrics = %v, want one refreshed", got)
			}
		})
	}
}

// TestIncidentRoutingZeroRefreshPruneFailureRetries proves a read-model
// failure on attempt 1 makes no graph call and leaves rows, so attempt 2
// prunes and then runs the graph phase.
func TestIncidentRoutingZeroRefreshPruneFailureRetries(t *testing.T) {
	t.Parallel()

	var events []string
	boom := errors.New("postgres transient")
	projector := &statefulReadModelProjector{events: &events, rows: true, active: "gen-2", projectErrs: []error{boom}}
	handler, _, outcomes := routingOrderHandler(t, projector, &eventRoutingWriter{events: &events})

	if _, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(1)); !errors.Is(err, boom) {
		t.Fatalf("attempt 1 error = %v, want wrapped %v", err, boom)
	}
	if got := outcomes(); len(got) != 0 || !projector.rows || !reflect.DeepEqual(events, []string{"probe", "project"}) {
		t.Fatalf("attempt 1 metrics=%v rows=%v events=%v, want none, rows kept, probe+project only", got, projector.rows, events)
	}
	if _, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(2)); err != nil {
		t.Fatalf("attempt 2 error = %v", err)
	}
	want := []string{"probe", "project", "probe", "project", "retract", "topology"}
	if !reflect.DeepEqual(events, want) || projector.rows {
		t.Fatalf("events=%v rows=%v, want %v and pruned", events, projector.rows, want)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"pagerduty/refreshed": 1}) {
		t.Fatalf("metrics = %v, want one refreshed", got)
	}
}

// TestIncidentRoutingZeroRefreshSupersededSkipsGraph proves a superseded
// zero-refresh intent acks superseded before any load, retract, topology,
// or read-model write on the first claim and on a retry alike, and never
// counts refreshed.
func TestIncidentRoutingZeroRefreshSupersededSkipsGraph(t *testing.T) {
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
			projector := &statefulReadModelProjector{events: &events, rows: tc.rows, active: "gen-3"}
			handler, loader, outcomes := routingOrderHandler(t, projector, &eventRoutingWriter{events: &events})

			result, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(tc.attempt))
			if err != nil || result.Status != reducercontract.ResultStatusSuperseded || result.CanonicalWrites != 0 || result.IntentID != "intent-zero" {
				t.Fatalf("Handle() = %+v, %v; want superseded with 0 writes", result, err)
			}
			if !reflect.DeepEqual(events, []string{"probe"}) || loader.loads != 0 || projector.rows != tc.rows {
				t.Fatalf("events=%v loads=%d rows=%v, want probe only", events, loader.loads, projector.rows)
			}
			if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"pagerduty/superseded": 1}) {
				t.Fatalf("metrics = %v, want one superseded", got)
			}
		})
	}
}

// TestIncidentRoutingZeroRefreshProjectSupersededNotRefreshed proves a
// generation superseded between the probe and the fenced read-model write
// acks superseded with zero graph calls, so a newer generation's routing
// evidence is never retracted, and never counts refreshed.
func TestIncidentRoutingZeroRefreshProjectSupersededNotRefreshed(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulReadModelProjector{events: &events, rows: true, active: "gen-2", superseded: true}
	handler, _, outcomes := routingOrderHandler(t, projector, &eventRoutingWriter{events: &events})

	result, err := handler.Handle(context.Background(), zeroRefreshRoutingAttempt(1))
	if err != nil || result.Status != reducercontract.ResultStatusSuperseded {
		t.Fatalf("Handle() = %+v, %v; want superseded", result, err)
	}
	if want := []string{"probe", "project"}; !reflect.DeepEqual(events, want) {
		t.Fatalf("events = %v, want %v with no retract or topology", events, want)
	}
	if got := outcomes(); !reflect.DeepEqual(got, map[string]int64{"pagerduty/superseded": 1}) {
		t.Fatalf("metrics = %v, want one superseded and no refreshed", got)
	}
}

// TestIncidentRoutingFactTriggeredProjectSupersededSkipsGraph proves the
// fact-triggered path returns superseded as soon as the read-model write
// reports it, before any retract, routing write, or topology write.
func TestIncidentRoutingFactTriggeredProjectSupersededSkipsGraph(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulReadModelProjector{events: &events, rows: true, superseded: true}
	handler, _, _ := routingOrderHandler(t, projector, &eventRoutingWriter{events: &events})
	intent := zeroRefreshRoutingIntent()
	intent.Payload = map[string]any{"fact_id": "f-1"}

	result, err := handler.Handle(context.Background(), intent)
	if err != nil || result.Status != reducercontract.ResultStatusSuperseded || result.CanonicalWrites != 0 {
		t.Fatalf("Handle() = %+v, %v; want superseded with 0 writes", result, err)
	}
	if !reflect.DeepEqual(events, []string{"project"}) {
		t.Fatalf("events = %v, want project only", events)
	}
}

// TestIncidentRoutingMaterializeGraphWrapsWriteError proves graph write errors
// stay wrapped with %w so downstream retry classification still inspects them.
func TestIncidentRoutingMaterializeGraphWrapsWriteError(t *testing.T) {
	t.Parallel()

	var events []string
	sentinel := errors.New("neo4j write transient")
	writer := &eventRoutingWriter{events: &events, writeErrs: []error{sentinel}}
	handler := IncidentRoutingMaterializationHandler{Writer: writer}

	_, _, err := handler.materializeGraph(
		context.Background(),
		zeroRefreshRoutingAttempt(1),
		nil,
		nil,
		[]map[string]any{{"id": "ev-1"}},
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("materializeGraph() err = %v, want wrapped %v", err, sentinel)
	}
}

// TestIncidentRoutingZeroRefreshGateNonZeroRefreshReturnsFalsePriorRows pins
// that a fact-triggered intent bypasses ProbeScope and reports done=false,
// priorRows=false.
func TestIncidentRoutingZeroRefreshGateNonZeroRefreshReturnsFalsePriorRows(t *testing.T) {
	t.Parallel()

	var events []string
	projector := &statefulReadModelProjector{events: &events, rows: true}
	handler, _, _ := routingOrderHandler(t, projector, &eventRoutingWriter{events: &events})
	intent := zeroRefreshRoutingAttempt(1)
	intent.Payload = map[string]any{"fact_id": "f-1"}

	_, done, priorRows, err := handler.zeroRefreshGate(context.Background(), intent)
	if err != nil || done || priorRows {
		t.Fatalf("zeroRefreshGate() = (done=%v, priorRows=%v, err=%v), want (false, false, nil)", done, priorRows, err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %v, want no probe calls for fact-triggered intent", events)
	}
}
