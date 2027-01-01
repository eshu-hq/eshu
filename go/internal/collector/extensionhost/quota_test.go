// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func TestNextClaimedAdmitsFactsExactlyAtGenerationQuota(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	facts := nScorecardFacts(item, 2)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	source := mustNewSourceWithManifest(t, quotaManifest(2), runner, &recordingStatusRecorder{})

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err != nil {
		t.Fatalf("NextClaimed() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("NextClaimed() ok = false, want true")
	}
	if got, want := len(collectFacts(t, collected)), 2; got != want {
		t.Fatalf("emitted facts = %d, want %d", got, want)
	}
}

func TestNextClaimedFailsClosedWhenFactsExceedGenerationQuota(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	facts := nScorecardFacts(item, 3)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	source := mustNewSourceWithManifest(t, quotaManifest(2), runner, &recordingStatusRecorder{})

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want fact quota exceeded")
	}
	if ok {
		t.Fatal("NextClaimed() ok = true, want false")
	}
	if collected.Facts != nil {
		t.Fatal("NextClaimed() returned a fact stream after quota abort")
	}
	var quotaErr *FactQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("NextClaimed() error = %v, want *FactQuotaExceededError", err)
	}
	if quotaErr.Limit != 2 || quotaErr.Observed != 3 {
		t.Fatalf("FactQuotaExceededError = %+v, want limit 2 observed 3", quotaErr)
	}
	assertFailure(t, err, FailureClassInvalidResult, true)
}

func TestCollectPagesFailsClosedBeforeExceedingGenerationQuota(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	page0 := nScorecardFacts(item, 2)
	page1 := nScorecardFacts(item, 1)
	page1[0].StableKey = "scorecard:repo-eshu:page1"
	page1[0].SourceRef.FactKey = page1[0].StableKey
	page2 := nScorecardFacts(item, 1)
	page2[0].StableKey = "scorecard:repo-eshu:page2"
	page2[0].SourceRef.FactKey = page2[0].StableKey
	runner := &scriptRunner{calls: []CallResult{
		pagedCall(item, page0, &ResultPage{More: true, Cursor: "c1", PageIndex: 0, TotalFacts: 4}),
		pagedCall(item, page1, &ResultPage{More: true, Cursor: "c2", PageIndex: 1, TotalFacts: 4}),
		pagedCall(item, page2, &ResultPage{More: false, PageIndex: 2, TotalFacts: 4}),
	}}
	source, err := NewSource(Config{
		Manifest:            quotaManifestV1Alpha3(2),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v, want nil", err)
	}

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want fact quota exceeded")
	}
	if ok {
		t.Fatal("NextClaimed() ok = true, want false")
	}
	if collected.Facts != nil {
		t.Fatal("NextClaimed() returned a fact stream after quota abort")
	}
	var quotaErr *FactQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("NextClaimed() error = %v, want *FactQuotaExceededError", err)
	}
	if len(runner.requests) != 2 {
		t.Fatalf("paged runner calls = %d, want 2 (abort on the page that exceeds)", len(runner.requests))
	}
}

func TestNextClaimedRecordsFactQuotaAbortMetric(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	item := testWorkItem()
	facts := nScorecardFacts(item, 3)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	source, err := NewSource(Config{
		Manifest:            quotaManifest(2),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
		Instruments:         inst,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v, want nil", err)
	}

	_, _, err = source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want fact quota exceeded")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	got := int64(0)
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_component_extension_fact_quota_aborts_total" {
				continue
			}
			found = true
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				attrs := map[string]string{}
				for _, kv := range dp.Attributes.ToSlice() {
					attrs[string(kv.Key)] = kv.Value.AsString()
					if kv.Key != "collector_kind" {
						t.Fatalf("unexpected metric label %q", kv.Key)
					}
				}
				if attrs["collector_kind"] != "repo" {
					t.Fatalf("collector_kind = %q, want repo", attrs["collector_kind"])
				}
				got += dp.Value
			}
		}
	}
	if !found {
		t.Fatal("eshu_dp_component_extension_fact_quota_aborts_total missing after quota abort")
	}
	if got != 1 {
		t.Fatalf("fact quota abort count = %d, want 1", got)
	}
}

