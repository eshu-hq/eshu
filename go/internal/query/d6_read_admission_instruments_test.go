// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// successSupplyWireStore is a ReadStore stub whose every statement succeeds
// with no rows, so an admission read driven through it proves the telemetry
// path (counter increment, duration sample) without a database.
type successSupplyWireStore struct{}

func (successSupplyWireStore) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return successSupplyWireRows{}, nil
}

func (successSupplyWireStore) QueryRowContext(context.Context, string, ...any) db.Row {
	return successSupplyWireRow{}
}

func (successSupplyWireStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return successSupplyWireTx{}, nil
}

type successSupplyWireRows struct{}

func (successSupplyWireRows) Next() bool        { return false }
func (successSupplyWireRows) Scan(...any) error { return nil }
func (successSupplyWireRows) Err() error        { return nil }
func (successSupplyWireRows) Close() error      { return nil }

type successSupplyWireRow struct{}

func (successSupplyWireRow) Scan(...any) error { return nil }

type successSupplyWireTx struct{ successSupplyWireStore }

func (successSupplyWireTx) Commit() error   { return nil }
func (successSupplyWireTx) Rollback() error { return nil }

var (
	_ db.ReadStore       = successSupplyWireStore{}
	_ db.ReadTransaction = successSupplyWireTx{}
)

// supplyWireInstrumentsHarness mirrors impact's routeTelemetryHarness: a
// ManualReader-backed instruments stack so the test observes the exact
// counter and histogram the admission read records.
func supplyWireInstrumentsHarness(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("d6-read-admission-wire-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

// supplyWireRouteCounts reads eshu_dp_supply_chain_impact_read_route_total by
// route, asserting every datapoint carries only the route label.
func supplyWireRouteCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			if record.Name != "eshu_dp_supply_chain_impact_read_route_total" {
				continue
			}
			sum, ok := record.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("counter data = %T, want Sum[int64]", record.Data)
			}
			for _, point := range sum.DataPoints {
				if point.Attributes.Len() != 1 {
					t.Fatalf("datapoint attributes = %d, want 1 (route)", point.Attributes.Len())
				}
				route, _ := point.Attributes.Value("route")
				out[route.AsString()] += point.Value
			}
		}
	}
	return out
}

// supplyWireDurationCounts reads the sample count of
// eshu_dp_supply_chain_impact_read_duration_seconds by route.
func supplyWireDurationCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]uint64{}
	for _, scope := range rm.ScopeMetrics {
		for _, record := range scope.Metrics {
			if record.Name != "eshu_dp_supply_chain_impact_read_duration_seconds" {
				continue
			}
			histogram, ok := record.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("histogram data = %T, want Histogram[float64]", record.Data)
			}
			for _, point := range histogram.DataPoints {
				if point.Attributes.Len() != 1 {
					t.Fatalf("datapoint attributes = %d, want 1 (route)", point.Attributes.Len())
				}
				route, _ := point.Attributes.Value("route")
				out[route.AsString()] += point.Count
			}
		}
	}
	return out
}

