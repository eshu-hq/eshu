// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// instrumentedTestBatcher is an inner handle that sends locked write batches
// and answers each with result and err.
type instrumentedTestBatcher struct {
	instrumentedTestExecQueryer
	result db.LockedWriteResult
	err    error
}

func (f *instrumentedTestBatcher) ExecLockedWriteBatch(context.Context, db.LockedWriteBatch) (db.LockedWriteResult, error) {
	return f.result, f.err
}

// TestPartitionLeaseBatchesEmitOneSpanAndOneObservation pins the claim and
// release telemetry (#12568): each batch is one postgres.exec span carrying a
// bounded db.query.summary and the server-measured domain lock wait, and one
// eshu_dp_postgres_query_duration_seconds observation (operation=write) that
// covers the batch through COMMIT. A failed batch still records both, with an
// error status on the span; its lock wait is set only once the lock was
// granted.
func TestPartitionLeaseBatchesEmitOneSpanAndOneObservation(t *testing.T) {
	t.Parallel()

	claim := func(store *intentsstore.SharedIntentStore) error {
		_, err := store.ClaimPartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1", time.Minute)
		return err
	}
	release := func(store *intentsstore.SharedIntentStore) error {
		return store.ReleasePartitionLease(context.Background(), "repo_dependency", 0, 4, "worker-1")
	}
	batchErr := errors.New("connection reset")
	for _, tc := range []struct {
		name        string
		run         func(*intentsstore.SharedIntentStore) error
		inner       *instrumentedTestBatcher
		wantSummary string
		wantWait    bool
		wantErr     bool
	}{
		{
			name:        "claim",
			run:         claim,
			inner:       &instrumentedTestBatcher{result: db.LockedWriteResult{LockGranted: true, LockWaitSeconds: 0.25, RowsAffected: 1}},
			wantSummary: "shared_partition_lease_claim",
			wantWait:    true,
		},
		{
			name:        "release",
			run:         release,
			inner:       &instrumentedTestBatcher{result: db.LockedWriteResult{LockGranted: true, LockWaitSeconds: 0.25}},
			wantSummary: "shared_partition_lease_release",
			wantWait:    true,
		},
		{
			name:        "claim fails after the lock",
			run:         claim,
			inner:       &instrumentedTestBatcher{result: db.LockedWriteResult{LockGranted: true, LockWaitSeconds: 0.25}, err: batchErr},
			wantSummary: "shared_partition_lease_claim",
			wantWait:    true,
			wantErr:     true,
		},
		{
			name:        "release fails before the lock",
			run:         release,
			inner:       &instrumentedTestBatcher{err: batchErr},
			wantSummary: "shared_partition_lease_release",
			wantErr:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			reader := metric.NewManualReader()
			instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			store := intentsstore.NewSharedIntentStore(&InstrumentedDB{
				Inner:       tc.inner,
				Tracer:      provider.Tracer("test"),
				Instruments: instruments,
				StoreName:   "reducer",
			})
			if err := tc.run(store); (err != nil) != tc.wantErr {
				t.Fatalf("%s error = %v, want error %t", tc.name, err, tc.wantErr)
			}

			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("%s emitted %d spans, want 1", tc.name, len(spans))
			}
			span := spans[0]
			if span.Name() != telemetry.SpanPostgresExec {
				t.Fatalf("span name = %q, want %q", span.Name(), telemetry.SpanPostgresExec)
			}
			attrs := map[attribute.Key]attribute.Value{}
			for _, attr := range span.Attributes() {
				attrs[attr.Key] = attr.Value
			}
			if got := attrs["db.query.summary"].AsString(); got != tc.wantSummary {
				t.Fatalf("db.query.summary = %q, want %q", got, tc.wantSummary)
			}
			if got := attrs["db.operation"].AsString(); got != "exec" {
				t.Fatalf("db.operation = %q, want exec", got)
			}
			wait, ok := attrs[lockWaitSecondsAttribute]
			if ok != tc.wantWait {
				t.Fatalf("%s present = %t, want %t", lockWaitSecondsAttribute, ok, tc.wantWait)
			}
			if ok && wait.AsFloat64() != 0.25 {
				t.Fatalf("%s = %v, want 0.25", lockWaitSecondsAttribute, wait.AsFloat64())
			}
			if wantCode := map[bool]codes.Code{false: codes.Unset, true: codes.Error}[tc.wantErr]; span.Status().Code != wantCode {
				t.Fatalf("span status = %v, want %v", span.Status().Code, wantCode)
			}

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("Collect() error = %v", err)
			}
			var observations uint64
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != "eshu_dp_postgres_query_duration_seconds" {
						continue
					}
					for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
						if op, _ := dp.Attributes.Value("operation"); op.AsString() != "write" {
							t.Fatalf("observation operation = %q, want write", op.AsString())
						}
						observations += dp.Count
					}
				}
			}
			if observations != 1 {
				t.Fatalf("eshu_dp_postgres_query_duration_seconds observations = %d, want 1", observations)
			}
		})
	}
}
