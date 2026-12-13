// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// TestRecordSignalsFenceRejectionReason proves the completion log and span
// name why rows were skipped (#12769): a superseded generation, a stale
// fence, or none.
func TestRecordSignalsFenceRejectionReason(t *testing.T) {
	table := pgsupply.TableSecurityScanningAlerts
	for _, tc := range []struct {
		name       string
		result     Result
		wantLevel  string
		wantReason string
	}{
		{"stale fence", Result{WriteResult: pgsupply.WriteResult{Tables: map[string]pgsupply.TableResult{table: {StaleSkipped: 2, Upserted: 1}}}}, "level=WARN", "stale_fence"},
		{"superseded", Result{WriteResult: pgsupply.WriteResult{Superseded: true, Tables: map[string]pgsupply.TableResult{table: {StaleSkipped: 2}}}}, "level=INFO", "superseded_generation"},
		{"none", Result{WriteResult: pgsupply.WriteResult{Tables: map[string]pgsupply.TableResult{table: {Upserted: 3}}}}, "level=INFO", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, nil)
			})
			recorder := tracetest.NewSpanRecorder()
			ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test").Start(context.Background(), "projection")
			(&Projector{}).record(ctx, "scanning_alerts", "scope-1", "gen-1", []string{table}, tc.result, 0)
			span.End()
			if out := buf.String(); !strings.Contains(out, tc.wantLevel) || !strings.Contains(out, "fence_rejection_reason="+tc.wantReason) {
				t.Fatalf("completion log = %q, want %s and reason %s", out, tc.wantLevel, tc.wantReason)
			}
			attrs := map[string]any{}
			for _, kv := range recorder.Ended()[0].Attributes() {
				attrs[string(kv.Key)] = kv.Value.AsInterface()
			}
			if attrs["supply_chain.fence_rejection_reason"] != tc.wantReason ||
				attrs["supply_chain.stale_skipped"] != tc.result.Tables[table].StaleSkipped {
				t.Fatalf("span attributes = %v", attrs)
			}
		})
	}
}