func TestNextClaimedDoesNotRecordFactQuotaAbortMetricWhenAdmitted(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}

	item := testWorkItem()
	facts := nScorecardFacts(item, 2)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	source, err := NewSource(Config{
		Manifest:            quotaManifest(2),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
		Instruments:         inst,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v, want nil", err)
	}

	if _, ok, err := source.NextClaimed(context.Background(), item); err != nil || !ok {
		t.Fatalf("NextClaimed() = (_, %v, %v), want admitted generation", ok, err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_component_extension_fact_quota_aborts_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				if dp.Value != 0 {
					t.Fatalf("fact quota abort count = %d, want 0 on admitted generation", dp.Value)
				}
			}
		}
	}
}

func TestNextClaimedEnforcesStricterOperatorFactQuotaOverride(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	facts := nScorecardFacts(item, 3)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	override := 2
	source, err := NewSource(Config{
		Manifest:            quotaManifest(5),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
		QuotaOverride:       component.Quota{MaxFactsPerGeneration: &override},
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v, want nil", err)
	}

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err == nil {
		t.Fatal("NextClaimed() error = nil, want operator quota override abort")
	}
	if ok {
		t.Fatal("NextClaimed() ok = true, want false")
	}
	if collected.Facts != nil {
		t.Fatal("NextClaimed() returned a fact stream after quota abort")
	}
	var quotaErr *FactQuotaExceededError
	if !errors.As(err, &quotaErr) {
		t.Fatalf("NextClaimed() error = %v, want *FactQuotaExceededError", err)
	}
	if quotaErr.Limit != 2 || quotaErr.Observed != 3 {
		t.Fatalf("FactQuotaExceededError = %+v, want limit 2 observed 3", quotaErr)
	}
}

func TestNextClaimedAdmitsFactsAtOperatorFactQuotaOverride(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	facts := nScorecardFacts(item, 2)
	runner := &recordingRunner{result: completeResult(item, facts...)}
	override := 2
	source, err := NewSource(Config{
		Manifest:            quotaManifest(5),
		CollectorInstanceID: "scorecard-instance",
		ScopeKind:           scope.KindRepository,
		ConfigHandle:        "cfg-scorecard",
		Config:              map[string]any{"fixture": "scorecard"},
		Runner:              runner,
		StatusRecorder:      &recordingStatusRecorder{},
		Clock:               testObservedAt,
		QuotaOverride:       component.Quota{MaxFactsPerGeneration: &override},
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v, want nil", err)
	}

	collected, ok, err := source.NextClaimed(context.Background(), item)
	if err != nil {
		t.Fatalf("NextClaimed() error = %v, want nil", err)
	}
	if !ok {
		t.Fatal("NextClaimed() ok = false, want true")
	}
	if got, want := len(collectFacts(t, collected)), 2; got != want {
		t.Fatalf("emitted facts = %d, want %d", got, want)
	}
}

func quotaManifest(limit int) component.Manifest {
	manifest := testManifest()
	manifest.Spec.Quotas = component.Quota{MaxFactsPerGeneration: &limit}
	return manifest
}

func quotaManifestV1Alpha3(limit int) component.Manifest {
	manifest := quotaManifest(limit)
	manifest.Spec.Runtime.SDKProtocol = component.CollectorSDKProtocolV1Alpha3
	return manifest
}

func nScorecardFacts(item workflow.WorkItem, n int) []sdkcollector.Fact {
	facts := make([]sdkcollector.Fact, n)
	for i := 0; i < n; i++ {
		fact := testSDKFact(item)
		fact.StableKey = fmt.Sprintf("scorecard:repo-eshu:%d", i)
		fact.SourceRef.FactKey = fact.StableKey
		fact.SourceRef.RecordID = fact.StableKey
		facts[i] = fact
	}
	return facts
}
