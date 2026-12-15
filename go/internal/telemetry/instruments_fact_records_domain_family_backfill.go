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

// Closed outcome values for eshu_dp_fact_records_domain_family_backfill_passes_total
// and eshu_dp_fact_records_domain_family_backfill_duration_seconds (#11944 Stage 2B PR2b).
const (
	FactRecordsDomainFamilyBackfillOutcomeContended  = "contended"
	FactRecordsDomainFamilyBackfillOutcomeFailed     = "failed"
	FactRecordsDomainFamilyBackfillOutcomeIncomplete = "incomplete"
	FactRecordsDomainFamilyBackfillOutcomeReady      = "ready"
)

func registerFactRecordsDomainFamilyBackfillInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.FactRecordsDomainFamilyBackfillPasses, err = meter.Int64Counter(
		"eshu_dp_fact_records_domain_family_backfill_passes_total",
		metric.WithDescription("fact_records.domain_family online backfill passes by closed outcome: contended, failed, incomplete, ready (#11944 Stage 2B PR2b)"),
	); err != nil {
		return fmt.Errorf("register FactRecordsDomainFamilyBackfillPasses counter: %w", err)
	}
	if inst.FactRecordsDomainFamilyBackfillDuration, err = meter.Float64Histogram(
		"eshu_dp_fact_records_domain_family_backfill_duration_seconds",
		metric.WithDescription("Wall time of one fact_records.domain_family backfill election and pass, by closed outcome (#11944 Stage 2B PR2b)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300),
	); err != nil {
		return fmt.Errorf("register FactRecordsDomainFamilyBackfillDuration histogram: %w", err)
	}
	if inst.FactRecordsDomainFamilyBackfillReady, err = meter.Int64Gauge(
		"eshu_dp_fact_records_domain_family_backfill_ready",
		metric.WithDescription("One when fact_records_domain_family_v1 marker is stamped after a clean full sweep, zero otherwise (#11944 Stage 2B PR2b)"),
	); err != nil {
		return fmt.Errorf("register FactRecordsDomainFamilyBackfillReady gauge: %w", err)
	}
	if inst.FactRecordsDomainFamilyBackfillRowsUpdated, err = meter.Int64Counter(
		"eshu_dp_fact_records_domain_family_backfill_rows_updated_total",
		metric.WithDescription("Total fact_records rows whose NULL domain_family was backfilled by committed online batches (#11944 Stage 2B PR2b)"),
	); err != nil {
		return fmt.Errorf("register FactRecordsDomainFamilyBackfillRowsUpdated counter: %w", err)
	}
	if inst.FactRecordsDomainFamilyBackfillLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_fact_records_domain_family_backfill_last_success_unixtime",
		metric.WithDescription("Unix second of the last successful elected fact_records.domain_family backfill pass (#11944 Stage 2B PR2b)"),
	); err != nil {
		return fmt.Errorf("register FactRecordsDomainFamilyBackfillLastSuccess gauge: %w", err)
	}
	return nil
}

// RecordFactRecordsDomainFamilyBackfillPass records one fact_records.domain_family
// backfill election/pass attempt. Ready and last-success gauges are updated only
// on elected successful passes so contention and failures preserve the last known
// state. Committed rowsUpdated are counted whenever rowsUpdated > 0. Nil-safe.
func (i *Instruments) RecordFactRecordsDomainFamilyBackfillPass(
	ctx context.Context,
	outcome string,
	duration time.Duration,
	electedSucceeded bool,
	ready bool,
	rowsUpdated int64,
) {
	if i == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome))
	if i.FactRecordsDomainFamilyBackfillPasses != nil {
		i.FactRecordsDomainFamilyBackfillPasses.Add(ctx, 1, attrs)
	}
	if i.FactRecordsDomainFamilyBackfillDuration != nil {
		i.FactRecordsDomainFamilyBackfillDuration.Record(ctx, duration.Seconds(), attrs)
	}
	if rowsUpdated > 0 && i.FactRecordsDomainFamilyBackfillRowsUpdated != nil {
		i.FactRecordsDomainFamilyBackfillRowsUpdated.Add(ctx, rowsUpdated)
	}
	if !electedSucceeded {
		return
	}
	if i.FactRecordsDomainFamilyBackfillLastSuccess != nil {
		i.FactRecordsDomainFamilyBackfillLastSuccess.Record(ctx, time.Now().Unix())
	}
	if i.FactRecordsDomainFamilyBackfillReady != nil {
		var readyValue int64
		if ready {
			readyValue = 1
		}
		i.FactRecordsDomainFamilyBackfillReady.Record(ctx, readyValue)
	}
}
