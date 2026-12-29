// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"reflect"
	"slices"
	"testing"

	cicdcontract "github.com/eshu-hq/eshu/go/internal/contract/cicd"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ShouldEmitCompletion adapts reducercontract.Result to the Layer 0 ci_cd
// completion gate for package tests.
func ShouldEmitCompletion(result reducercontract.Result) bool {
	return cicdcontract.ShouldEmitCompletion(
		result.Status == reducercontract.ResultStatusSuperseded,
		result.SubSignals,
	)
}

func gatePayload(environment, outcome, intentID string) map[string]any {
	return cicdRunCorrelationPayload(CICDRunCorrelationWrite{IntentID: intentID, ScopeID: "s", GenerationID: "g", Cause: intentID},
		CICDRunCorrelationDecision{
			Provider: "github_actions", RunID: "1", RunAttempt: "1", RepositoryID: "repository:r",
			ArtifactDigest: "sha256:a", ImageRef: "img:1", Environment: environment,
			Outcome: CICDRunCorrelationOutcome(outcome), EvidenceFactIDs: []string{intentID},
		})
}

// TestCompletionDigestIgnoresPerPassFields: two passes that derive the same
// consumer truth differ in intent, cause and evidence ids, and must hash alike;
// a consumer-read field must not.
func TestCompletionDigestIgnoresPerPassFields(t *testing.T) {
	t.Parallel()

	first := completionDigest(gatePayload("prod", "exact", "intent-1"))
	if first == "" || first != completionDigest(gatePayload("prod", "exact", "intent-2")) {
		t.Fatal("per-pass fields changed the consumer digest")
	}
	if first == completionDigest(gatePayload("staging", "exact", "intent-1")) {
		t.Fatal("a changed environment kept the consumer digest")
	}
	if first == completionDigest(gatePayload("prod", "rejected", "intent-1")) {
		t.Fatal("a changed outcome kept the consumer digest")
	}
}

