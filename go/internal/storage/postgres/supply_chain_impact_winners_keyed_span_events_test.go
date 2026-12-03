// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// shardPhaseFakeTx wraps phaseFakeTx with the shard-scoped queries issued by
// ResweepWinnersKeyedShard and runKeyedShard (#11940), so K=16 phase span-event
// tests exercise the real sharded production path.
type shardPhaseFakeTx struct {
	*phaseFakeTx
	failErr error
}

func (tx *shardPhaseFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if tx.failOn == query && tx.failErr != nil {
		time.Sleep(tx.delay[query])
		return nil, tx.failErr
	}
	if err := tx.step(query); err != nil {
		return nil, err
	}
	switch query {
	case tryClaimSupplyChainImpactWinnersShardSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{tx.claimed}}, nil
	case selectWinnersStagingShardFactBoundSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{int64(2), int64(1), int64(7)}}, nil
	case collapseWinnersStagingShardFactSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{int64(2), int64(2)}}, nil
	case selectWinnersGlobalWatermarkSQL, selectWinnersShardWatermarkSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{phaseFakeCommitted}}, nil
	case selectWinnersShardResidualSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{int64(0), nil, int64(0), nil, nil, nil, int64(0), nil}}, nil
	case stampWinnersShardWatermarkSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{nil}}, nil
	case deleteWinnersKeyedAppliedDirtyShardSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{telemetry.SupplyChainImpactWinnersSourceActivation, tx.consumed}}, nil
	case applyWinnersKeyedShardSQL:
		tx.queries = append(tx.queries, query)
		return &phaseFakeRows{row: []any{int64(1), int64(0), int64(0), int64(0), int64(1), nil}}, nil
	}
	return tx.phaseFakeTx.QueryContext(ctx, query, args...)
}

// shardPhaseFakeDB answers the two non-transaction pre-checks issued by
// ResweepWinnersKeyedShard (cutover probe and scope-fanout probe) as steady
// state false, and hands tx to Begin.
type shardPhaseFakeDB struct {
	tx *shardPhaseFakeTx
}

func (shardPhaseFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch query {
	case needsWinnersShardCutoverSQL, hasWinnersStagingScopeMarksSQL:
		return &phaseFakeRows{row: []any{false}}, nil
	}
	return nil, errors.New("unexpected non-tx shard query: " + query)
}

func (d shardPhaseFakeDB) Begin(context.Context) (db.Transaction, error) {
	return d.tx, nil
}

type recordedPhaseEvent struct {
	phase      string
	duration   float64
	outcome    string
	errorClass string
	hasErrCls  bool
	attrCount  int
}

func recordTickSpanEvents(t *testing.T, run func(ctx context.Context)) []recordedPhaseEvent {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	ctx, span := tp.Tracer("test").Start(context.Background(), telemetry.SpanSupplyChainImpactWinnersResweep)
	run(ctx)
	span.End()

	ended := recorder.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(ended))
	}
	var out []recordedPhaseEvent
	for _, ev := range ended[0].Events() {
		if ev.Name != telemetry.SupplyChainImpactWinnersTickPhaseEvent {
			continue
		}
		rec := recordedPhaseEvent{attrCount: len(ev.Attributes)}
		for _, kv := range ev.Attributes {
			switch kv.Key {
			case telemetry.MetricDimensionPhase:
				rec.phase = kv.Value.AsString()
			case "duration_seconds":
				if kv.Value.Type() != attribute.FLOAT64 {
					t.Errorf("duration_seconds attribute type = %v, want FLOAT64", kv.Value.Type())
				}
				rec.duration = kv.Value.AsFloat64()
			case telemetry.MetricDimensionOutcome:
				rec.outcome = kv.Value.AsString()
			case "error_class":
				rec.errorClass = kv.Value.AsString()
				rec.hasErrCls = true
			default:
				t.Errorf("unexpected span event attribute %q=%v", kv.Key, kv.Value.AsInterface())
			}
		}
		out = append(out, rec)
	}
	return out
}

func phaseNames(events []recordedPhaseEvent) []string {
	names := make([]string, len(events))
	for i, ev := range events {
		names[i] = ev.phase
	}
	return names
}

