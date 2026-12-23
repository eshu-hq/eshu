// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel/metric"
)

// Closed pass outcomes of the collector_instances projection repair sweep
// (eshu-hq/eshu#11715): the outcome label of
// eshu_dp_collector_instance_projection_repair_passes_total.
const (
	// CollectorInstanceProjectionRepairSuccess: the sweep read every row that
	// was not current and tried to repair each one.
	CollectorInstanceProjectionRepairSuccess = "success"
	// CollectorInstanceProjectionRepairError: a read or write failed and the
	// pass stopped. Rows it did not reach stay not current; the satellite
	// reader refuses an enabled live one.
	CollectorInstanceProjectionRepairError = "error"
	// CollectorInstanceProjectionRepairCanceled: the coordinator shut down
	// mid-pass (the pass context is done and the error wraps
	// context.Canceled). Nothing failed; the next run resumes the sweep.
	CollectorInstanceProjectionRepairCanceled = "canceled"
)

// Closed row outcomes of one repair pass: the outcome label of
// eshu_dp_collector_instance_projection_repair_rows_total.
const (
	// collectorInstanceProjectionRowRepaired: the compare-and-set wrote the
	// projection and the row is now current.
	collectorInstanceProjectionRowRepaired = "repaired"
	// collectorInstanceProjectionRowRaced: the compare-and-set matched no row
	// because the row changed under it: its configuration changed after the
	// read, another writer made it current first, or it was deleted.
	collectorInstanceProjectionRowRaced = "raced"
	// collectorInstanceProjectionRowSuppressed: the compare-and-set matched no
	// row, yet a re-read finds the row still not current with the same
	// digest: a row-level trigger dropped the write. The migration 254 fence
	// does this to a public-advisory-owned row for any role that does not own
	// scanner_advisory_owned_instances; only the protected reconcile can
	// project such a row.
	collectorInstanceProjectionRowSuppressed = "suppressed"
)

var collectorInstanceProjectionRepairOutcomes = [...]string{
	CollectorInstanceProjectionRepairSuccess,
	CollectorInstanceProjectionRepairError,
	CollectorInstanceProjectionRepairCanceled,
}

// CollectorInstanceProjectionRepairOutcomes returns the closed, ordered pass
// outcome set.
func CollectorInstanceProjectionRepairOutcomes() []string {
	return slices.Clone(collectorInstanceProjectionRepairOutcomes[:])
}

// registerCollectorInstanceProjectionRepair registers the #11715 repair sweep
// instruments on inst.
func registerCollectorInstanceProjectionRepair(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorInstanceProjectionRepairPasses, err = meter.Int64Counter(
		"eshu_dp_collector_instance_projection_repair_passes_total",
		metric.WithDescription("collector_instances projection repair passes run by the workflow coordinator after reconcile, by closed outcome (#11715)"),
		metric.WithUnit("{pass}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionRepairPasses counter: %w", err)
	}
	if inst.CollectorInstanceProjectionRepairRows, err = meter.Int64Counter(
		"eshu_dp_collector_instance_projection_repair_rows_total",
		metric.WithDescription("collector_instances rows the projection repair sweep tried, by closed outcome repaired, raced, or suppressed (#11715)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionRepairRows counter: %w", err)
	}
	if inst.CollectorInstanceProjectionNotCurrentRows, err = meter.Int64Gauge(
		"eshu_dp_collector_instance_projection_not_current_rows",
		metric.WithDescription("enabled, live collector_instances rows whose projection was still not current after the last successful repair pass: the rows the satellite reader refuses (#11715)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionNotCurrentRows gauge: %w", err)
	}
	if inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows, err = meter.Int64Gauge(
		"eshu_dp_collector_instance_projection_acked_disabled_not_current_rows",
		metric.WithDescription("disabled or deactivated collector_instances rows whose projection was still not current after the last successful repair pass and that a hosted-sensitive terminal-failure acknowledgement names: the rows the satellite acknowledgements reader refuses (#11755)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionAckedDisabledNotCurrentRows gauge: %w", err)
	}
	return nil
}

// RecordCollectorInstanceProjectionRepair records one repair pass: the pass
// outcome, the rows it repaired, the rows whose compare-and-set raced, the rows
// a row-level trigger suppressed, and, on success only, the enabled live rows
// still not current after it and the acknowledged disabled rows still not
// current (#11755). An error or canceled pass did not measure the backlog, so
// it leaves both gauges at the last measured value. A successful pass that
// found nothing not current records 0 on both, since the caller skips the
// recounts exactly then. Row counts add
// no series when zero. Labels stay outcome-only: no instance id or collector
// kind becomes a label. Nil instruments skip the signal.
func (inst *Instruments) RecordCollectorInstanceProjectionRepair(ctx context.Context, outcome string, repaired, raced, suppressed, notCurrent, ackedDisabledNotCurrent int64) {
	if inst == nil {
		return
	}
	if inst.CollectorInstanceProjectionRepairPasses != nil {
		inst.CollectorInstanceProjectionRepairPasses.Add(ctx, 1, metric.WithAttributes(AttrOutcome(outcome)))
	}
	if inst.CollectorInstanceProjectionRepairRows != nil {
		if repaired > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, repaired, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowRepaired)))
		}
		if raced > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, raced, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowRaced)))
		}
		if suppressed > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, suppressed, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowSuppressed)))
		}
	}
	if outcome == CollectorInstanceProjectionRepairSuccess && inst.CollectorInstanceProjectionNotCurrentRows != nil {
		inst.CollectorInstanceProjectionNotCurrentRows.Record(ctx, max(notCurrent, 0))
	}
	if outcome == CollectorInstanceProjectionRepairSuccess && inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows != nil {
		inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows.Record(ctx, max(ackedDisabledNotCurrent, 0))
	}
}