// TestSupplyChainReadAdmissionWiresInstruments proves the #11668 D6 admission
// carries the telemetry stack to all five instrumented family stores
// (aggregate, finding, grouped, explanation, advisory catalog): the composed
// stores hold the exact instruments handle, and one winners-route list read
// through the admission increments the per-route counter and records one
// duration sample.
func TestSupplyChainReadAdmissionWiresInstruments(t *testing.T) {
	t.Parallel()

	instruments, reader := supplyWireInstrumentsHarness(t)
	admission := NewSupplyChainReadAdmissionWithReadStore(successSupplyWireStore{}, true, true, nil, instruments)
	if admission == nil {
		t.Fatal("NewSupplyChainReadAdmissionWithReadStore() = nil, want a SupplyChainReadAdmission bound to the guarded store")
	}
	impl, ok := admission.(*supplyChainReadAdmission)
	if !ok {
		t.Fatalf("admission = %T, want *supplyChainReadAdmission", admission)
	}
	if got := impl.AggregateStore.(impact.PostgresAggregateStore).Instruments; got != instruments {
		t.Errorf("AggregateStore.Instruments = %p, want %p", got, instruments)
	}
	if got := impl.FindingStore.(impact.PostgresFindingStore).Instruments; got != instruments {
		t.Errorf("FindingStore.Instruments = %p, want %p", got, instruments)
	}
	if got := impl.ExplanationStore.(impact.PostgresFindingStore).Instruments; got != instruments {
		t.Errorf("ExplanationStore.Instruments = %p, want %p", got, instruments)
	}
	if got := impl.GroupedInventoryStore.(impact.PostgresGroupedInventoryStore).Instruments; got != instruments {
		t.Errorf("GroupedInventoryStore.Instruments = %p, want %p", got, instruments)
	}
	if got := impl.CatalogStore.(advisory.PostgresCatalogStore).Instruments; got != instruments {
		t.Errorf("CatalogStore.Instruments = %p, want %p", got, instruments)
	}

	if _, err := admission.ListSupplyChainImpactFindings(
		context.Background(),
		impact.FindingFilter{Limit: 10, Status: "affected_exact"},
	); err != nil {
		t.Fatalf("ListSupplyChainImpactFindings = %v, want nil error over the success store", err)
	}
	if counts := supplyWireRouteCounts(t, reader); len(counts) != 1 || counts[string(impact.RouteWinners)] != 1 {
		t.Fatalf("route counter = %v, want exactly one count for %q", counts, impact.RouteWinners)
	}
	if durations := supplyWireDurationCounts(t, reader); len(durations) != 1 || durations[string(impact.RouteWinners)] != 1 {
		t.Fatalf("read-duration samples = %v, want exactly one sample for %q", durations, impact.RouteWinners)
	}
}

// TestSupplyChainReadAdmissionNilInstrumentsStaysSafe proves the nil-tolerant
// seam: an admission built without the telemetry stack leaves every
// instrumented store nil and still answers (nil instruments stay safe, per the
// arbiter ruling).
func TestSupplyChainReadAdmissionNilInstrumentsStaysSafe(t *testing.T) {
	t.Parallel()

	admission := NewSupplyChainReadAdmissionWithReadStore(successSupplyWireStore{}, true, true, nil, nil)
	if admission == nil {
		t.Fatal("NewSupplyChainReadAdmissionWithReadStore(nil instruments) = nil, want an admission")
	}
	impl, ok := admission.(*supplyChainReadAdmission)
	if !ok {
		t.Fatalf("admission = %T, want *supplyChainReadAdmission", admission)
	}
	if got := impl.AggregateStore.(impact.PostgresAggregateStore).Instruments; got != nil {
		t.Errorf("AggregateStore.Instruments = %p, want nil", got)
	}
	if got := impl.FindingStore.(impact.PostgresFindingStore).Instruments; got != nil {
		t.Errorf("FindingStore.Instruments = %p, want nil", got)
	}
	if got := impl.ExplanationStore.(impact.PostgresFindingStore).Instruments; got != nil {
		t.Errorf("ExplanationStore.Instruments = %p, want nil", got)
	}
	if got := impl.GroupedInventoryStore.(impact.PostgresGroupedInventoryStore).Instruments; got != nil {
		t.Errorf("GroupedInventoryStore.Instruments = %p, want nil", got)
	}
	if got := impl.CatalogStore.(advisory.PostgresCatalogStore).Instruments; got != nil {
		t.Errorf("CatalogStore.Instruments = %p, want nil", got)
	}
	if _, err := admission.ListSupplyChainImpactFindings(
		context.Background(),
		impact.FindingFilter{Limit: 10, Status: "affected_exact"},
	); err != nil {
		t.Fatalf("ListSupplyChainImpactFindings with nil instruments = %v, want nil error", err)
	}
}