// TestResweepWinnersKeyedEmitsPhaseSpanEvents pins #9975 AC1 on K=1: every
// phase executed by ResweepWinnersKeyed emits one closed
// supply_chain_impact.winners_tick_phase event on the active span with phase,
// duration_seconds, and outcome, both with and without Instruments.
func TestResweepWinnersKeyedEmitsPhaseSpanEvents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		tx          phaseFakeTx
		withoutInst bool
		wantPhases  []string
	}{
		{
			name:       "keyed apply",
			tx:         phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100},
			wantPhases: []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"},
		},
		{
			name:        "keyed apply with nil instruments",
			tx:          phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100},
			withoutInst: true,
			wantPhases:  []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"},
		},
		{
			name:       "idle tick",
			tx:         phaseFakeTx{claimed: true},
			wantPhases: []string{"claim", "collapse", "consume", "stamp", "commit"},
		},
		{
			name:       "over cap sweep start",
			tx:         phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000, gateReady: true},
			wantPhases: []string{"claim", "collapse", "consume", "build_idents", "sweep_start", "commit"},
		},
		{
			name:       "lock held skips after claim",
			tx:         phaseFakeTx{claimed: false},
			wantPhases: []string{"claim"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			tx := tt.tx
			var store SupplyChainImpactWinnersStore
			if tt.withoutInst {
				store = NewSupplyChainImpactWinnersStore(phaseFakeDB{tx: &tx})
			} else {
				store, _ = newPhaseStore(t, &tx)
			}
			events := recordTickSpanEvents(t, func(ctx context.Context) {
				if _, err := store.ResweepWinnersKeyed(ctx); err != nil {
					t.Fatalf("ResweepWinnersKeyed() error = %v", err)
				}
			})
			if got := phaseNames(events); !reflect.DeepEqual(got, tt.wantPhases) {
				t.Fatalf("phase span events = %v, want %v", got, tt.wantPhases)
			}
			for _, ev := range events {
				if ev.outcome != telemetry.SupplyChainImpactWinnersTickPhaseOutcomeOK {
					t.Errorf("phase %s outcome = %q, want ok", ev.phase, ev.outcome)
				}
				if ev.duration < 0 {
					t.Errorf("phase %s duration_seconds = %v, want >= 0", ev.phase, ev.duration)
				}
				if ev.hasErrCls {
					t.Errorf("phase %s ok event unexpectedly set error_class=%q", ev.phase, ev.errorClass)
				}
				if ev.attrCount != 3 {
					t.Errorf("phase %s ok event attribute count = %d, want 3", ev.phase, ev.attrCount)
				}
			}
		})
	}
}

// TestResweepWinnersKeyedShardEmitsPhaseSpanEvents pins #9975 AC1 on K=16:
// every phase executed by ResweepWinnersKeyedShard and runKeyedShard emits one
// closed supply_chain_impact.winners_tick_phase event on the active span,
// including nil Instruments and failed classified phases.
func TestResweepWinnersKeyedShardEmitsPhaseSpanEvents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		shardID     int
		tx          phaseFakeTx
		withoutInst bool
		wantPhases  []string
	}{
		{
			name:       "sharded keyed apply",
			shardID:    3,
			tx:         phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100},
			wantPhases: []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"},
		},
		{
			name:        "sharded keyed apply with nil instruments",
			shardID:     7,
			tx:          phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100},
			withoutInst: true,
			wantPhases:  []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply", "commit"},
		},
		{
			name:       "sharded idle tick",
			shardID:    5,
			tx:         phaseFakeTx{claimed: true},
			wantPhases: []string{"claim", "collapse", "consume", "stamp", "commit"},
		},
		{
			name:       "sharded lock held skips after claim",
			shardID:    2,
			tx:         phaseFakeTx{claimed: false},
			wantPhases: []string{"claim"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			baseTx := tt.tx
			stx := &shardPhaseFakeTx{phaseFakeTx: &baseTx}
			store := NewSupplyChainImpactWinnersStore(shardPhaseFakeDB{tx: stx}).WithShardCount(SupplyChainImpactWinnersShardCount)
			if !tt.withoutInst {
				inst, _ := conflictTestInstruments(t)
				store = store.WithInstruments(inst)
			}
			events := recordTickSpanEvents(t, func(ctx context.Context) {
				if _, err := store.ResweepWinnersKeyedShard(ctx, tt.shardID, SupplyChainImpactWinnersShardCount); err != nil {
					t.Fatalf("ResweepWinnersKeyedShard() error = %v", err)
				}
			})
			if got := phaseNames(events); !reflect.DeepEqual(got, tt.wantPhases) {
				t.Fatalf("sharded phase span events = %v, want %v", got, tt.wantPhases)
			}
			for _, ev := range events {
				if ev.outcome != telemetry.SupplyChainImpactWinnersTickPhaseOutcomeOK {
					t.Errorf("phase %s outcome = %q, want ok", ev.phase, ev.outcome)
				}
				if ev.duration < 0 {
					t.Errorf("phase %s duration_seconds = %v, want >= 0", ev.phase, ev.duration)
				}
				if ev.hasErrCls || ev.attrCount != 3 {
					t.Errorf("phase %s ok event hasErrCls=%v attrCount=%d, want false and 3", ev.phase, ev.hasErrCls, ev.attrCount)
				}
			}
		})
	}

	t.Run("sharded failed phase emits error outcome and error_class", func(t *testing.T) {
		t.Parallel()

		const spent = 20 * time.Millisecond
		baseTx := phaseFakeTx{
			claimed:    true,
			consumed:   2,
			identifier: 2,
			stored:     100,
			failOn:     applyWinnersKeyedShardSQL,
			delay:      map[string]time.Duration{applyWinnersKeyedShardSQL: spent},
		}
		stx := &shardPhaseFakeTx{
			phaseFakeTx: &baseTx,
			failErr:     &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"},
		}
		store := NewSupplyChainImpactWinnersStore(shardPhaseFakeDB{tx: stx}).WithShardCount(SupplyChainImpactWinnersShardCount)
		events := recordTickSpanEvents(t, func(ctx context.Context) {
			if _, err := store.ResweepWinnersKeyedShard(ctx, 4, SupplyChainImpactWinnersShardCount); err == nil {
				t.Fatal("ResweepWinnersKeyedShard() error = nil, want statement timeout")
			}
		})
		wantPhases := []string{"claim", "collapse", "consume", "build_idents", "build_active_facts", "apply"}
		if got := phaseNames(events); !reflect.DeepEqual(got, wantPhases) {
			t.Fatalf("sharded failed phase events = %v, want %v", got, wantPhases)
		}
		last := events[len(events)-1]
		if last.outcome != telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError {
			t.Errorf("failed apply outcome = %q, want error", last.outcome)
		}
		if !last.hasErrCls || last.errorClass != "statement_timeout" {
			t.Errorf("failed apply error_class = (%v, %q), want (true, statement_timeout)", last.hasErrCls, last.errorClass)
		}
		if last.duration < spent.Seconds() {
			t.Errorf("failed apply duration_seconds = %v, want >= %v", last.duration, spent.Seconds())
		}
		if last.attrCount != 4 {
			t.Errorf("failed apply attribute count = %d, want 4", last.attrCount)
		}
	})
}

