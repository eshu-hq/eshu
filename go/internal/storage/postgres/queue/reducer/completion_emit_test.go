// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	cicdrun "github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestCompletionEmitArgsBindsOneFlagPerGatedDomain pins the single-ack emit
// and changed-key bindings (#10972 PR-4, #11920): ci_cd and
// container_image_identity each bind (emit, digests, image_refs, repo_ids,
// unbounded), a missing verdict or missing changed keys fails open, and other
// domains bind nothing.
func TestCompletionEmitArgsBindsOneFlagPerGatedDomain(t *testing.T) {
	t.Parallel()

	empty := []string{}
	unchanged := reducercontract.Result{SubSignals: map[string]float64{cicdrun.CompletionChangedSignal: 0}}
	bounded := &reducercontract.CrossScopeChangedKeys{
		Digests:       []string{"SHA256:A"},
		ImageRefs:     []string{"GHCR.io/org/app:v1"},
		RepositoryIDs: []string{"repository:org/app"},
	}
	cases := []struct {
		name   string
		domain reducercontract.Domain
		result reducercontract.Result
		want   []any
	}{
		{"ci_cd unchanged", reducer.DomainCICDRunCorrelation, unchanged, []any{false, empty, empty, empty, true}},
		{
			"ci_cd changed bounded", reducer.DomainCICDRunCorrelation,
			reducercontract.Result{
				SubSignals:            map[string]float64{cicdrun.CompletionChangedSignal: 1},
				CrossScopeChangedKeys: bounded,
			},
			[]any{true, []string{"sha256:a"}, []string{"ghcr.io/org/app:v1"}, []string{"org/app"}, false},
		},
		{"ci_cd without verdict", reducer.DomainCICDRunCorrelation, reducercontract.Result{}, []any{true, empty, empty, empty, true}},
		{"identity without verdict", reducer.DomainContainerImageIdentity, reducercontract.Result{}, []any{true, empty, empty, empty, true}},
		{"ungated domain", reducer.DomainWorkloadMaterialization, unchanged, nil},
	}
	for _, tc := range cases {
		got := completionEmitArgs(reducercontract.Intent{Domain: tc.domain}, tc.result)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: args = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestCICDCompletionEmitIDsFailsOpen pins the batch ack ids: an unchanged
// paired result is left out, a changed one and an unpaired item emit.
func TestCICDCompletionEmitIDsFailsOpen(t *testing.T) {
	t.Parallel()

	intents := []reducercontract.Intent{{IntentID: "unchanged"}, {IntentID: "changed"}, {IntentID: "unpaired"}}
	results := map[string]reducercontract.Result{
		"unchanged": {SubSignals: map[string]float64{cicdrun.CompletionChangedSignal: 0}},
		"changed":   {SubSignals: map[string]float64{cicdrun.CompletionChangedSignal: 1}},
	}
	got := cicdCompletionEmitIDs(intents, results)
	if want := []string{"changed", "unpaired"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("emit ids = %v, want %v", got, want)
	}
}

// TestCICDCompletionOwedAttemptQueryShape pins the #11966 SQL contract across
// mark, single-ack, and batch-ack: the owed marker records the earliest
// unacknowledged attempt timestamp, both acks strip both payload keys, and only
// a prior-attempt (or non-emitting) owed marker forces changed_keys_unbounded.
func TestCICDCompletionOwedAttemptQueryShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"cicd_completion_owed_attempt",
		"WHEN COALESCE(payload->>'cicd_completion_owed', '') = 'true'",
		"YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"",
	} {
		if !strings.Contains(markCICDCompletionOwedQuery, want) {
			t.Errorf("markCICDCompletionOwedQuery missing %q", want)
		}
	}
	for _, want := range []string{
		"cicd_completion_owed_attempt",
		"owed_prior",
		"work.payload - 'cicd_completion_owed' - 'cicd_completion_owed_attempt'",
		"EXISTS (SELECT 1 FROM owed WHERE owed_prior OR NOT $5::boolean)",
	} {
		if !strings.Contains(AckCICDRunCorrelationReducerWorkQuery, want) {
			t.Errorf("AckCICDRunCorrelationReducerWorkQuery missing %q", want)
		}
	}
	now := time.Now().UTC()
	batchSQL, _ := ackCICDRunCorrelationReducerWorkBatchQueryWithKeys(
		now, "owner", []reducercontract.Intent{{IntentID: "w1", ClaimedAt: &now}}, []string{"w1"},
		reducercontract.CrossScopeChangedKeys{Digests: []string{}, ImageRefs: []string{}, RepositoryIDs: []string{}},
	)
	for _, want := range []string{
		"cicd_completion_owed_attempt",
		"owed_prior",
		"work.payload - 'cicd_completion_owed' - 'cicd_completion_owed_attempt'",
		"bool_or(locked_work.owed_prior OR (locked_work.owed AND NOT COALESCE(acknowledged.work_item_id = ANY($5::text[]), FALSE)))",
	} {
		if !strings.Contains(batchSQL, want) {
			t.Errorf("ackCICDRunCorrelationReducerWorkBatchQueryWithKeys missing %q", want)
		}
	}
}

