// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestFactRecordsDomainFamilyBackfillInstruments(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	var nilInst *Instruments
	nilInst.RecordFactRecordsDomainFamilyBackfillPass(ctx, FactRecordsDomainFamilyBackfillOutcomeReady, time.Second, true, true, 10)

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	inst.RecordFactRecordsDomainFamilyBackfillPass(ctx, FactRecordsDomainFamilyBackfillOutcomeContended, 10*time.Millisecond, false, false, 0)
	inst.RecordFactRecordsDomainFamilyBackfillPass(ctx, FactRecordsDomainFamilyBackfillOutcomeFailed, 20*time.Millisecond, false, false, 15)
	inst.RecordFactRecordsDomainFamilyBackfillPass(ctx, FactRecordsDomainFamilyBackfillOutcomeIncomplete, 50*time.Millisecond, true, false, 1000)
	inst.RecordFactRecordsDomainFamilyBackfillPass(ctx, FactRecordsDomainFamilyBackfillOutcomeReady, 30*time.Millisecond, true, true, 0)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	passCounts := map[string]int64{}
	var durationCount uint64
	var rowsUpdated, readyVal, lastSuccessVal int64
	var sawReady, sawRowsUpdated, sawLastSuccess bool

	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_fact_records_domain_family_backfill_passes_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					for _, attr := range dp.Attributes.ToSlice() {
						if string(attr.Key) == MetricDimensionOutcome {
							passCounts[attr.Value.AsString()] += dp.Value
						}
					}
				}
			case "eshu_dp_fact_records_domain_family_backfill_duration_seconds":
				for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					durationCount += dp.Count
				}
			case "eshu_dp_fact_records_domain_family_backfill_ready":
				gauge := m.Data.(metricdata.Gauge[int64])
				if len(gauge.DataPoints) == 1 {
					sawReady = true
					readyVal = gauge.DataPoints[0].Value
				}
			case "eshu_dp_fact_records_domain_family_backfill_rows_updated_total":
				sum := m.Data.(metricdata.Sum[int64])
				if len(sum.DataPoints) == 1 {
					sawRowsUpdated = true
					rowsUpdated = sum.DataPoints[0].Value
				}
			case "eshu_dp_fact_records_domain_family_backfill_last_success_unixtime":
				gauge := m.Data.(metricdata.Gauge[int64])
				if len(gauge.DataPoints) == 1 {
					sawLastSuccess = true
					lastSuccessVal = gauge.DataPoints[0].Value
				}
			}
		}
	}

	for _, outcome := range []string{
		FactRecordsDomainFamilyBackfillOutcomeContended,
		FactRecordsDomainFamilyBackfillOutcomeFailed,
		FactRecordsDomainFamilyBackfillOutcomeIncomplete,
		FactRecordsDomainFamilyBackfillOutcomeReady,
	} {
		if passCounts[outcome] != 1 {
			t.Errorf("passes[%s] = %d, want 1", outcome, passCounts[outcome])
		}
	}
	if durationCount != 4 {
		t.Errorf("duration count = %d, want 4", durationCount)
	}
	if !sawReady || readyVal != 1 {
		t.Errorf("ready gauge = (%v, %d), want (true, 1)", sawReady, readyVal)
	}
	if !sawRowsUpdated || rowsUpdated != 1015 {
		t.Errorf("rows_updated = (%v, %d), want (true, 1015)", sawRowsUpdated, rowsUpdated)
	}
	if !sawLastSuccess || lastSuccessVal <= 0 {
		t.Errorf("last_success gauge = (%v, %d), want (true, > 0)", sawLastSuccess, lastSuccessVal)
	}
}
