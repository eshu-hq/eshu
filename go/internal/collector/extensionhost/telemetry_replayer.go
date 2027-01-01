// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"github.com/eshu-hq/eshu/go/internal/runtime/replay"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

const (
	// CollectorTelemetryMeterName is the OTEL meter scope used when replaying
	// validated satellite Result.Telemetry deltas into core's MeterProvider.
	CollectorTelemetryMeterName = "eshu/extensionhost/collector-telemetry"
)

// NewTelemetryReplayer creates the collector host's replayer with default
// closed cardinality caps. A nil meter selects the global OTEL MeterProvider
// under CollectorTelemetryMeterName.
func NewTelemetryReplayer(meter metric.Meter) *replay.Replayer {
	if meter == nil {
		meter = otel.GetMeterProvider().Meter(CollectorTelemetryMeterName)
	}
	drops, _ := meter.Int64Counter("eshu_dp_extensionhost_collector_telemetry_drops_total",
		metric.WithDescription("Dropped or truncated satellite Result.Telemetry counter/histogram deltas during extension-host cumulative replay, by closed reason (invalid_snapshot, series_cap, instrument_cap, forbidden_label, bounds_mismatch, negative_value, count_truncated)"))
	return replay.New(meter, replay.Options{MeterName: CollectorTelemetryMeterName, Drops: drops})
}
