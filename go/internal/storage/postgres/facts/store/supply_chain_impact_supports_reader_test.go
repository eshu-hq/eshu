// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func supportsReaderMetrics(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	return inst, reader
}

// supportsReadSeries returns the eshu_dp_supply_chain_impact_supports_reads_total
// value for one reader and outcome, 0 when the series was never written.
func supportsReadSeries(t *testing.T, reader *sdkmetric.ManualReader, source, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_supports_reads_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("reads_total data = %T, want Sum[int64]", m.Data)
			}
			for _, p := range sum.DataPoints {
				gotSource, _ := p.Attributes.Value(attribute.Key("source"))
				gotOutcome, _ := p.Attributes.Value(attribute.Key("outcome"))
				if gotSource.AsString() == source && gotOutcome.AsString() == outcome {
					total += p.Value
				}
			}
		}
	}
	return total
}

// TestSupportsReadersCountServedOnce pins that each reducer loader counts one
// served read per load, under its own reader label.
func TestSupportsReadersCountServedOnce(t *testing.T) {
	t.Parallel()

	t.Run("service vulnerability advisory loader", func(t *testing.T) {
		inst, reader := supportsReaderMetrics(t)
		store := serviceevidence.NewServiceVulnerabilityAdvisoryLoader(&fakeExecQueryer{queryResponses: []queueFakeRows{{}}}, inst)
		if _, err := store.GetSupplyChainAdvisoriesForRepos(context.Background(), []string{"repo-a"}); err != nil {
			t.Fatalf("GetSupplyChainAdvisoriesForRepos() error = %v, want nil", err)
		}
		if got := supportsReadSeries(t, reader, telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory, telemetry.SupplyChainImpactSupportsReadServed); got != 1 {
			t.Fatalf("served = %d, want 1", got)
		}
	})
	t.Run("security alert reconciliation loader", func(t *testing.T) {
		inst, reader := supportsReaderMetrics(t)
		store := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{}, {}}})
		store.instruments = inst
		if _, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
			securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}); err != nil {
			t.Fatalf("ListActiveSecurityAlertReconciliationFacts() error = %v, want nil", err)
		}
		if got := supportsReadSeries(t, reader, telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation, telemetry.SupplyChainImpactSupportsReadServed); got != 1 {
			t.Fatalf("served = %d, want 1", got)
		}
	})
}

// supportsDrainRawRowPoints returns the data points of the drain raw-rows
// histogram for one reader.
func supportsDrainRawRowPoints(t *testing.T, reader *sdkmetric.ManualReader, source string) []metricdata.HistogramDataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var points []metricdata.HistogramDataPoint[int64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_supports_drain_raw_rows" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[int64])
			if !ok {
				t.Fatalf("drain_raw_rows data = %T, want Histogram[int64]", m.Data)
			}
			for _, p := range hist.DataPoints {
				if got, _ := p.Attributes.Value(attribute.Key("source")); got.AsString() == source {
					points = append(points, p)
				}
			}
		}
	}
	return points
}

// TestSupportsDrainRecordsRawRowsPerReader pins the hot-key telemetry (ruling
// arbiter-hotkey-page.md decision 9): one drain records one histogram point under
// its reader, carrying the RAW rows it read (here 2 raw rows, 1 active).
func TestSupportsDrainRecordsRawRowsPerReader(t *testing.T) {
	t.Parallel()

	inst, reader := supportsReaderMetrics(t)
	store := serviceevidence.NewServiceVulnerabilityAdvisoryLoader(&fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{
			supportsPageRowForTest("fact-1", false, ""),
			supportsPageRowForTest("fact-2", true, `{"repository_id":"repo-a"}`),
		}},
	}}, inst)
	if _, err := store.GetSupplyChainAdvisoriesForRepos(context.Background(), []string{"repo-a"}); err != nil {
		t.Fatalf("GetSupplyChainAdvisoriesForRepos() error = %v, want nil", err)
	}
	points := supportsDrainRawRowPoints(t, reader, telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory)
	if len(points) != 1 || points[0].Count != 1 || points[0].Sum != 2 {
		t.Fatalf("drain raw rows points = %+v, want one point of one drain summing 2 raw rows", points)
	}
}