// TestCompletionChangedVerdict pins the verdict rule: no rows, a new row, a
// revived tombstone or a different digest is changed; the same digests are not.
func TestCompletionChangedVerdict(t *testing.T) {
	t.Parallel()

	digest := completionDigest(gatePayload("prod", "exact", "i"))
	cases := []struct {
		name   string
		rows   map[string]string
		stored map[string]storedCompletionRow
		want   bool
	}{
		{"no rows has no baseline", nil, nil, true},
		{"new row", map[string]string{"f": digest}, nil, true},
		{"revived tombstone", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {tombstone: true, digest: digest}}, true},
		{"different digest", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {digest: "other"}}, true},
		{"identical rewrite", map[string]string{"f": digest}, map[string]storedCompletionRow{"f": {digest: digest}}, false},
	}
	for _, tc := range cases {
		if got := completionChanged(tc.rows, tc.stored); got != tc.want {
			t.Fatalf("%s: changed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestShouldEmitCompletion: a missing verdict emits, 0 suppresses, 1 emits.
func TestShouldEmitCompletion(t *testing.T) {
	t.Parallel()

	if !ShouldEmitCompletion(reducercontract.Result{}) {
		t.Fatal("a result without the verdict must emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{SubSignals: map[string]float64{CompletionChangedSignal: 0}}) {
		t.Fatal("an unchanged verdict must not emit")
	}
	if !ShouldEmitCompletion(reducercontract.Result{SubSignals: map[string]float64{CompletionChangedSignal: 1}}) {
		t.Fatal("a changed verdict must emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{Status: reducercontract.ResultStatusSuperseded}) {
		t.Fatal("a superseded result must not emit")
	}
	if ShouldEmitCompletion(reducercontract.Result{
		Status:     reducercontract.ResultStatusSuperseded,
		SubSignals: map[string]float64{CompletionChangedSignal: 1},
	}) {
		t.Fatal("a superseded result must not emit even with a positive sub-signal")
	}
}

func TestCompletionChangedWithKeysSymmetricDiffAndFailOpen(t *testing.T) {
	t.Parallel()

	// True no-op empty pass (empty newRows and empty stored) must not emit an
	// unbounded completion wake (#12876).
	changed, keys := completionChangedWithKeys(nil, nil)
	if changed || keys != nil {
		t.Fatalf("empty new + empty stored = changed=%v keys=%+v, want changed=false keys=nil", changed, keys)
	}

	// Empty newRows with only tombstoned stored rows is also a no-op.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"dead": {tombstone: true, artifactDigest: "sha256:dead", imageRef: "img:dead", repositoryID: "org/dead"},
	})
	if changed || keys != nil {
		t.Fatalf("empty new + tombstoned stored = changed=%v keys=%+v, want changed=false keys=nil", changed, keys)
	}

	// Deletion pass (non-empty live stored, empty newRows) emits exact deleted keys.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"del": {digest: "d1", artifactDigest: "SHA256:Del", imageRef: "Img:Del", repositoryID: "repository:Org/Del"},
	})
	if !changed || keys == nil || keys.Unbounded {
		t.Fatalf("deleted rows = changed=%v keys=%+v, want bounded changed=true", changed, keys)
	}
	if !reflect.DeepEqual(keys.Digests, []string{"sha256:del"}) ||
		!reflect.DeepEqual(keys.ImageRefs, []string{"img:del"}) ||
		!reflect.DeepEqual(keys.RepositoryIDs, []string{"org/del"}) {
		t.Fatalf("deleted keys mismatch: %+v", keys)
	}

	// Single-dimension deleted rows still emit exact bounded keys rather than
	// failing open to unbounded.
	for _, tc := range []struct {
		name      string
		row       storedCompletionRow
		wantDig   []string
		wantRef   []string
		wantRepos []string
	}{
		{
			name:    "digest only",
			row:     storedCompletionRow{digest: "d1", artifactDigest: "SHA256:Only"},
			wantDig: []string{"sha256:only"},
		},
		{
			name:    "image ref only",
			row:     storedCompletionRow{digest: "d1", imageRef: "Img:Only"},
			wantRef: []string{"img:only"},
		},
		{
			name:      "repository only",
			row:       storedCompletionRow{digest: "d1", repositoryID: "repository:Org/Only"},
			wantRepos: []string{"org/only"},
		},
	} {
		changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{"del": tc.row})
		if !changed || keys == nil || keys.Unbounded {
			t.Fatalf("%s: deleted row = changed=%v keys=%+v, want bounded changed=true", tc.name, changed, keys)
		}
		if !slices.Equal(keys.Digests, tc.wantDig) ||
			!slices.Equal(keys.ImageRefs, tc.wantRef) ||
			!slices.Equal(keys.RepositoryIDs, tc.wantRepos) {
			t.Fatalf("%s: deleted keys = %+v, want digests=%v refs=%v repos=%v", tc.name, keys, tc.wantDig, tc.wantRef, tc.wantRepos)
		}
	}

	// Deletion pass whose live stored row carries no targetable keys fails open to unbounded.
	changed, keys = completionChangedWithKeys(nil, map[string]storedCompletionRow{
		"empty-keys": {digest: "d1"},
	})
	if !changed || keys == nil || !keys.Unbounded {
		t.Fatalf("deleted row with empty keys = changed=%v keys=%+v, want changed=true unbounded", changed, keys)
	}

	// Deletion pass overflowing MaxCrossScopeTargetingKeys fails open to unbounded.
	overStored := make(map[string]storedCompletionRow, reducercontract.MaxCrossScopeTargetingKeys+1)
	for i := 0; i <= reducercontract.MaxCrossScopeTargetingKeys; i++ {
		id := string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)%10)) + "-" + string(rune('0'+(i/260)%10))
		overStored[id] = storedCompletionRow{digest: "d", artifactDigest: "sha256:" + id}
	}
	changed, keys = completionChangedWithKeys(nil, overStored)
	if !changed || keys == nil || !keys.Unbounded {
		t.Fatalf("over-cap deleted rows = changed=%v keys=%+v, want changed=true unbounded", changed, keys)
	}

	// Modified row emits union of old and new keys; unchanged row emits nothing.
	unchangedDigest := completionDigest(gatePayload("prod", "exact", "i1"))
	oldDigest := completionDigest(gatePayload("staging", "derived", "i1"))
	newDigest := completionDigest(gatePayload("prod", "exact", "i2"))
	newRows := map[string]newCompletionRow{
		"same": {digest: unchangedDigest, artifactDigest: "sha256:same", imageRef: "img:same", repositoryID: "repository:same"},
		"mod":  {digest: newDigest, artifactDigest: "SHA256:New", imageRef: "Img:New", repositoryID: "repository:Org/New"},
	}
	stored := map[string]storedCompletionRow{
		"same": {digest: unchangedDigest, artifactDigest: "sha256:same", imageRef: "img:same", repositoryID: "repository:same"},
		"mod":  {digest: oldDigest, artifactDigest: "sha256:old", imageRef: "img:old", repositoryID: "org/old"},
	}
	changed, keys = completionChangedWithKeys(newRows, stored)
	if !changed || keys == nil || keys.Unbounded {
		t.Fatalf("modified rows = changed=%v keys=%+v, want bounded changed=true", changed, keys)
	}
	if !reflect.DeepEqual(keys.Digests, []string{"sha256:new", "sha256:old"}) {
		t.Fatalf("Digests = %v", keys.Digests)
	}
	if !reflect.DeepEqual(keys.ImageRefs, []string{"img:new", "img:old"}) {
		t.Fatalf("ImageRefs = %v", keys.ImageRefs)
	}
	if !reflect.DeepEqual(keys.RepositoryIDs, []string{"org/new", "org/old"}) {
		t.Fatalf("RepositoryIDs = %v", keys.RepositoryIDs)
	}

	// Unchanged write returns changed=false, keys=nil.
	changed, keys = completionChangedWithKeys(
		map[string]newCompletionRow{"same": newRows["same"]},
		map[string]storedCompletionRow{"same": stored["same"]},
	)
	if changed || keys != nil {
		t.Fatalf("unchanged = changed=%v keys=%+v, want false nil", changed, keys)
	}
}

