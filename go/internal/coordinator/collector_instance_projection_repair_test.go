// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// projectionRepairStore is a fakeStore that also repairs the #11715
// collector_instances projection.
type projectionRepairStore struct {
	fakeStore
	calls        int
	reconciledAt int
	result       workflow.CollectorInstanceProjectionRepair
	err          error
}

func (s *projectionRepairStore) RepairCollectorInstanceProjections(context.Context) (workflow.CollectorInstanceProjectionRepair, error) {
	s.calls++
	s.reconciledAt = len(s.observed)
	return s.result, s.err
}

func projectionRepairService(store Store, logs *bytes.Buffer) Service {
	return Service{
		Store:  store,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
}

func TestRunReconcileRepairsProjectionAfterReconcile(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Repaired: 2}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if store.calls != 1 || store.reconciledAt != 1 {
		t.Fatalf("repair calls = %d after %d reconciles, want one repair after the reconcile", store.calls, store.reconciledAt)
	}
	if strings.Contains(logs.String(), "not current") {
		t.Fatalf("logs = %q, want no warning when every row is current", logs.String())
	}
}

func TestRunReconcileWarnsWhenProjectionRowsStayNotCurrent(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Raced: 1, Suppressed: 2, NotCurrent: 1}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if !strings.Contains(logs.String(), "level=WARN") ||
		!strings.Contains(logs.String(), "collector instance projection rows still not current") ||
		!strings.Contains(logs.String(), "not_current_rows=1") || !strings.Contains(logs.String(), "suppressed_rows=2") {
		t.Fatalf("logs = %q, want the not-current warning with its counts", logs.String())
	}
}

// TestRunReconcileSuppressedRowsWithoutBacklogDoNotWarn pins that a fenced row
// the reader never refuses (disabled or deactivated) is not an operator
// warning: only NotCurrent, the refused backlog, raises one.
func TestRunReconcileSuppressedRowsWithoutBacklogDoNotWarn(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Raced: 1, Suppressed: 3}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("logs = %q, want no warning when no refused row is left", logs.String())
	}
}

// TestRunReconcileWarnsWhenAcknowledgedDisabledRowsStayNotCurrent pins the
// #11755 signal: a disabled or deactivated row the satellite acknowledgements
// reader still refuses raises a truthful Warn even when no enabled row is
// left (NotCurrent == 0), and names the owner-role remediation.
func TestRunReconcileWarnsWhenAcknowledgedDisabledRowsStayNotCurrent(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Suppressed: 2, AckedDisabledNotCurrent: 1}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	for _, want := range []string{
		"level=WARN", "acknowledged disabled collector instance projection rows still not current",
		"acked_disabled_not_current_rows=1", "not_current_rows=0", "suppressed_rows=2", "bootstrap-data-plane",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs = %q, want %q", logs.String(), want)
		}
	}
}

// TestRunReconcileRefusedBacklogWarnCarriesAcknowledgedDisabledCount pins that
// the existing not-current Warn also reports the #11755 count when both are
// raised.
func TestRunReconcileRefusedBacklogWarnCarriesAcknowledgedDisabledCount(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Suppressed: 3, NotCurrent: 2, AckedDisabledNotCurrent: 1}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if !strings.Contains(logs.String(), "collector instance projection rows still not current") ||
		!strings.Contains(logs.String(), "not_current_rows=2") || !strings.Contains(logs.String(), "acked_disabled_not_current_rows=1") {
		t.Fatalf("logs = %q, want the not-current warning with the acknowledged disabled count", logs.String())
	}
}

// TestRepairCollectorInstanceProjectionsShutdownLogsInfo pins that a pass the
// coordinator's own shutdown interrupts logs at Info, not as a repair failure.
func TestRepairCollectorInstanceProjectionsShutdownLogsInfo(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := &projectionRepairStore{err: fmt.Errorf("list rows not current: %w", context.Canceled)}
	var logs bytes.Buffer
	projectionRepairService(store, &logs).repairCollectorInstanceProjections(ctx)
	if strings.Contains(logs.String(), "level=WARN") || strings.Contains(logs.String(), "repair failed") {
		t.Fatalf("logs = %q, want no failure warning on shutdown", logs.String())
	}
	if !strings.Contains(logs.String(), "level=INFO") || !strings.Contains(logs.String(), "collector instance projection repair canceled") {
		t.Fatalf("logs = %q, want the canceled pass logged at Info", logs.String())
	}
}