// TestSupportsDrainRecordsDurationPerReader pins the drain duration histogram
// (ruling arbiter-b2c-wal-repo-arm.md decision 8): one point per drain under its
// reader.
func TestSupportsDrainRecordsDurationPerReader(t *testing.T) {
	t.Parallel()

	inst, reader := supportsReaderMetrics(t)
	store := serviceevidence.NewServiceVulnerabilityAdvisoryLoader(&fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{supportsPageRowForTest("fact-2", true, `{"repository_id":"repo-a"}`)}},
	}}, inst)
	if _, err := store.GetSupplyChainAdvisoriesForRepos(context.Background(), []string{"repo-a"}); err != nil {
		t.Fatalf("GetSupplyChainAdvisoriesForRepos() error = %v, want nil", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var points int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_supports_drain_duration_seconds" {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("drain_duration data = %T, want Histogram[float64]", m.Data)
			}
			for _, p := range hist.DataPoints {
				if got, _ := p.Attributes.Value(attribute.Key("source")); got.AsString() == telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory {
					points += int64(p.Count)
				}
			}
		}
	}
	if points != 1 {
		t.Fatalf("drain duration points = %d, want 1 (one drain)", points)
	}
}

// TestSupportsDrainRecordsOneSamplePerServiceCatalogCall pins that a service-catalog
// call of several repositories, each its own drain, records ONE drain sample: the
// raw rows and duration of the whole call, so the per-call return triggers of the
// ruling read off the histograms and the large-drain log line.
func TestSupportsDrainRecordsOneSamplePerServiceCatalogCall(t *testing.T) {
	t.Parallel()

	inst, reader := supportsReaderMetrics(t)
	store := serviceevidence.NewServiceVulnerabilityAdvisoryLoader(&fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{
			supportsPageRowForTest("fact-1", true, `{"repository_id":"repo-a"}`),
			supportsPageRowForTest("fact-2", false, ""),
		}},
		{rows: [][]any{supportsPageRowForTest("fact-3", true, `{"repository_id":"repo-b"}`)}},
		{rows: [][]any{
			supportsPageRowForTest("fact-4", true, `{"repository_id":"repo-c"}`),
			supportsPageRowForTest("fact-5", true, `{"repository_id":"repo-c"}`),
			supportsPageRowForTest("fact-6", false, ""),
		}},
	}}, inst)
	if _, err := store.GetSupplyChainAdvisoriesForRepos(context.Background(), []string{"repo-a", "repo-b", "repo-c"}); err != nil {
		t.Fatalf("GetSupplyChainAdvisoriesForRepos() error = %v, want nil", err)
	}
	points := supportsDrainRawRowPoints(t, reader, telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory)
	if len(points) != 1 || points[0].Count != 1 || points[0].Sum != 6 {
		t.Fatalf("drain raw rows points = %+v, want one sample of one call summing 6 raw rows over its three repositories", points)
	}
}

// TestSupportsDrainRecordsPartialSampleWhenAServiceCallFails pins the failure path of
// the call-level sample: repository a is read, repository b fails, and the call
// still records one sample of the rows it read before failing, with outcome failed.
func TestSupportsDrainRecordsPartialSampleWhenAServiceCallFails(t *testing.T) {
	t.Parallel()

	var fullPage [][]any
	for i := 0; i < pgshared.ListFactsByKindPageSize; i++ {
		fullPage = append(fullPage, supportsPageRowForTest(fmt.Sprintf("fact-b-%04d", i), false, ""))
	}
	inst, reader := supportsReaderMetrics(t)
	store := serviceevidence.NewServiceVulnerabilityAdvisoryLoader(&fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{
			supportsPageRowForTest("fact-1", true, `{"repository_id":"repo-a"}`),
			supportsPageRowForTest("fact-2", false, ""),
		}},
		{rows: fullPage}, // repository b: a full raw page, so its drain continues
		{err: errors.New("deadline exceeded")},
	}}, inst)
	if _, err := store.GetSupplyChainAdvisoriesForRepos(context.Background(), []string{"repo-a", "repo-b"}); err == nil {
		t.Fatal("GetSupplyChainAdvisoriesForRepos() error = nil, want the page failure")
	}
	// 2 raw rows of repository a plus the 500 of repository b's first page, read
	// before its second page failed.
	want := int64(2 + pgshared.ListFactsByKindPageSize)
	points := supportsDrainRawRowPoints(t, reader, telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory)
	if len(points) != 1 || points[0].Count != 1 || points[0].Sum != want {
		t.Fatalf("drain raw rows points = %+v, want one sample summing the %d raw rows read before the failure", points, want)
	}
	if got := supportsReadSeries(t, reader, telemetry.SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory, telemetry.SupplyChainImpactSupportsReadFailed); got != 1 {
		t.Fatalf("failed = %d, want 1", got)
	}
}

