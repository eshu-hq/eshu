// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// registerCollectorTerminalFailureAcknowledgements registers the operator
// acknowledgement outcome counter for collector terminal failures (#8830) on
// inst.
func registerCollectorTerminalFailureAcknowledgements(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorTerminalFailureAcknowledgements, err = meter.Int64Counter(
		"eshu_dp_collector_terminal_failure_acknowledgements_total",
		metric.WithDescription("Operator acknowledgement requests for a collector terminal failure, by closed outcome"),
		metric.WithUnit("{acknowledgement}"),
	); err != nil {
		return fmt.Errorf("register CollectorTerminalFailureAcknowledgements counter: %w", err)
	}
	return nil
}

// registerCollectorGenerationQuarantine registers the counter for generations
// Service.Run quarantined instead of stopping the collector (#13523) on inst.
func registerCollectorGenerationQuarantine(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorGenerationQuarantined, err = meter.Int64Counter(
		"eshu_dp_collector_generation_quarantined_total",
		metric.WithDescription("Generations dead-lettered and skipped because one repository failed collection, by collector_kind and closed failure_class (terminal_failure, missing_terminal, frame_too_large, invalid_frame, process_exit, other)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register CollectorGenerationQuarantined counter: %w", err)
	}
	return nil
}
