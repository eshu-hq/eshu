// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentsearch

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

func newTelemetryHarness(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader, *tracetest.SpanRecorder, *sdktrace.TracerProvider) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	return instruments, reader, recorder, tracerProvider
}

func collect(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	return rm
}

func findMetric(rm metricdata.ResourceMetrics, name string) (metricdata.Metrics, bool) {
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == name {
				return m, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

func runsByOutcome(t *testing.T, rm metricdata.ResourceMetrics) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	m, ok := findMetric(rm, "eshu_dp_content_search_index_finalize_runs_total")
	if !ok {
		return out
	}
	sum, ok := m.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("runs_total data = %T, want Sum[int64]", m.Data)
	}
	for _, point := range sum.DataPoints {
		value, _ := point.Attributes.Value("outcome")
		out[value.AsString()] += point.Value
	}
	return out
}

func TestFinalizerEmitsRunsDurationLastSuccessAndOneSpanPerAttempt(t *testing.T) {
	t.Parallel()

	instruments, reader, recorder, tracerProvider := newTelemetryHarness(t)
	var logs bytes.Buffer
	database := &fakeDatabase{}
	database.set(true, stateReady)
	database.setDrain(drainedWithContent)
	build := &fakeBuild{database: database, outcome: postgres.ContentSearchIndexTryBuilt}
	f := newTestFinalizer(database, build, nil, Options{
		Instruments: instruments,
		Tracer:      tracerProvider.Tracer("test"),
		Logger:      slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})

	tickN(t, f, 3)
	if got := runsByOutcome(t, collect(t, reader)); len(got) != 0 {
		t.Fatalf("ready polls counted runs %v, want none", got)
	}
	if spans := recorder.Ended(); len(spans) != 0 {
		t.Fatalf("ready polls ended %d spans, want 0", len(spans))
	}

	database.set(true, stateNotBuilt)
	tickN(t, f, 2)
	rm := collect(t, reader)
	if got := runsByOutcome(t, rm); got["success"] != 1 || len(got) != 1 {
		t.Fatalf("runs by outcome = %v, want success=1 only", got)
	}
	duration, ok := findMetric(rm, "eshu_dp_content_search_index_finalize_duration_seconds")
	if !ok {
		t.Fatal("duration histogram not recorded")
	}
	histogram, ok := duration.Data.(metricdata.Histogram[float64])
	if !ok || len(histogram.DataPoints) != 1 || histogram.DataPoints[0].Count != 1 {
		t.Fatalf("duration histogram = %+v, want one observation", duration.Data)
	}
	lastSuccess, ok := findMetric(rm, "eshu_dp_content_search_index_finalize_last_success_unixtime")
	if !ok {
		t.Fatal("last success gauge not recorded")
	}
	gauge, ok := lastSuccess.Data.(metricdata.Gauge[int64])
	if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value <= 0 {
		t.Fatalf("last success gauge = %+v, want a positive unix second", lastSuccess.Data)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != contract.SpanContentSearchIndexFinalize {
		t.Fatalf("spans = %d (first %v), want exactly one %q", len(spans), spanNames(spans), contract.SpanContentSearchIndexFinalize)
	}
	for _, event := range []string{"content_search_index_finalize.started", "content_search_index_finalize.completed", "content_search_index_finalize.waiting"} {
		if !strings.Contains(logs.String(), `"event_name":"`+event+`"`) {
			t.Fatalf("logs lack event_name %q:\n%s", event, logs.String())
		}
	}
}

func TestFinalizerCountsSkippedAndErrorOutcomes(t *testing.T) {
	t.Parallel()

	instruments, reader, recorder, tracerProvider := newTelemetryHarness(t)
	var logs bytes.Buffer
	database := &fakeDatabase{}
	database.set(true, stateNotBuilt)
	database.setDrain(drainedWithContent)
	gate := &fakeGate{reason: "index_build"}
	build := &fakeBuild{database: database, err: errors.New("boom")}
	f := newTestFinalizer(database, build, gate, Options{
		Instruments: instruments,
		Tracer:      tracerProvider.Tracer("test"),
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	})
	tickN(t, f, 2)
	gate.mu.Lock()
	gate.reason = ""
	gate.mu.Unlock()
	tickN(t, f, 1)

	got := runsByOutcome(t, collect(t, reader))
	if got["skipped"] != 1 || got["error"] != 1 || got["success"] != 0 {
		t.Fatalf("runs by outcome = %v, want skipped=1 error=1", got)
	}
	if spans := recorder.Ended(); len(spans) != 1 {
		t.Fatalf("spans = %d, want one span for the one build attempt (the paused poll never builds)", len(spans))
	}
	for _, event := range []string{"content_search_index_finalize.skipped", "content_search_index_finalize.failed"} {
		if !strings.Contains(logs.String(), `"event_name":"`+event+`"`) {
			t.Fatalf("logs lack event_name %q:\n%s", event, logs.String())
		}
	}
	if !strings.Contains(logs.String(), `"failure_class":"content_search_index_finalize_failed"`) {
		t.Fatalf("failure log lacks failure_class:\n%s", logs.String())
	}
}

func spanNames(spans []sdktrace.ReadOnlySpan) []string {
	names := make([]string, 0, len(spans))
	for _, span := range spans {
		names = append(names, span.Name())
	}
	return names
}
