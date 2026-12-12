// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// counterByAttrs sums one int64 counter's data points matching every key/value
// pair in wantAttrs.
func counterByAttrs(t *testing.T, reader *sdkmetric.ManualReader, name string, wantAttrs map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				matched := true
				for k, v := range wantAttrs {
					got, ok := point.Attributes.Value(attribute.Key(k))
					if !ok || got.AsString() != v {
						matched = false
						break
					}
				}
				if matched {
					total += point.Value
				}
			}
		}
	}
	return total
}

// TestReducerQueueFailParkDeadlockRetryTelemetry verifies both the nil-safe
// telemetry guards and the emitted phase + failure_class=deadlock attributes
// on eshu_dp_reducer_waiting_park_deadlock_retries_total during 40P01 retries.
func TestReducerQueueFailParkDeadlockRetryTelemetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

	t.Run("nil instruments does not panic on deadlock retry", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			rec        *atomicParkRecordingDB
			wantBegins int
			wantChecks int
		}{
			{
				name:       "park transaction phase",
				rec:        &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}},
				wantBegins: 2,
				wantChecks: 1,
			},
			{
				name:       "recheck phase",
				rec:        &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}},
				wantBegins: 1,
				wantChecks: 2,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				q := newParkDeadlockQueue(tc.rec, nil, now)
				if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
					t.Fatalf("Fail() with nil Instruments error = %v, want nil", err)
				}
				if got := countParkSteps(tc.rec, "pool", "begin", ""); got != tc.wantBegins {
					t.Fatalf("begins = %d, want %d", got, tc.wantBegins)
				}
				if got := countParkSteps(tc.rec, "pool", "query", waitingSatisfiedQuery); got != tc.wantChecks {
					t.Fatalf("pool satisfaction queries = %d, want %d", got, tc.wantChecks)
				}
			})
		}
	})

	t.Run("non-nil instruments with nil deadlock counter does not panic", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			rec        *atomicParkRecordingDB
			wantBegins int
			wantChecks int
		}{
			{
				name:       "park transaction phase",
				rec:        &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}},
				wantBegins: 2,
				wantChecks: 1,
			},
			{
				name:       "recheck phase",
				rec:        &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}},
				wantBegins: 1,
				wantChecks: 2,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				q := newParkDeadlockQueue(tc.rec, &telemetry.Instruments{}, now)
				if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
					t.Fatalf("Fail() with empty Instruments error = %v, want nil", err)
				}
				if got := countParkSteps(tc.rec, "pool", "begin", ""); got != tc.wantBegins {
					t.Fatalf("begins = %d, want %d", got, tc.wantBegins)
				}
				if got := countParkSteps(tc.rec, "pool", "query", waitingSatisfiedQuery); got != tc.wantChecks {
					t.Fatalf("pool satisfaction queries = %d, want %d", got, tc.wantChecks)
				}
			})
		}
	})

	t.Run("records phase and failure_class=deadlock when instruments are configured", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			rec        *atomicParkRecordingDB
			wantPhase  string
			otherPhase string
		}{
			{
				name:       "park transaction phase",
				rec:        &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}},
				wantPhase:  parkDeadlockPhaseTransaction,
				otherPhase: parkDeadlockPhaseRecheck,
			},
			{
				name:       "recheck phase",
				rec:        &atomicParkRecordingDB{queryErrors: []error{nil, parkDeadlockErr()}},
				wantPhase:  parkDeadlockPhaseRecheck,
				otherPhase: parkDeadlockPhaseTransaction,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				instruments, reader := newParkDeadlockInstruments(t, "park-deadlock-telemetry-"+tc.wantPhase)
				q := newParkDeadlockQueue(tc.rec, instruments, now)
				if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
					t.Fatalf("Fail() error = %v, want nil", err)
				}
				got := counterByAttrs(t, reader, "eshu_dp_reducer_waiting_park_deadlock_retries_total", map[string]string{
					telemetry.MetricDimensionPhase:        tc.wantPhase,
					telemetry.MetricDimensionFailureClass: "deadlock",
				})
				if got != 1 {
					t.Fatalf("deadlock retries{phase=%s,failure_class=deadlock} = %d, want 1", tc.wantPhase, got)
				}
				other := counterByAttrs(t, reader, "eshu_dp_reducer_waiting_park_deadlock_retries_total", map[string]string{
					telemetry.MetricDimensionPhase:        tc.otherPhase,
					telemetry.MetricDimensionFailureClass: "deadlock",
				})
				if other != 0 {
					t.Fatalf("deadlock retries{phase=%s,failure_class=deadlock} = %d, want 0", tc.otherPhase, other)
				}
			})
		}
	})
}

