// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/affected"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestSplitValueFlowRefreshAckIntentsFailsOpenOnMissingResult is the #6884 P2
// regression: a refresh-producer intent with no paired entry in results must
// emit (fail-open), not degrade to the zero Result and suppress the refresh.
// A silent missed refresh is the worse outcome per the #6785 design; the
// production call site always pairs results, so a missing entry is a future
// caller bug that must surface as a bounded spurious refresh, never as a
// starved fixpoint.
func TestSplitValueFlowRefreshAckIntentsFailsOpenOnMissingResult(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	intent := func(id string, domain reducercontract.Domain) reducercontract.Intent {
		return reducercontract.Intent{IntentID: id, Domain: domain, ClaimedAt: &now}
	}
	intents := []reducercontract.Intent{
		intent("w-paired-emit", reducer.DomainWorkloadMaterialization),
		intent("w-paired-hold", reducer.DomainWorkloadMaterialization),
		intent("w-missing-result", reducer.DomainWorkloadMaterialization),
		intent("w-unrelated", reducer.DomainCICDRunCorrelation),
	}
	results := map[string]reducercontract.Result{
		"w-paired-emit": {CanonicalWrites: 4, SubSignals: map[string]float64{affected.RefreshAffectedReposSignal: 1}},
		"w-paired-hold": {CanonicalWrites: 4, SubSignals: map[string]float64{affected.RefreshAffectedReposSignal: 0}},
	}

	kept, groups := splitValueFlowRefreshAckIntents(intents, results)

	if len(kept) != 1 || kept[0].IntentID != "w-unrelated" {
		t.Fatalf("kept = %v, want only the non-producer intent", kept)
	}
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1 workload-materialization group", len(groups))
	}
	emit := map[string]bool{}
	for _, id := range groups[0].emitIDs {
		emit[id] = true
	}
	for _, id := range []string{"w-paired-emit", "w-missing-result"} {
		if !emit[id] {
			t.Errorf("emitIDs = %v, want %s to emit", groups[0].emitIDs, id)
		}
	}
	if emit["w-paired-hold"] {
		t.Errorf("emitIDs = %v, explicit-zero hold item must not emit", groups[0].emitIDs)
	}
	if len(groups[0].ids) != 3 {
		t.Errorf("group ids = %v, every producer item still ACKs", groups[0].ids)
	}
}

// TestSplitValueFlowRefreshAckIntentsRoutesCodeFunctionSummary is the #6923
// regression: code_function_summary is the fifth value-flow refresh
// producer, so its intents must be pulled into their own ACK group — not
// left in the unrelated "kept" tail — with the same paired/fail-open emit
// rule as the other four producers.
func TestSplitValueFlowRefreshAckIntentsRoutesCodeFunctionSummary(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	intent := func(id string, domain reducercontract.Domain) reducercontract.Intent {
		return reducercontract.Intent{IntentID: id, Domain: domain, ClaimedAt: &now}
	}
	intents := []reducercontract.Intent{
		intent("s-paired-emit", reducer.DomainCodeFunctionSummary),
		intent("s-missing-result", reducer.DomainCodeFunctionSummary),
		intent("w-unrelated", reducer.DomainCICDRunCorrelation),
	}
	results := map[string]reducercontract.Result{
		"s-paired-emit": {CanonicalWrites: 2, SubSignals: map[string]float64{affected.RefreshAffectedReposSignal: 1}},
	}

	kept, groups := splitValueFlowRefreshAckIntents(intents, results)

	if len(kept) != 1 || kept[0].IntentID != "w-unrelated" {
		t.Fatalf("kept = %v, want only the non-producer intent", kept)
	}
	if len(groups) != 1 || groups[0].domain != reducer.DomainCodeFunctionSummary {
		t.Fatalf("groups = %+v, want one code_function_summary group", groups)
	}
	if len(groups[0].ids) != 2 {
		t.Fatalf("group ids = %v, want both code_function_summary items ACKed", groups[0].ids)
	}
	emit := map[string]bool{}
	for _, id := range groups[0].emitIDs {
		emit[id] = true
	}
	for _, id := range []string{"s-paired-emit", "s-missing-result"} {
		if !emit[id] {
			t.Errorf("emitIDs = %v, want %s to emit", groups[0].emitIDs, id)
		}
	}
}

