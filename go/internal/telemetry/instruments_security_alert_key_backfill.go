// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Closed outcome values for eshu_dp_security_alert_key_backfill_passes_total
// and eshu_dp_security_alert_key_backfill_duration_seconds (#12012).
const (
	SecurityAlertKeyBackfillOutcomeContended  = "contended"
	SecurityAlertKeyBackfillOutcomeFailed     = "failed"
	SecurityAlertKeyBackfillOutcomeIncomplete = "incomplete"
	SecurityAlertKeyBackfillOutcomeReady      = "ready"
)

func registerSecurityAlertKeyBackfillInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SecurityAlertKeyBackfillPasses, err = meter.Int64Counter(
		"eshu_dp_security_alert_key_backfill_passes_total",
		metric.WithDescription("Security-alert reconciliation key backfill passes by closed outcome: contended, failed, incomplete, ready (#12012)"),
	); err != nil {
		return fmt.Errorf("register SecurityAlertKeyBackfillPasses counter: %w", err)
	}
	if inst.SecurityAlertKeyBackfillDuration, err = meter.Float64Histogram(
		"eshu_dp_security_alert_key_backfill_duration_seconds",
		metric.WithDescription("Wall time of one security-alert reconciliation key backfill election and pass, by outcome (#12012)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300),
	); err != nil {
		return fmt.Errorf("register SecurityAlertKeyBackfillDuration histogram: %w", err)
	}
	if inst.SecurityAlertKeyBackfillReady, err = meter.Int64Gauge(
		"eshu_dp_security_alert_key_backfill_ready",
		metric.WithDescription("One when the security-alert reconciliation key ready marker is present after an elected successful pass, zero otherwise (#12012)"),
	); err != nil {
		return fmt.Errorf("register SecurityAlertKeyBackfillReady gauge: %w", err)
	}
	if inst.SecurityAlertKeyBackfillOrphans, err = meter.Int64Gauge(
		"eshu_dp_security_alert_key_backfill_orphans",
		metric.WithDescription("Remaining orphan rows in security_alert_reconciliation_keys observed after a completed elected backfill pass (#12012)"),
	); err != nil {
		return fmt.Errorf("register SecurityAlertKeyBackfillOrphans gauge: %w", err)
	}
	if inst.SecurityAlertKeyBackfillLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_security_alert_key_backfill_last_success_unixtime",
		metric.WithDescription("Unix second of the last successful elected security-alert reconciliation key backfill pass (#12012)"),
	); err != nil {
		return fmt.Errorf("register SecurityAlertKeyBackfillLastSuccess gauge: %w", err)
	}
	return nil
}

// RecordSecurityAlertKeyBackfillPass records one security-alert reconciliation
// key backfill election/pass attempt. Ready, orphans, and last-success gauges
// are updated only on elected successful passes so contention and failures do
// not overwrite the last known state. Nil-safe.
func (i *Instruments) RecordSecurityAlertKeyBackfillPass(
	ctx context.Context,
	outcome string,
	duration time.Duration,
	electedSucceeded bool,
	ready bool,
	orphansRemaining int64,
	recordOrphans bool,
) {
	if i == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome))
	if i.SecurityAlertKeyBackfillPasses != nil {
		i.SecurityAlertKeyBackfillPasses.Add(ctx, 1, attrs)
	}
	if i.SecurityAlertKeyBackfillDuration != nil {
		i.SecurityAlertKeyBackfillDuration.Record(ctx, duration.Seconds(), attrs)
	}
	if !electedSucceeded {
		return
	}
	if i.SecurityAlertKeyBackfillLastSuccess != nil {
		i.SecurityAlertKeyBackfillLastSuccess.Record(ctx, time.Now().Unix())
	}
	if i.SecurityAlertKeyBackfillReady != nil {
		var readyValue int64
		if ready {
			readyValue = 1
		}
		i.SecurityAlertKeyBackfillReady.Record(ctx, readyValue)
	}
	if recordOrphans && i.SecurityAlertKeyBackfillOrphans != nil {
		i.SecurityAlertKeyBackfillOrphans.Record(ctx, orphansRemaining)
	}
}
