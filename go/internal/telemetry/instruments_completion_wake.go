// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Completion-wake outcomes (#8294), recorded on the existing outcome
// dimension. The value set is closed.
const (
	// CompletionWakeOutcomeReopened means the wake transaction reopened at
	// least one succeeded item or flagged at least one in-flight item for
	// replay after its ACK.
	CompletionWakeOutcomeReopened = "reopened"
	// CompletionWakeOutcomeNoop means the wake transaction ran and matched
	// nobody: every overlapping item's recorded input still holds.
	CompletionWakeOutcomeNoop = "noop"
	// CompletionWakeOutcomeContention means the wake transaction hit
	// lock_timeout (55P03) or deadlock (40P01) and rolled back (#11875).
	CompletionWakeOutcomeContention = "contention"
	// CompletionWakeOutcomeError means the wake transaction failed for a
	// non-contention reason and rolled back; the resolution item retries.
	CompletionWakeOutcomeError = "error"
)

// registerCompletionWakeInstruments registers the #8294 completion-wake
// counter on inst. One increment per wake transaction, never per row: the
// only label is the closed outcome set, with no scope or work-item id. The
// reopened row count rides eshu_dp_correlation_reopened_total alongside the
// maintenance reopen.
func registerCompletionWakeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerCompletionWake, err = meter.Int64Counter(
		"eshu_dp_reducer_completion_wake_total",
		metric.WithDescription("Completion-driven deployable_unit_correlation wake transactions after resolved-relationship resolution by outcome (reopened, noop, contention, error) (#8294, #11875)"),
	); err != nil {
		return fmt.Errorf("register ReducerCompletionWake counter: %w", err)
	}
	return nil
}

// registerCrossScopeCompletionInstruments registers the #10972 skipped-marker
// counter on inst. One add per committed completion fan-out, by the producer
// domain on the existing domain dimension (a closed set from the crossscope
// dependency catalog), never a scope or work-item id.
func registerCrossScopeCompletionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CrossScopeCompletionMarkersSkipped, err = meter.Int64Counter(
		"eshu_dp_cross_scope_completion_markers_skipped_total",
		metric.WithDescription("Census of manifest markers in an eligible state at an active generation, added once per committed cross-scope completion fan-out for a producer that feeds supply_chain_impact, by producer domain; an upper bound on the re-pends avoided, not a measured saving (#10972)"),
	); err != nil {
		return fmt.Errorf("register CrossScopeCompletionMarkersSkipped counter: %w", err)
	}
	return nil
}