func TestCompletionEmitSupersededSuppressedSingleAndMixedBatch(t *testing.T) {
	t.Parallel()

	superseded := reducercontract.Result{Status: reducercontract.ResultStatusSuperseded}
	for _, domain := range []reducercontract.Domain{
		reducer.DomainContainerImageIdentity,
		reducer.DomainCICDRunCorrelation,
	} {
		args := completionEmitArgs(reducercontract.Intent{Domain: domain}, superseded)
		if len(args) != 5 || args[0] != false {
			t.Fatalf("completionEmitArgs(%s, superseded) = %v, want emit=false", domain, args)
		}
	}

	// Container image identity: superseded-only and mixed batch with bounded emitter.
	idIntents := []reducercontract.Intent{{IntentID: "sup"}, {IntentID: "emit"}}
	idResults := map[string]reducercontract.Result{
		"sup": {Status: reducercontract.ResultStatusSuperseded},
		"emit": {
			Status:                reducercontract.ResultStatusSucceeded,
			SubSignals:            containerimage.WithSupportChangedSignal(nil, true),
			CrossScopeChangedKeys: reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:a"}, []string{"ghcr.io/org/a:1"}, nil, false),
		},
	}
	idEmitOnlySup := identityCompletionEmitIDs([]reducercontract.Intent{{IntentID: "sup"}}, idResults)
	if len(idEmitOnlySup) != 0 {
		t.Fatalf("identityCompletionEmitIDs(superseded-only) = %v, want empty", idEmitOnlySup)
	}
	if merged := mergeEmittingChangedKeys(idEmitOnlySup, idResults); merged.Unbounded {
		t.Fatalf("mergeEmittingChangedKeys(superseded-only) = %+v, want Unbounded=false", merged)
	}
	idEmitMixed := identityCompletionEmitIDs(idIntents, idResults)
	if !reflect.DeepEqual(idEmitMixed, []string{"emit"}) {
		t.Fatalf("identityCompletionEmitIDs(mixed) = %v, want [emit]", idEmitMixed)
	}
	idMergedMixed := mergeEmittingChangedKeys(idEmitMixed, idResults)
	if idMergedMixed.Unbounded || !reflect.DeepEqual(idMergedMixed.Digests, []string{"sha256:a"}) {
		t.Fatalf("mergeEmittingChangedKeys(identity mixed) = %+v, want bounded [sha256:a]", idMergedMixed)
	}

	// CI/CD run correlation: superseded-only and mixed batch with bounded emitter.
	cicdIntents := []reducercontract.Intent{{IntentID: "sup"}, {IntentID: "emit"}}
	cicdResults := map[string]reducercontract.Result{
		"sup": {Status: reducercontract.ResultStatusSuperseded},
		"emit": {
			Status:                reducercontract.ResultStatusSucceeded,
			SubSignals:            map[string]float64{cicdrun.CompletionChangedSignal: 1},
			CrossScopeChangedKeys: reducercontract.BuildCrossScopeChangedKeys([]string{"sha256:b"}, nil, []string{"org/b"}, false),
		},
	}
	cicdEmitOnlySup := cicdCompletionEmitIDs([]reducercontract.Intent{{IntentID: "sup"}}, cicdResults)
	if len(cicdEmitOnlySup) != 0 {
		t.Fatalf("cicdCompletionEmitIDs(superseded-only) = %v, want empty", cicdEmitOnlySup)
	}
	if merged := mergeEmittingChangedKeys(cicdEmitOnlySup, cicdResults); merged.Unbounded {
		t.Fatalf("mergeEmittingChangedKeys(cicd superseded-only) = %+v, want Unbounded=false", merged)
	}
	cicdEmitMixed := cicdCompletionEmitIDs(cicdIntents, cicdResults)
	if !reflect.DeepEqual(cicdEmitMixed, []string{"emit"}) {
		t.Fatalf("cicdCompletionEmitIDs(mixed) = %v, want [emit]", cicdEmitMixed)
	}
	cicdMergedMixed := mergeEmittingChangedKeys(cicdEmitMixed, cicdResults)
	if cicdMergedMixed.Unbounded || !reflect.DeepEqual(cicdMergedMixed.Digests, []string{"sha256:b"}) {
		t.Fatalf("mergeEmittingChangedKeys(cicd mixed) = %+v, want bounded [sha256:b]", cicdMergedMixed)
	}
}
