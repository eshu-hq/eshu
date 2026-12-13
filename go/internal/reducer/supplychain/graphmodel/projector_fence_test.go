// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// captureLogs routes the default slog logger to a buffer for one test.
func captureLogs(t *testing.T) *testlogging.Buffer {
	t.Helper()
	return testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
	})
}

func fenceRejectedTotal(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_graph_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if outcome, _ := point.Attributes.Value(telemetry.MetricDimensionOutcome); outcome.AsString() == telemetry.SupplyChainGraphOutcomeFenceRejected {
					total += point.Value
				}
			}
		}
	}
	return total
}

// TestProjectorSignalsFenceRejections proves a write the stored fence
// rejected is visible on the metric, the span, and a WARN completion log
// (#12769), and that a clean write reports reason none at INFO.
func TestProjectorSignalsFenceRejections(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rejected   int
		wantLevel  string
		wantReason string
	}{
		{"rejected", 3, "level=WARN", "fence_rejection_reason=stale_fence"},
		{"clean", 0, "level=INFO", "fence_rejection_reason=none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLogs(t)
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatal(err)
			}
			recorder := tracetest.NewSpanRecorder()
			ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test").Start(context.Background(), "projection")
			writer := &recordingWriter{stats: WriteStats{FenceRejected: tc.rejected}}
			if _, err := NewProjector(writer, inst).ProjectCICD(ctx, CICDInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{ciRun("1", "repo", 1)}}); err != nil {
				t.Fatal(err)
			}
			span.End()

			if got := fenceRejectedTotal(t, reader); got != int64(tc.rejected) {
				t.Fatalf("fence_rejected metric = %d, want %d", got, tc.rejected)
			}
			if out := logs.String(); !strings.Contains(out, tc.wantLevel) || !strings.Contains(out, tc.wantReason) ||
				!strings.Contains(out, "fence_rejected=") {
				t.Fatalf("completion log = %q, want %s and %s", out, tc.wantLevel, tc.wantReason)
			}
			attrs := map[string]any{}
			for _, kv := range recorder.Ended()[0].Attributes() {
				attrs[string(kv.Key)] = kv.Value.AsInterface()
			}
			if attrs["supply_chain.fence_rejected"] != int64(tc.rejected) ||
				attrs["supply_chain.fence_rejection_reason"] != strings.TrimPrefix(tc.wantReason, "fence_rejection_reason=") {
				t.Fatalf("span attributes = %v", attrs)
			}
		})
	}
}