func TestSplitValueFlowRefreshAckIntentsRoutesAWSResourceForDNSAndRefresh(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	intent := func(id string, domain reducercontract.Domain) reducercontract.Intent {
		return reducercontract.Intent{IntentID: id, Domain: domain, ClaimedAt: &now}
	}

	// CanonicalWrites > 0 with RefreshAffectedReposSignal=0 must still emit to
	// wake dns_record_materialization, with changedKeysUnbounded=false so Fanout
	// keeps code_value_flow_refresh suppressed.
	_, groupsZeroRefresh := splitValueFlowRefreshAckIntents(
		[]reducercontract.Intent{intent("aws-dns-only", reducer.DomainAWSResourceMaterialization)},
		map[string]reducercontract.Result{
			"aws-dns-only": {CanonicalWrites: 2, SubSignals: map[string]float64{affected.RefreshAffectedReposSignal: 0}},
		},
	)
	if len(groupsZeroRefresh) != 1 || len(groupsZeroRefresh[0].emitIDs) != 1 {
		t.Fatalf("zero-refresh AWS writes groups = %+v, want emit for DNS wakeup", groupsZeroRefresh)
	}
	if groupsZeroRefresh[0].changedKeysUnbounded {
		t.Fatal("zero-refresh AWS group unexpectedly set changedKeysUnbounded=true")
	}

	// CanonicalWrites == 0 with no retraction emits nothing.
	emptyRes := reducercontract.Result{
		CanonicalWrites: 0,
		SubSignals:      map[string]float64{affected.RefreshAffectedReposSignal: 0},
	}
	if shouldEmitAWSResourceCompletion(emptyRes) {
		t.Fatal("zero-write non-retracting AWS result unexpectedly passed shouldEmitAWSResourceCompletion")
	}
	_, groupsEmpty := splitValueFlowRefreshAckIntents(
		[]reducercontract.Intent{intent("aws-empty", reducer.DomainAWSResourceMaterialization)},
		map[string]reducercontract.Result{"aws-empty": emptyRes},
	)
	if len(groupsEmpty) != 1 || len(groupsEmpty[0].emitIDs) != 0 {
		t.Fatalf("zero-write AWS groups = %+v, want empty emitIDs", groupsEmpty)
	}

	// CanonicalWrites == 0 with explicit zero retraction emits nothing.
	zeroRetractRes := reducercontract.Result{
		CanonicalWrites: 0,
		SubSignals: map[string]float64{
			affected.RefreshAffectedReposSignal:   0,
			cloud.AWSResourceRetractedNodesSignal: 0,
		},
	}
	if shouldEmitAWSResourceCompletion(zeroRetractRes) {
		t.Fatal("zero-write zero-retraction AWS result unexpectedly passed shouldEmitAWSResourceCompletion")
	}

	// CanonicalWrites == 0 with retracted_nodes > 0 (destructive zero-write
	// generation) MUST emit a completion event so dns_record_materialization
	// wakes and retracts stale ROUTES_TO/IN_ZONE edges, while keeping
	// changedKeysUnbounded=false so code_value_flow_refresh stays suppressed.
	retractOnlyRes := reducercontract.Result{
		CanonicalWrites: 0,
		SubSignals: map[string]float64{
			affected.RefreshAffectedReposSignal:   0,
			cloud.AWSResourceRetractedNodesSignal: 2,
		},
	}
	if !shouldEmitAWSResourceCompletion(retractOnlyRes) {
		t.Fatal("zero-write retracting AWS result failed shouldEmitAWSResourceCompletion, want true")
	}
	if shouldEmitValueFlowRefresh(retractOnlyRes) {
		t.Fatal("zero-write retracting AWS result unexpectedly passed shouldEmitValueFlowRefresh")
	}
	_, groupsRetractOnly := splitValueFlowRefreshAckIntents(
		[]reducercontract.Intent{intent("aws-retract-only", reducer.DomainAWSResourceMaterialization)},
		map[string]reducercontract.Result{"aws-retract-only": retractOnlyRes},
	)
	if len(groupsRetractOnly) != 1 || len(groupsRetractOnly[0].emitIDs) != 1 || groupsRetractOnly[0].emitIDs[0] != "aws-retract-only" {
		t.Fatalf("retract-only AWS groups = %+v, want emitIDs=[aws-retract-only] for DNS wakeup", groupsRetractOnly)
	}
	if groupsRetractOnly[0].changedKeysUnbounded {
		t.Fatal("retract-only AWS group unexpectedly set changedKeysUnbounded=true")
	}

	// GCP and Cloudflare are cross-scope cloud completion producers for
	// DomainCloudflareResourceMaterialization and DomainDNSRecordMaterialization:
	// positive CanonicalWrites OR retracted_nodes > 0 emits, zero-write/zero-retract
	// suppresses, and neither is mistakenly placed in isValueFlowRefreshProducer.
	for _, domain := range []reducercontract.Domain{
		reducer.DomainGCPResourceMaterialization,
		reducercontract.DomainCloudflareResourceMaterialization,
	} {
		if isValueFlowRefreshProducer(domain) {
			t.Fatalf("%s must not enter isValueFlowRefreshProducer", domain)
		}
		keptCloud, cloudWriteGroups := splitValueFlowRefreshAckIntents(
			[]reducercontract.Intent{intent("cloud-write-"+string(domain), domain)},
			map[string]reducercontract.Result{"cloud-write-" + string(domain): {CanonicalWrites: 2}},
		)
		if len(keptCloud) != 0 || len(cloudWriteGroups) != 1 || len(cloudWriteGroups[0].emitIDs) != 1 {
			t.Fatalf("%s canonical writes did not emit completion event: kept=%d groups=%+v", domain, len(keptCloud), cloudWriteGroups)
		}
		_, cloudRetractGroups := splitValueFlowRefreshAckIntents(
			[]reducercontract.Intent{intent("cloud-retract-"+string(domain), domain)},
			map[string]reducercontract.Result{"cloud-retract-" + string(domain): {
				CanonicalWrites: 0,
				SubSignals:      map[string]float64{cloud.AWSResourceRetractedNodesSignal: 1},
			}},
		)
		if len(cloudRetractGroups) != 1 || len(cloudRetractGroups[0].emitIDs) != 1 {
			t.Fatalf("%s retracted-only run did not emit completion event: groups=%+v", domain, cloudRetractGroups)
		}
		_, cloudEmptyGroups := splitValueFlowRefreshAckIntents(
			[]reducercontract.Intent{intent("cloud-empty-"+string(domain), domain)},
			map[string]reducercontract.Result{"cloud-empty-" + string(domain): {CanonicalWrites: 0}},
		)
		if len(cloudEmptyGroups) != 1 || len(cloudEmptyGroups[0].emitIDs) != 0 {
			t.Fatalf("%s empty run unexpectedly emitted completion event: groups=%+v", domain, cloudEmptyGroups)
		}
	}
}
