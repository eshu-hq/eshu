// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

func makeSnapshotFact(item workflow.WorkItem, kind, stableKey string, payload map[string]any) sdkcollector.Fact {
	fact := testSDKFact(item)
	fact.Kind = kind
	fact.StableKey = stableKey
	fact.SourceRef.FactKey = stableKey
	fact.Payload = payload
	return fact
}

func assertSnapshotFingerprintFormat(t *testing.T, hint string) {
	t.Helper()
	const prefix = "snapshot:v1:"
	if !strings.HasPrefix(hint, prefix) {
		t.Fatalf("FreshnessHint = %q, want prefix %q", hint, prefix)
	}
	digest := strings.TrimPrefix(hint, prefix)
	if len(digest) != 64 {
		t.Fatalf("FreshnessHint digest len = %d (%q), want 64 hex chars", len(digest), hint)
	}
	for _, r := range digest {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			t.Fatalf("FreshnessHint digest %q contains non-lowercase-hex char %q", digest, r)
		}
	}
}

// TestSnapshotFreshnessHintMatchesUnchangedAcrossConsecutiveRuns proves that
// two consecutive runs of the same component emitting identical facts with the
// generic "snapshot" sentinel (case-insensitive) produce the exact same
// deterministic "snapshot:v1:<sha256>" fingerprint despite volatile generation
// IDs, timestamps, and fencing tokens, so backfill's unchanged-generation guard
// still skips true duplicates.
func TestSnapshotFreshnessHintMatchesUnchangedAcrossConsecutiveRuns(t *testing.T) {
	t.Parallel()

	firstItem := testWorkItem()
	firstResult := completeResult(firstItem, testSDKFact(firstItem))
	firstResult.Generation.FreshnessHint = "snapshot"
	firstSource := mustNewSource(t, &recordingRunner{result: firstResult}, nil)
	firstCollected, ok, err := firstSource.NextClaimed(context.Background(), firstItem)
	if err != nil || !ok {
		t.Fatalf("first NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
	}
	assertSnapshotFingerprintFormat(t, firstCollected.Generation.FreshnessHint)

	secondItem := testWorkItem()
	secondItem.WorkItemID = "work-scorecard-2"
	secondItem.SourceRunID = "generation-2"
	secondItem.GenerationID = "generation-2"
	secondItem.CurrentClaimID = "claim-2"
	secondItem.CurrentFencingToken = 99
	secondFact := testSDKFact(secondItem)
	secondFact.ObservedAt = testObservedAt().Add(10 * time.Minute)
	secondResult := completeResult(secondItem, secondFact)
	secondResult.Generation.ObservedAt = testObservedAt().Add(10 * time.Minute)
	secondResult.Generation.FreshnessHint = "  SNAPSHOT  "
	secondSource := mustNewSource(t, &recordingRunner{result: secondResult}, nil)
	secondCollected, ok, err := secondSource.NextClaimed(context.Background(), secondItem)
	if err != nil || !ok {
		t.Fatalf("second NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
	}

	if firstCollected.Generation.FreshnessHint != secondCollected.Generation.FreshnessHint {
		t.Fatalf("consecutive identical snapshot hints differ: %q != %q",
			firstCollected.Generation.FreshnessHint, secondCollected.Generation.FreshnessHint)
	}
	candidate := backfill.UnchangedGenerationCandidate{
		GenerationID:  firstCollected.Generation.GenerationID,
		FreshnessHint: firstCollected.Generation.FreshnessHint,
		SourceCommit:  firstCollected.Generation.SourceCommitSHA,
	}
	if !candidate.Matches(secondCollected.Generation) {
		t.Fatalf("UnchangedGenerationCandidate.Matches() = false, want true for identical consecutive snapshot runs")
	}
}

// TestSnapshotFreshnessHintDiffersWhenFactSetChanges is the regression proof
// for issue #12159: when an extension emits generic "snapshot" with a changed
// fact set (e.g. 29 facts including a new analysis fact vs a stale 28-fact
// generation, a modified payload, a tombstone toggle, or a removed fact), the
// derived fingerprint MUST change so backfill commits the new generation
// instead of skipping it as "unchanged".
func TestSnapshotFreshnessHintDiffersWhenFactSetChanges(t *testing.T) {
	t.Parallel()

	manifest := testManifest()
	manifest.Spec.EmittedFacts = append(manifest.Spec.EmittedFacts, component.FactFamily{
		Kind:             "dev.eshu.examples.scorecard.analysis",
		SchemaVersions:   []string{"1.0.0"},
		SourceConfidence: []string{"observed"},
	})

	collectHint := func(t *testing.T, resultFacts []sdkcollector.Fact) scope.ScopeGeneration {
		t.Helper()
		item := testWorkItem()
		result := completeResult(item, resultFacts...)
		result.Generation.FreshnessHint = "snapshot"
		source := mustNewSourceWithManifest(t, manifest, &recordingRunner{result: result}, nil)
		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
		}
		assertSnapshotFingerprintFormat(t, collected.Generation.FreshnessHint)
		return collected.Generation
	}

	item := testWorkItem()
	baseFacts := make([]sdkcollector.Fact, 0, 28)
	for i := range 28 {
		baseFacts = append(baseFacts, makeSnapshotFact(
			item,
			"dev.eshu.examples.scorecard.check",
			fmt.Sprintf("scorecard:repo-eshu:%02d", i),
			map[string]any{"score": 90 + i, "state": "pass"},
		))
	}
	baseGen := collectHint(t, baseFacts)
	candidate := backfill.UnchangedGenerationCandidate{
		GenerationID:  baseGen.GenerationID,
		FreshnessHint: baseGen.FreshnessHint,
		SourceCommit:  baseGen.SourceCommitSHA,
	}

	t.Run("added 29th fact", func(t *testing.T) {
		t.Parallel()
		withExtra := append(append([]sdkcollector.Fact(nil), baseFacts...), makeSnapshotFact(
			item,
			"dev.eshu.examples.scorecard.analysis",
			"scanner_worker.analysis:repo-eshu",
			map[string]any{"status": "complete", "findings": 3},
		))
		nextGen := collectHint(t, withExtra)
		if nextGen.FreshnessHint == baseGen.FreshnessHint {
			t.Fatalf("29-fact hint matched 28-fact hint %q, want distinct fingerprint", nextGen.FreshnessHint)
		}
		if candidate.Matches(nextGen) {
			t.Fatalf("UnchangedGenerationCandidate.Matches() = true for 29-fact successor over 28-fact baseline, want false")
		}
	})

	t.Run("modified payload", func(t *testing.T) {
		t.Parallel()
		modified := append([]sdkcollector.Fact(nil), baseFacts...)
		modified[0] = makeSnapshotFact(
			item,
			"dev.eshu.examples.scorecard.check",
			"scorecard:repo-eshu:00",
			map[string]any{"score": 42, "state": "fail"},
		)
		nextGen := collectHint(t, modified)
		if nextGen.FreshnessHint == baseGen.FreshnessHint {
			t.Fatalf("modified-payload hint matched baseline %q, want distinct fingerprint", nextGen.FreshnessHint)
		}
	})

	t.Run("tombstone toggled", func(t *testing.T) {
		t.Parallel()
		tombstoned := append([]sdkcollector.Fact(nil), baseFacts...)
		tombstoned[0].Tombstone = true
		result := completeResult(item, tombstoned...)
		result.Generation.FreshnessHint = "snapshot"
		source := mustNewSourceWithManifest(t, manifest, &recordingRunner{result: result}, nil)
		envelopes := source.envelopesForResult(item, result)
		nextGen := source.collectedGeneration(item, result, envelopes, "").Generation
		assertSnapshotFingerprintFormat(t, nextGen.FreshnessHint)
		if nextGen.FreshnessHint == baseGen.FreshnessHint {
			t.Fatalf("tombstoned hint matched baseline %q, want distinct fingerprint", nextGen.FreshnessHint)
		}
		if candidate.Matches(nextGen) {
			t.Fatalf("UnchangedGenerationCandidate.Matches() = true for tombstoned successor, want false")
		}
	})

	t.Run("removed fact", func(t *testing.T) {
		t.Parallel()
		shrunk := append([]sdkcollector.Fact(nil), baseFacts[:27]...)
		nextGen := collectHint(t, shrunk)
		if nextGen.FreshnessHint == baseGen.FreshnessHint {
			t.Fatalf("shrunk-set hint matched baseline %q, want distinct fingerprint", nextGen.FreshnessHint)
		}
	})
}

// TestSnapshotFreshnessHintDiffersAcrossComponentIdentityOrVersion proves that
// a component handoff (different component ID) or component upgrade (different
// component version) with the same emitted facts produces a distinct snapshot
// fingerprint so the successor commits instead of skipping.
func TestSnapshotFreshnessHintDiffersAcrossComponentIdentityOrVersion(t *testing.T) {
	t.Parallel()

	collectWith := func(t *testing.T, componentID, componentVersion string) string {
		t.Helper()
		manifest := testManifest()
		manifest.Metadata.ID = componentID
		manifest.Metadata.Version = componentVersion
		item := testWorkItem()
		result := completeResult(item, testSDKFact(item))
		result.Claim.ComponentID = componentID
		result.Generation.FreshnessHint = "snapshot"
		source := mustNewSourceWithManifest(t, manifest, &recordingRunner{result: result}, nil)
		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
		}
		assertSnapshotFingerprintFormat(t, collected.Generation.FreshnessHint)
		return collected.Generation.FreshnessHint
	}

	baseHint := collectWith(t, "dev.eshu.examples.scorecard", "0.1.0")
	otherComponentHint := collectWith(t, "dev.eshu.examples.scorecard-v2", "0.1.0")
	otherVersionHint := collectWith(t, "dev.eshu.examples.scorecard", "0.2.0")

	if baseHint == otherComponentHint {
		t.Fatalf("different component IDs produced identical hint %q", baseHint)
	}
	if baseHint == otherVersionHint {
		t.Fatalf("different component versions produced identical hint %q", baseHint)
	}
}