// TestRepairCollectorInstanceProjectionsCanceledErrorOnLiveContextWarns pins
// that the error alone does not decide: a context.Canceled the pass context
// did not produce is still a repair failure.
func TestRepairCollectorInstanceProjectionsCanceledErrorOnLiveContextWarns(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{err: fmt.Errorf("driver: %w", context.Canceled)}
	var logs bytes.Buffer
	projectionRepairService(store, &logs).repairCollectorInstanceProjections(context.Background())
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "collector instance projection repair failed") {
		t.Fatalf("logs = %q, want the repair failure warning", logs.String())
	}
}

// TestRepairCollectorInstanceProjectionsRecordsOneSpan pins the pass span: its
// name, the count attributes, the closed outcome, and RecordError only for a
// real failure. It swaps the global tracer provider, so it does not run in
// parallel.
func TestRepairCollectorInstanceProjectionsRecordsOneSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	defer otel.SetTracerProvider(previous)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name    string
		ctx     context.Context
		store   *projectionRepairStore
		outcome string
		failed  bool
	}{
		{
			name: "success", ctx: context.Background(), outcome: "success",
			store: &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Repaired: 4, Raced: 1, Suppressed: 2, NotCurrent: 2, AckedDisabledNotCurrent: 3}},
		},
		{
			name: "error", ctx: context.Background(), outcome: "error", failed: true,
			store: &projectionRepairStore{err: errors.New("connection reset")},
		},
		{
			name: "canceled", ctx: canceled, outcome: "canceled",
			store: &projectionRepairStore{err: fmt.Errorf("driver: %w", context.Canceled)},
		},
	}
	for _, tc := range cases {
		var logs bytes.Buffer
		projectionRepairService(tc.store, &logs).repairCollectorInstanceProjections(tc.ctx)
	}
	spans := recorder.Ended()
	if len(spans) != len(cases) {
		t.Fatalf("ended spans = %d, want one per pass", len(spans))
	}
	for i, tc := range cases {
		span := spans[i]
		if span.Name() != contract.SpanCollectorInstanceProjectionRepair {
			t.Fatalf("%s: span name = %q, want %q", tc.name, span.Name(), contract.SpanCollectorInstanceProjectionRepair)
		}
		attrs := map[attribute.Key]attribute.Value{}
		for _, kv := range span.Attributes() {
			attrs[kv.Key] = kv.Value
		}
		if got := attrs["collector_instance_projection.outcome"].AsString(); got != tc.outcome {
			t.Fatalf("%s: outcome attribute = %q, want %q", tc.name, got, tc.outcome)
		}
		if failed := span.Status().Code == codes.Error; failed != tc.failed || (len(span.Events()) > 0) != tc.failed {
			t.Fatalf("%s: status = %v with %d events, want error recorded = %t", tc.name, span.Status(), len(span.Events()), tc.failed)
		}
	}
	success := map[attribute.Key]int64{}
	for _, kv := range spans[0].Attributes() {
		if kv.Value.Type() == attribute.INT64 {
			success[kv.Key] = kv.Value.AsInt64()
		}
	}
	if success["collector_instance_projection.repaired"] != 4 || success["collector_instance_projection.raced"] != 1 ||
		success["collector_instance_projection.suppressed"] != 2 || success["collector_instance_projection.not_current"] != 2 ||
		success["collector_instance_projection.acked_disabled_not_current"] != 3 {
		t.Fatalf("success span counts = %v, want repaired=4 raced=1 suppressed=2 not_current=2 acked_disabled_not_current=3", success)
	}
}

func TestRunReconcileRepairErrorDoesNotFailTheTick(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{err: errors.New("connection reset")}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v, want a repair failure to leave the tick running", err)
	}
	if !strings.Contains(logs.String(), "collector instance projection repair failed") {
		t.Fatalf("logs = %q, want the repair failure logged", logs.String())
	}
}

func TestRunReconcileSkipsRepairWhenReconcileFails(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{fakeStore: fakeStore{reconcileErr: errors.New("boom")}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err == nil {
		t.Fatal("runReconcile() error = nil, want the reconcile error")
	}
	if store.calls != 0 {
		t.Fatalf("repair calls = %d, want none after a failed reconcile", store.calls)
	}
}

func TestRunReconcileWithoutRepairerStillReconciles(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if len(store.observed) != 1 {
		t.Fatalf("reconcile calls = %d, want 1", len(store.observed))
	}
}
