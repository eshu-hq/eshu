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
	// reader refuses them.
	CollectorInstanceProjectionRepairError = "error"
)

// Closed row outcomes of one repair pass: the outcome label of
// eshu_dp_collector_instance_projection_repair_rows_total.
const (
	// collectorInstanceProjectionRowRepaired: the compare-and-set wrote the
	// projection and the row is now current.
	collectorInstanceProjectionRowRepaired = "repaired"
	// collectorInstanceProjectionRowRaced: the compare-and-set matched no row,
	// because the configuration changed after the read, another writer made
	// the row current first, or a row-level fence suppressed the update.
	collectorInstanceProjectionRowRaced = "raced"
)

var collectorInstanceProjectionRepairOutcomes = [...]string{
	CollectorInstanceProjectionRepairSuccess,
	CollectorInstanceProjectionRepairError,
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
		metric.WithDescription("collector_instances rows the projection repair sweep tried, by closed outcome repaired or raced (#11715)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionRepairRows counter: %w", err)
	}
	if inst.CollectorInstanceProjectionNotCurrentRows, err = meter.Int64Gauge(
		"eshu_dp_collector_instance_projection_not_current_rows",
		metric.WithDescription("collector_instances rows whose projection was still not current after the last successful repair pass; the satellite reader refuses an enabled one (#11715)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionNotCurrentRows gauge: %w", err)
	}
	return nil
}

// RecordCollectorInstanceProjectionRepair records one repair pass: the pass
// outcome, the rows it repaired and the rows whose compare-and-set raced, and,
// on success only, the rows still not current after it. An error pass did not
// measure the backlog, so it leaves the gauge at the last measured value. Row
// counts add no series when zero. Labels stay outcome-only: no instance id or
// collector kind becomes a label. Nil instruments skip the signal.
func (inst *Instruments) RecordCollectorInstanceProjectionRepair(ctx context.Context, outcome string, repaired, raced, notCurrent int64) {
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
	}
	if outcome == CollectorInstanceProjectionRepairSuccess && inst.CollectorInstanceProjectionNotCurrentRows != nil {
		inst.CollectorInstanceProjectionNotCurrentRows.Record(ctx, max(notCurrent, 0))
	}
}