// TestSnapshotFreshnessHintIsOrderInsensitiveAndDeduplicates proves that the
// snapshot fingerprint is insensitive to input fact ordering, duplicate
// (kind, stable_key) facts, JSON number representations, and empty vs nil
// payload maps.
func TestSnapshotFreshnessHintIsOrderInsensitiveAndDeduplicates(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	factA := makeSnapshotFact(item, "dev.eshu.examples.scorecard.check", "key-a", map[string]any{"score": 98, "state": "pass"})
	factB := makeSnapshotFact(item, "dev.eshu.examples.scorecard.check", "key-b", map[string]any{"score": 77, "state": "warn"})
	factC := makeSnapshotFact(item, "dev.eshu.examples.scorecard.check", "key-c", map[string]any{"nested": map[string]any{"b": 2, "a": 1}})

	collect := func(t *testing.T, resultFacts ...sdkcollector.Fact) string {
		t.Helper()
		result := completeResult(item, resultFacts...)
		result.Generation.FreshnessHint = "snapshot"
		source := mustNewSource(t, &recordingRunner{result: result}, nil)
		collected, ok, err := source.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
		}
		assertSnapshotFingerprintFormat(t, collected.Generation.FreshnessHint)
		return collected.Generation.FreshnessHint
	}

	ordered := collect(t, factA, factB, factC)
	reordered := collect(t, factC, factA, factB)
	withDuplicate := collect(t, factB, factA, factC, factA)

	factANumber := factA
	factANumber.Payload = map[string]any{"score": json.Number("98"), "state": "pass"}
	factBFloat := factB
	factBFloat.Payload = map[string]any{"score": float64(77), "state": "warn"}
	factCReorderedKeys := factC
	factCReorderedKeys.Payload = map[string]any{"nested": map[string]any{"a": 1, "b": 2}}
	normalized := collect(t, factANumber, factBFloat, factCReorderedKeys)

	if ordered != reordered {
		t.Fatalf("reordered facts changed hint: %q != %q", ordered, reordered)
	}
	if ordered != withDuplicate {
		t.Fatalf("duplicate fact changed hint: %q != %q", ordered, withDuplicate)
	}
	if ordered != normalized {
		t.Fatalf("JSON-equivalent payload representation changed hint: %q != %q", ordered, normalized)
	}

	nilPayloadHint := effectiveExtensionFreshnessHint("snapshot", "dev.eshu.examples.scorecard", "0.1.0", []facts.Envelope{{
		FactKind:      "dev.eshu.examples.scorecard.check",
		StableFactKey: "key-empty",
		IsTombstone:   true,
		Payload:       nil,
	}})
	emptyPayloadHint := effectiveExtensionFreshnessHint("snapshot", "dev.eshu.examples.scorecard", "0.1.0", []facts.Envelope{{
		FactKind:      "dev.eshu.examples.scorecard.check",
		StableFactKey: "key-empty",
		IsTombstone:   true,
		Payload:       map[string]any{},
	}})
	assertSnapshotFingerprintFormat(t, nilPayloadHint)
	if nilPayloadHint != emptyPayloadHint {
		t.Fatalf("nil vs empty payload changed hint: %q != %q", nilPayloadHint, emptyPayloadHint)
	}
}

