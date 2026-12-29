// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestInstrumentedDBStampsQuerySummary proves the postgres.query span names
// the read that ran when the caller labeled it.
func TestInstrumentedDBStampsQuerySummary(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	instrumented := &InstrumentedDB{
		Inner:     &instrumentedTestExecQueryer{},
		Tracer:    sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test"),
		StoreName: "status_snapshot",
	}
	ctx := db.WithQuerySummary(context.Background(), "active_work_summary")
	rows, err := instrumented.QueryContext(ctx, "SELECT 1")
	if err != nil {
		t.Fatalf("QueryContext() error = %v", err)
	}
	_ = rows.Close()

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	found := false
	for _, attr := range spans[0].Attributes() {
		if attr.Key == "db.query.summary" && attr.Value.AsString() == "active_work_summary" {
			found = true
		}
	}
	if !found {
		t.Fatalf("postgres.query span attributes = %v, want db.query.summary=active_work_summary", spans[0].Attributes())
	}
}