// TestWinnersTimePhaseSpanEventErrorClassification pins closed error_class
// values (deadlock, serialization_failure, statement_timeout) and omission on
// unclassified errors, plus nil-instruments and no-span safety.
func TestWinnersTimePhaseSpanEventErrorClassification(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		err           error
		wantOutcome   string
		wantClass     string
		wantHasClass  bool
		wantAttrCount int
	}{
		{
			name:          "ok",
			err:           nil,
			wantOutcome:   telemetry.SupplyChainImpactWinnersTickPhaseOutcomeOK,
			wantAttrCount: 3,
		},
		{
			name:          "deadlock",
			err:           &pgconn.PgError{Code: "40P01"},
			wantOutcome:   telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError,
			wantClass:     "deadlock",
			wantHasClass:  true,
			wantAttrCount: 4,
		},
		{
			name:          "serialization_failure",
			err:           &pgconn.PgError{Code: "40001"},
			wantOutcome:   telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError,
			wantClass:     "serialization_failure",
			wantHasClass:  true,
			wantAttrCount: 4,
		},
		{
			name:          "statement_timeout",
			err:           &pgconn.PgError{Code: "57014"},
			wantOutcome:   telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError,
			wantClass:     "statement_timeout",
			wantHasClass:  true,
			wantAttrCount: 4,
		},
		{
			name:          "unclassified error omits error_class",
			err:           errors.New("boom"),
			wantOutcome:   telemetry.SupplyChainImpactWinnersTickPhaseOutcomeError,
			wantHasClass:  false,
			wantAttrCount: 3,
		},
	}

	var store SupplyChainImpactWinnersStore // nil Instruments
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const spent = 5 * time.Millisecond
			events := recordTickSpanEvents(t, func(ctx context.Context) {
				err := store.timePhase(ctx, telemetry.SupplyChainImpactWinnersPhaseCollapse, func() error {
					time.Sleep(spent)
					return tt.err
				})
				if !errors.Is(err, tt.err) {
					t.Fatalf("timePhase() error = %v, want %v", err, tt.err)
				}
			})
			if len(events) != 1 {
				t.Fatalf("span events = %d, want 1", len(events))
			}
			ev := events[0]
			if ev.phase != telemetry.SupplyChainImpactWinnersPhaseCollapse {
				t.Errorf("phase = %q, want collapse", ev.phase)
			}
			if ev.outcome != tt.wantOutcome {
				t.Errorf("outcome = %q, want %q", ev.outcome, tt.wantOutcome)
			}
			if ev.hasErrCls != tt.wantHasClass || ev.errorClass != tt.wantClass {
				t.Errorf("error_class = (%v, %q), want (%v, %q)", ev.hasErrCls, ev.errorClass, tt.wantHasClass, tt.wantClass)
			}
			if ev.attrCount != tt.wantAttrCount {
				t.Errorf("attrCount = %d, want %d", ev.attrCount, tt.wantAttrCount)
			}
			if ev.duration < spent.Seconds() {
				t.Errorf("duration_seconds = %v, want >= %v", ev.duration, spent.Seconds())
			}
		})
	}

	// Safe no-op when no recording span is in ctx and Instruments is nil.
	if err := store.timePhase(context.Background(), telemetry.SupplyChainImpactWinnersPhaseClaim, func() error { return nil }); err != nil {
		t.Fatalf("timePhase(no span, nil instruments) error = %v, want nil", err)
	}
}
