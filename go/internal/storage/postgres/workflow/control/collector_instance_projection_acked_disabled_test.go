// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestListAckedDisabledNotCurrentQueryCarriesNoSensitivityRules pins the
// #11755 candidate read: it joins the acknowledgement table to the instance by
// the acknowledgement's primary key columns, keeps only not-current disabled or
// deactivated rows, and selects the raw class, so hosted-sensitivity stays in
// Go (collector.BoundedFailureClassForInstance) and is never copied into SQL.
func TestListAckedDisabledNotCurrentQueryCarriesNoSensitivityRules(t *testing.T) {
	t.Parallel()

	got := strings.Join(strings.Fields(listAckedDisabledNotCurrentCollectorInstancesQuery), " ")
	for _, want := range []string{
		"SELECT DISTINCT a.collector_kind, a.collector_instance_id, a.failure_class",
		"FROM collector_terminal_failure_acknowledgements a",
		"JOIN collector_instances i ON i.instance_id = a.collector_instance_id AND i.collector_kind = a.collector_kind",
		"WHERE NOT i.projection_current AND (NOT i.enabled OR i.deactivated_at IS NOT NULL)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("query = %q, want %q", got, want)
		}
	}
	for _, banned := range []string{"extension_hosted", "configuration", "CASE", "LIKE", "~"} {
		if strings.Contains(got, banned) {
			t.Fatalf("query = %q, must not copy the hosted-sensitivity rules into SQL (%q)", got, banned)
		}
	}
}

// TestRepairCollectorInstanceProjectionsCountsAckedDisabledByHostedSensitivity
// pins the exact Go count: an instance counts once however many sensitive
// classes name it, and only a class whose plain and hosted bounded classes
// differ counts.
func TestRepairCollectorInstanceProjectionsCountsAckedDisabledByHostedSensitivity(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"d1", `{}`, sql.NullString{}}}},
			{Data: [][]any{{false}}},
			{Data: [][]any{{int64(0)}}},
			{Data: [][]any{
				{"security_alert", "insensitive-only", "auth_denied"},
				{"security_alert", "insensitive-only", ""},
				{"git", "sensitive", "vendor_quota_exceeded"},
				{"git", "sensitive", "vendor_other"},
			}},
		},
		ExecResults: []sql.Result{fakeRowsAffected{n: 0}},
	}
	got, err := NewWorkflowControlStore(db).RepairCollectorInstanceProjections(context.Background())
	if err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	if want := (workflow.CollectorInstanceProjectionRepair{Raced: 1, AckedDisabledNotCurrent: 1}); got != want {
		t.Fatalf("repair = %+v, want %+v", got, want)
	}
}

// TestRepairCollectorInstanceProjectionsAckedDisabledRecountFollowsTheRecountGate
// pins that a pass that finds nothing not current records an
// acknowledged-disabled count of 0 without a read, exactly as it records
// not_current_rows 0 without a recount: any not-current row is listed and
// tried, so it adds to repaired, raced, or suppressed and opens the gate.
func TestRepairCollectorInstanceProjectionsAckedDisabledRecountFollowsTheRecountGate(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	db := &fake.ExecQueryer{QueryResponses: []fake.Rows{{}}}
	store := NewWorkflowControlStore(db)
	store.Instruments = instruments
	got, err := store.RepairCollectorInstanceProjections(context.Background())
	if err != nil || got != (workflow.CollectorInstanceProjectionRepair{}) || len(db.Queries) != 1 {
		t.Fatalf("repair = %+v, %v after %d reads, want an empty pass with no recount or candidate read", got, err, len(db.Queries))
	}
	gauges := collectProjectionGauges(t, reader)
	for _, name := range []string{
		"eshu_dp_collector_instance_projection_not_current_rows",
		"eshu_dp_collector_instance_projection_acked_disabled_not_current_rows",
	} {
		if value, ok := gauges[name]; !ok || value != 0 {
			t.Fatalf("gauge %s = %d (present %t), want 0 recorded by the empty successful pass", name, value, ok)
		}
	}
}

// TestRepairCollectorInstanceProjectionsRecordsAckedDisabledGaugeOnSuccessOnly
// pins the gauge value of a pass that found acknowledged disabled rows, and
// that a pass whose candidate read fails records the error outcome and leaves
// the gauge unmeasured.
func TestRepairCollectorInstanceProjectionsRecordsAckedDisabledGaugeOnSuccessOnly(t *testing.T) {
	t.Parallel()

	const name = "eshu_dp_collector_instance_projection_acked_disabled_not_current_rows"
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	failed := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"d1", `{}`, sql.NullString{}}}},
			{Data: [][]any{{false}}},
			{Data: [][]any{{int64(0)}}},
			{FailWith: errors.New("boom")},
		},
		ExecResults: []sql.Result{fakeRowsAffected{n: 0}},
	}
	failedStore := NewWorkflowControlStore(failed)
	failedStore.Instruments = instruments
	if _, err := failedStore.RepairCollectorInstanceProjections(context.Background()); err == nil || !strings.Contains(err.Error(), "acknowledged disabled") {
		t.Fatalf("error = %v, want the wrapped candidate read failure", err)
	}
	if _, ok := collectProjectionGauges(t, reader)[name]; ok {
		t.Fatal("a failed pass recorded the acknowledged-disabled gauge, want it unmeasured")
	}

	ok := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{"d1", `{}`, sql.NullString{}}}},
			{Data: [][]any{{true}}},
			{Data: [][]any{{int64(0)}}},
			{Data: [][]any{{"git", "d1", "vendor_quota_exceeded"}}},
		},
		ExecResults: []sql.Result{fakeRowsAffected{n: 0}},
	}
	okStore := NewWorkflowControlStore(ok)
	okStore.Instruments = instruments
	if got, err := okStore.RepairCollectorInstanceProjections(context.Background()); err != nil || got.AckedDisabledNotCurrent != 1 || got.Suppressed != 1 {
		t.Fatalf("repair = %+v, %v, want suppressed=1 acked_disabled_not_current=1", got, err)
	}
	if value, present := collectProjectionGauges(t, reader)[name]; !present || value != 1 {
		t.Fatalf("gauge = %d (present %t), want 1", value, present)
	}
}

// collectProjectionGauges returns every unlabeled int64 gauge by name.
func collectProjectionGauges(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := map[string]int64{}
	for _, scopeMetrics := range collected.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if gauge, ok := m.Data.(metricdata.Gauge[int64]); ok {
				for _, point := range gauge.DataPoints {
					out[m.Name] = point.Value
				}
			}
		}
	}
	return out
}
