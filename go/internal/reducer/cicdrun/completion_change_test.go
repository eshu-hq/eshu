// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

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

	// Empty rows fails open to unbounded.
	changed, keys := completionChangedWithKeys(nil, nil)
	if !changed || keys == nil || !keys.Unbounded {
		t.Fatalf("empty rows = changed=%v keys=%+v, want changed=true unbounded", changed, keys)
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
