// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReducerQueueFailParkContextCanceledMidTransaction proves a context
// cancellation that surfaces from the in-transaction retry UPDATE (as the
// pgx driver reports it) rolls the transaction back, wraps
// context.Canceled, and records no requeue or key-bounded metrics.
func TestReducerQueueFailParkContextCanceledMidTransaction(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("ctx-cancel"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	rec := &atomicParkRecordingDB{queryErrors: []error{context.Canceled}}
	q := newAtomicParkTestQueue(rec, instruments, now)
	intent := reducercontract.Intent{
		IntentID: "wi-ctx-cancel", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: reducer.DomainSQLRelationshipMaterialization, AttemptCount: 1,
	}
	cause := reducercontract.GenerationNotYetActiveError{ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = q.Fail(ctx, intent, cause)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Fail() error = %v, want wrapped context.Canceled", err)
	}
	if len(rec.steps) != 3 || rec.steps[2].op != "rollback" {
		t.Fatalf("steps = %+v, want [begin, tx retry update, rollback]", rec.steps)
	}
	if got := counterByAttr(t, reader, "eshu_dp_reducer_requeue_total", telemetry.MetricDimensionReason, string(telemetry.RequeueReasonReadinessWait)); got != 0 {
		t.Fatalf("readiness_wait requeue count on cancel = %d, want 0", got)
	}
	if got := keyBoundedCounts(t, reader); len(got) != 0 {
		t.Fatalf("key bounded counts on cancel = %v, want none", got)
	}
}