// TestReducerQueueFailParkRetrySurgeTelemetry verifies recordRetryOutcome
// emits eshu_dp_reducer_retry_surge_total once per committed park with the
// failure_class attribute, stays zero when no commit sticks, and never panics
// when Instruments or ReducerRetrySurge is nil.
func TestReducerQueueFailParkRetrySurgeTelemetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 12, 5, 0, 0, 0, time.UTC)

	t.Run("committed park increments retry surge once with failure_class", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name             string
			rec              *atomicParkRecordingDB
			intent           reducercontract.Intent
			cause            error
			wantFailureClass string
			wantSteps        int
		}{
			{
				name:             "direct atomic park commit",
				rec:              &atomicParkRecordingDB{},
				intent:           parkDeadlockIntent(),
				cause:            parkDeadlockCause(),
				wantFailureClass: reducercontract.GenerationActivationNotReadyFailureClass,
				wantSteps:        5,
			},
			{
				name:             "commit after one 40P01 deadlock retry",
				rec:              &atomicParkRecordingDB{execErrors: []error{parkDeadlockErr()}},
				intent:           parkDeadlockIntent(),
				cause:            parkDeadlockCause(),
				wantFailureClass: reducercontract.GenerationActivationNotReadyFailureClass,
				wantSteps:        9,
			},
			{
				name: "54000 fallback commits retry without wait row or recheck",
				rec:  &atomicParkRecordingDB{execErrors: []error{&pgconn.PgError{Code: "54000", Message: "btree limit"}}},
				intent: reducercontract.Intent{
					IntentID: "wi-54000-surge", ScopeID: "scope-1", GenerationID: "gen-2",
					Domain: reducer.DomainWorkloadMaterialization, AttemptCount: 1,
				},
				cause:            narrowCapCause{blocking: []string{"scope-a"}},
				wantFailureClass: narrowCapCause{}.FailureClass(),
				wantSteps:        5,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				instruments, reader := newParkDeadlockInstruments(t, "park-retry-surge-"+tc.name)
				q := newParkDeadlockQueue(tc.rec, instruments, now)
				if err := q.Fail(context.Background(), tc.intent, tc.cause); err != nil {
					t.Fatalf("Fail() error = %v, want nil", err)
				}
				if len(tc.rec.steps) != tc.wantSteps {
					t.Fatalf("steps = %d (%+v), want %d", len(tc.rec.steps), tc.rec.steps, tc.wantSteps)
				}
				got := counterByAttrs(t, reader, "eshu_dp_reducer_retry_surge_total", map[string]string{
					telemetry.MetricDimensionFailureClass: tc.wantFailureClass,
				})
				if got != 1 {
					t.Fatalf("eshu_dp_reducer_retry_surge_total{failure_class=%s} = %d, want 1", tc.wantFailureClass, got)
				}
			})
		}
	})

	t.Run("claim lost does not increment retry surge", func(t *testing.T) {
		t.Parallel()
		instruments, reader := newParkDeadlockInstruments(t, "park-retry-surge-claim-lost")
		rec := &atomicParkRecordingDB{retryMatchRows: []int64{0}}
		q := newParkDeadlockQueue(rec, instruments, now)
		err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause())
		if !errors.Is(err, ErrReducerClaimRejected) {
			t.Fatalf("Fail() error = %v, want %v", err, ErrReducerClaimRejected)
		}
		got := counterByAttrs(t, reader, "eshu_dp_reducer_retry_surge_total", map[string]string{
			telemetry.MetricDimensionFailureClass: reducercontract.GenerationActivationNotReadyFailureClass,
		})
		if got != 0 {
			t.Fatalf("eshu_dp_reducer_retry_surge_total on claim lost = %d, want 0", got)
		}
	})

	t.Run("nil instruments or nil retry surge counter does not panic", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			instruments *telemetry.Instruments
		}{
			{name: "nil instruments", instruments: nil},
			{name: "non-nil instruments with nil ReducerRetrySurge", instruments: &telemetry.Instruments{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				rec := &atomicParkRecordingDB{}
				q := newParkDeadlockQueue(rec, tc.instruments, now)
				if err := q.Fail(context.Background(), parkDeadlockIntent(), parkDeadlockCause()); err != nil {
					t.Fatalf("Fail() error = %v, want nil", err)
				}
				if got := countParkSteps(rec, "tx", "commit", ""); got != 1 {
					t.Fatalf("commits = %d, want 1", got)
				}
			})
		}
	})
}