// TestReconciliationDrainRecordsPartialSampleWhenASupportsPageFails pins the same
// path for the reconciliation loader's supports drain: one full page of 500 raw rows
// is read and the next page fails, so the sample carries the 500 rows and failed
// counts one.
func TestReconciliationDrainRecordsPartialSampleWhenASupportsPageFails(t *testing.T) {
	t.Parallel()

	var full [][]any
	for i := 0; i < pgshared.ListFactsByKindPageSize; i++ {
		full = append(full, supportsPageRowForTest(fmt.Sprintf("fact-%04d", i), false, ""))
	}
	inst, reader := supportsReaderMetrics(t)
	store := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: nil}, // the fact stream: empty
		{rows: full},
		{err: errors.New("deadline exceeded")},
	}})
	store.instruments = inst
	if _, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(),
		securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}); err == nil {
		t.Fatal("ListActiveSecurityAlertReconciliationFacts() error = nil, want the page failure")
	}
	points := supportsDrainRawRowPoints(t, reader, telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation)
	if len(points) != 1 || points[0].Count != 1 || points[0].Sum != int64(pgshared.ListFactsByKindPageSize) {
		t.Fatalf("drain raw rows points = %+v, want one sample of the %d raw rows read before the failure", points, pgshared.ListFactsByKindPageSize)
	}
	if got := supportsReadSeries(t, reader, telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation, telemetry.SupplyChainImpactSupportsReadFailed); got != 1 {
		t.Fatalf("failed = %d after the supports page failure, want 1", got)
	}
}

// TestOnlySupportsReadFailuresCountAsFailedReads pins the failed outcome of
// eshu_dp_supply_chain_impact_supports_reads_total: a failure of the alert and
// consumption fact stream is not a supports read and counts nothing; a failure of
// the supports drain counts one.
func TestOnlySupportsReadFailuresCountAsFailedReads(t *testing.T) {
	t.Parallel()

	filter := securityalert.SecurityAlertReconciliationFactFilter{RepositoryIDs: []string{"acme/app"}}
	source := telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation
	t.Run("fact stream failure", func(t *testing.T) {
		inst, reader := supportsReaderMetrics(t)
		store := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{
			{err: errors.New("fact stream boom")},
		}})
		store.instruments = inst
		if _, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(), filter); err == nil {
			t.Fatal("error = nil, want the fact stream failure")
		}
		if got := supportsReadSeries(t, reader, source, telemetry.SupplyChainImpactSupportsReadFailed); got != 0 {
			t.Fatalf("failed = %d after a fact-stream failure, want 0: it is not a supports read", got)
		}
	})
	t.Run("supports drain failure", func(t *testing.T) {
		inst, reader := supportsReaderMetrics(t)
		store := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{
			{rows: nil}, {err: errors.New("supports boom")},
		}})
		store.instruments = inst
		if _, err := store.ListActiveSecurityAlertReconciliationFacts(context.Background(), filter); err == nil {
			t.Fatal("error = nil, want the supports failure")
		}
		if got := supportsReadSeries(t, reader, source, telemetry.SupplyChainImpactSupportsReadFailed); got != 1 {
			t.Fatalf("failed = %d after a supports failure, want 1", got)
		}
	})
}
