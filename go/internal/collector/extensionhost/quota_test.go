// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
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
	runner := &scriptRunner{calls: []CallResult{
		pagedCall(item, page0, &ResultPage{More: true, Cursor: "c1", PageIndex: 0, TotalFacts: 3}),
		pagedCall(item, page1, &ResultPage{More: false, PageIndex: 1, TotalFacts: 3}),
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
