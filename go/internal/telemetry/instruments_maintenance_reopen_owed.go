// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// registerMaintenanceReopenOwedInstruments registers the #11728 owed-set
// signals for the periodic deferred-maintenance reopen. All three carry only
// the domain label (deployment_mapping, code_import_repo_edge) and are
// recorded once per committed pass, never per row.
//
// The owed set is the durable record of replays the bounded reopen wave
// deferred. eshu_dp_maintenance_reopen_owed_partitions and
// eshu_dp_maintenance_reopen_owed_oldest_age_seconds are recorded every
// pass, zero included, so a flat-nonzero size or a rising oldest age shows a
// debt that is not draining. eshu_dp_maintenance_reopen_owed_replayed_total
// counts owed partitions the wave admitted and reopened that an earlier pass
// left owed. The whole pass also owes every partition its fan-in may publish
// before any memo row commits (#11728 F2); a partition that is a gate miss of
// the same pass is a normal replay and is not counted.
func registerMaintenanceReopenOwedInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.MaintenanceReopenOwedReplayed, err = meter.Int64Counter(
		"eshu_dp_maintenance_reopen_owed_replayed_total",
		metric.WithDescription("Owed deferred-maintenance reopen partitions left by an earlier pass that the bounded reopen wave admitted and replayed, by domain (#11728)"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedReplayed counter: %w", err)
	}
	if inst.MaintenanceReopenOwedPartitions, err = meter.Int64Gauge(
		"eshu_dp_maintenance_reopen_owed_partitions",
		metric.WithDescription("Partitions still owed a deferred-maintenance reopen after the last committed pass, by domain (#11728)"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedPartitions gauge: %w", err)
	}
	if inst.MaintenanceReopenOwedOldestAgeSecs, err = meter.Float64Gauge(
		"eshu_dp_maintenance_reopen_owed_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest partition still owed a deferred-maintenance reopen after the last committed pass, 0 when none, by domain (#11728)"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedOldestAgeSecs gauge: %w", err)
	}
	return nil
}