// TestNonSnapshotFreshnessHintPreservedVerbatim proves that empty hints and
// real source-supplied ETag/cursor/revision hints pass through trimmed and
// unchanged on both Source and CommitHandler.
func TestNonSnapshotFreshnessHintPreservedVerbatim(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "empty", raw: "", want: ""},
		{name: "whitespace", raw: "   ", want: ""},
		{name: "etag", raw: "etag:v1:abc123", want: "etag:v1:abc123"},
		{name: "trimmed cursor", raw: "  cursor:2026-12-05T00:00:00Z  ", want: "cursor:2026-12-05T00:00:00Z"},
		{name: "non-literal snapshot prefix", raw: "snapshot-custom-rev-4", want: "snapshot-custom-rev-4"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			bundle := mustNewCommitHandlerTestBundle(t)
			item, _ := commitHandlerPlanned(bundle.now)
			result := commitHandlerResult(item, testSDKFact(item))
			result.Generation.FreshnessHint = tc.raw

			sourceResult := completeResult(item, testSDKFact(item))
			sourceResult.Generation.FreshnessHint = tc.raw
			source := mustNewSourceWithManifest(t, bundle.manifest, &recordingRunner{result: sourceResult}, nil)
			collected, ok, err := source.NextClaimed(context.Background(), item)
			if err != nil || !ok {
				t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
			}
			if got := collected.Generation.FreshnessHint; got != tc.want {
				t.Fatalf("Source FreshnessHint = %q, want %q", got, tc.want)
			}

			_, builtGen, err := bundle.handler.buildTarget(result)
			if err != nil {
				t.Fatalf("buildTarget() error = %v, want nil", err)
			}
			if got := builtGen.FreshnessHint; got != tc.want {
				t.Fatalf("CommitHandler FreshnessHint = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSnapshotFreshnessHintParityBetweenSourceAndCommitHandler proves that the
// in-tree Source path and the core CommitHandler HTTP commit path derive
// byte-identical freshness hints across single-fact, reordered, deduplicated,
// empty-fact, and ETag inputs.
func TestSnapshotFreshnessHintParityBetweenSourceAndCommitHandler(t *testing.T) {
	t.Parallel()

	item := testWorkItem()
	factA := makeSnapshotFact(item, "dev.eshu.examples.scorecard.check", "key-a", map[string]any{"score": 98, "state": "pass"})
	factB := makeSnapshotFact(item, "dev.eshu.examples.scorecard.check", "key-b", map[string]any{"score": 77, "state": "warn"})

	cases := []struct {
		name        string
		rawHint     string
		sourceFacts []sdkcollector.Fact
		commitFacts []sdkcollector.Fact
		wantPrefix  string
	}{
		{
			name:        "single fact snapshot",
			rawHint:     "snapshot",
			sourceFacts: []sdkcollector.Fact{factA},
			commitFacts: []sdkcollector.Fact{factA},
			wantPrefix:  "snapshot:v1:",
		},
		{
			name:        "reordered and deduplicated snapshot",
			rawHint:     "SNAPSHOT",
			sourceFacts: []sdkcollector.Fact{factA, factB, factA},
			commitFacts: []sdkcollector.Fact{factB, factA, factA},
			wantPrefix:  "snapshot:v1:",
		},
		{
			name:        "empty facts snapshot",
			rawHint:     "snapshot",
			sourceFacts: nil,
			commitFacts: nil,
			wantPrefix:  "snapshot:v1:",
		},
		{
			name:        "explicit etag",
			rawHint:     "etag:parity-1",
			sourceFacts: []sdkcollector.Fact{factA},
			commitFacts: []sdkcollector.Fact{factA},
			wantPrefix:  "etag:parity-1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			bundle := mustNewCommitHandlerTestBundle(t)
			workItem, mutation := commitHandlerPlanned(bundle.now)
			workItem.FairnessKey = ""

			sourceResult := completeResult(workItem, tc.sourceFacts...)
			sourceResult.Generation.FreshnessHint = tc.rawHint
			source := mustNewSourceWithManifest(t, bundle.manifest, &recordingRunner{result: sourceResult}, nil)
			collected, ok, err := source.NextClaimed(context.Background(), workItem)
			if err != nil || !ok {
				t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
			}

			commitResult := commitHandlerResult(workItem, tc.commitFacts...)
			commitResult.Generation.FreshnessHint = tc.rawHint
			recorder := commitHandlerPost(t, bundle.handler, commitHandlerBody(t, mutation, commitResult))
			if recorder.Code != http.StatusOK {
				t.Fatalf("CommitHandler status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
			}
			if len(bundle.committer.generations) != 1 {
				t.Fatalf("committed generations = %d, want 1", len(bundle.committer.generations))
			}

			gotSource := collected.Generation.FreshnessHint
			gotCommit := bundle.committer.generations[0].FreshnessHint
			if !strings.HasPrefix(gotSource, tc.wantPrefix) {
				t.Fatalf("Source FreshnessHint = %q, want prefix %q", gotSource, tc.wantPrefix)
			}
			if gotSource != gotCommit {
				t.Fatalf("Source FreshnessHint %q != CommitHandler FreshnessHint %q", gotSource, gotCommit)
			}
		})
	}
}

func BenchmarkEffectiveExtensionFreshnessHint(b *testing.B) {
	makeEnvelopes := func(n, payloadBytes int) []facts.Envelope {
		pad := strings.Repeat("a", payloadBytes)
		out := make([]facts.Envelope, n)
		for i := range n {
			out[i] = facts.Envelope{
				FactKind:      "dev.eshu.examples.scorecard.check",
				StableFactKey: fmt.Sprintf("key-%04d", n-i),
				Payload: map[string]any{
					"index": i,
					"data":  pad,
				},
			}
		}
		return out
	}
	cases := []struct {
		name      string
		rawHint   string
		envelopes []facts.Envelope
	}{
		{name: "passthrough_etag_29_facts", rawHint: "etag:v1", envelopes: makeEnvelopes(29, 512)},
		{name: "snapshot_29_facts", rawHint: "snapshot", envelopes: makeEnvelopes(29, 512)},
		{name: "snapshot_near_4MiB_bound", rawHint: "snapshot", envelopes: makeEnvelopes(512, 7500)},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			var hint string
			for range b.N {
				hint = effectiveExtensionFreshnessHint(tc.rawHint, "dev.eshu.examples.scanner", "1.0.0", tc.envelopes)
			}
			if hint == "" {
				b.Fatal("empty freshness hint")
			}
		})
	}
}
