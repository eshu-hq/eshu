// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel/metric"
)

// Closed outcomes for eshu_dp_collector_cursor_decisions_total. Every outcome
// outside this set folds to CollectorCursorOutcomeOther so no satellite or
// caller value can widen the label cardinality.
const (
	// CollectorCursorOutcomeInjected: a stored cursor was loaded and injected
	// into Request.Config["host_scope_cursor"] for the claimed work item.
	CollectorCursorOutcomeInjected = "injected"
	// CollectorCursorOutcomeMiss: no stored cursor existed for the scope on
	// this claim, so the request omitted host_scope_cursor.
	CollectorCursorOutcomeMiss = "miss"
	// CollectorCursorOutcomeAdvanced: a complete or partial result armed a
	// compare-and-advance cursor writer for atomic commit with facts.
	CollectorCursorOutcomeAdvanced = "advanced"
	// CollectorCursorOutcomeUnchangedShortCircuit: an unchanged result
	// completed with zero facts and validated, touched, or rotated its cursor
	// (or kept the zero-DB-write path when no cursor existed).
	CollectorCursorOutcomeUnchangedShortCircuit = "unchanged_short_circuit"
	// CollectorCursorOutcomeHeld: the satellite explicitly held the cursor
	// (cursor.hold=true) without advancing cursor fields.
	CollectorCursorOutcomeHeld = "held"
	// CollectorCursorOutcomeCASConflict: compare-and-advance or unchanged
	// touch observed a stale cas_version during commit.
	CollectorCursorOutcomeCASConflict = "cas_conflict"
	// CollectorCursorOutcomeInvalidCursor: the satellite emitted a malformed,
	// oversized, intermediate-page, failure-state, or single-call cursor
	// payload that failed closed as invalid_result.
	CollectorCursorOutcomeInvalidCursor = "invalid_cursor"
	// CollectorCursorOutcomeOther counts an outcome outside this closed set.
	CollectorCursorOutcomeOther = "other"
)

var collectorCursorOutcomes = [...]string{
	CollectorCursorOutcomeInjected,
	CollectorCursorOutcomeMiss,
	CollectorCursorOutcomeAdvanced,
	CollectorCursorOutcomeUnchangedShortCircuit,
	CollectorCursorOutcomeHeld,
	CollectorCursorOutcomeCASConflict,
	CollectorCursorOutcomeInvalidCursor,
	CollectorCursorOutcomeOther,
}

// CollectorCursorOutcomes returns the closed, ordered collector cursor outcome set.
func CollectorCursorOutcomes() []string {
	return slices.Clone(collectorCursorOutcomes[:])
}

// CollectorCursorOutcome maps outcome onto the closed collector cursor outcome set.
func CollectorCursorOutcome(outcome string) string {
	if slices.Contains(collectorCursorOutcomes[:], outcome) {
		return outcome
	}
	return CollectorCursorOutcomeOther
}

// CollectorCursorKind maps collectorKind onto the closed scope.AllCollectorKinds
// label set, folding any unknown or blank value to GenerationCollectorKindOther.
func CollectorCursorKind(collectorKind string) string {
	if _, known := generationCollectorKinds[collectorKind]; known {
		return collectorKind
	}
	return GenerationCollectorKindOther
}

// RecordCollectorCursorDecision counts one generic collector scope cursor
// decision. Nil instruments skip the metric. Labels are strictly bounded to
// collector_kind (closed scope.AllCollectorKinds set with "other" fallback)
// and outcome (closed CollectorCursorOutcomes set with "other" fallback): no
// scope_id, instance_id, etag, cursor_value, or generation_id ever becomes a
// label.
func (inst *Instruments) RecordCollectorCursorDecision(ctx context.Context, collectorKind, outcome string) {
	if inst == nil || inst.CollectorCursorDecisions == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	inst.CollectorCursorDecisions.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		AttrCollectorKind(CollectorCursorKind(collectorKind)),
		AttrOutcome(CollectorCursorOutcome(outcome)),
	))
}

// registerCollectorCursorDecisions registers eshu_dp_collector_cursor_decisions_total.
func registerCollectorCursorDecisions(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.CollectorCursorDecisions, err = meter.Int64Counter(
		"eshu_dp_collector_cursor_decisions_total",
		metric.WithDescription("Generic collector scope cursor decisions by collector_kind and closed outcome (injected, miss, advanced, unchanged_short_circuit, held, cas_conflict, invalid_cursor, other). Labels are strictly bounded; scope_id, instance_id, etag, cursor_value, and generation_id never become labels"),
	)
	if err != nil {
		return fmt.Errorf("register CollectorCursorDecisions counter: %w", err)
	}
	return nil
}