// TestWriteWithVerdictEmptyPassGenerationBoundaries verifies unit scenarios (e)
// and (f) from #12876: an empty pass after an already-empty generation returns
// (false, nil) even while gen-1 rows remain retained, and retrying the same
// empty pass yields the identical verdict and keys.
func TestWriteWithVerdictEmptyPassGenerationBoundaries(t *testing.T) {
	t.Parallel()

	priorGen := gateWrite("prod")
	priorGen.GenerationID = "gen-1"
	emptyGen2 := CICDRunCorrelationWrite{
		IntentID: "intent-g2", ScopeID: "scope-1", GenerationID: "gen-2",
		SourceSystem: "ci_cd_run", ClaimedAt: gateClaimedAt,
	}
	emptyGen3 := emptyGen2
	emptyGen3.IntentID, emptyGen3.GenerationID = "intent-g3", "gen-3"

	// (e) gen-3 empty after gen-2 empty, with gen-1 rows still retained -> (false, nil).
	dbGen3 := &verdictDB{
		stored:   storedAs(t, priorGen),
		priorGen: map[string]string{"gen-2": "gen-1", "gen-3": "gen-2"},
	}
	marker := &owedMarker{}
	res, err := writeVerdict(t, dbGen3, marker, emptyGen3)
	if err != nil || res.CompletionChanged == nil || *res.CompletionChanged || res.ChangedKeys != nil || marker.recorded != 0 {
		t.Fatalf("empty->empty gen-3 = changed=%v keys=%+v marker=%d err=%v, want false/nil/0/nil",
			res.CompletionChanged, res.ChangedKeys, marker.recorded, err)
	}

	// (f) Retrying gen-2 produces the identical deletion verdict and target keys.
	firstRes, err := writeVerdict(t, &verdictDB{stored: storedAs(t, priorGen), priorGen: map[string]string{"gen-2": "gen-1"}}, nil, emptyGen2)
	if err != nil || firstRes.CompletionChanged == nil || !*firstRes.CompletionChanged {
		t.Fatalf("first empty gen-2 = changed=%v err=%v, want changed=true", firstRes.CompletionChanged, err)
	}
	retryRes, err := writeVerdict(t, &verdictDB{stored: storedAs(t, priorGen), priorGen: map[string]string{"gen-2": "gen-1"}}, nil, emptyGen2)
	if err != nil || retryRes.CompletionChanged == nil || !*retryRes.CompletionChanged || !reflect.DeepEqual(retryRes.ChangedKeys, firstRes.ChangedKeys) {
		t.Fatalf("retry empty gen-2 = changed=%v keys=%+v err=%v, want match %+v", retryRes.CompletionChanged, retryRes.ChangedKeys, err, firstRes.ChangedKeys)
	}
}
