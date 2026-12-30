// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package commitfacts

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// commitFreshnessFact builds one scorecard fact for the handler-half
// freshness tests below. It mirrors the in-tree testSDKFact shape (kind,
// stable key, source ref, payload) so the handler derives the same
// fingerprint the Source path derives; only the construction lives here
// because the shared helper belongs to the in-tree Source test suite.
func commitFreshnessFact(item workflow.WorkItem, stableKey string, payload map[string]any) sdkcollector.Fact {
	return sdkcollector.Fact{
		Kind:             "dev.eshu.examples.scorecard.check",
		SchemaVersion:    "1.0.0",
		StableKey:        stableKey,
		SourceConfidence: sdkcollector.SourceConfidenceObserved,
		ObservedAt:       commitTestObservedAt(),
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: item.SourceSystem,
			ScopeID:      item.ScopeID,
			GenerationID: item.GenerationID,
			FactKey:      stableKey,
			URI:          "git://repo-eshu",
			RecordID:     "scorecard-record",
		},
		Payload: payload,
	}
}

// TestNonSnapshotFreshnessHintPreservedVerbatimOnCommitHandler proves that
// empty hints and real source-supplied ETag/cursor/revision hints pass
// through trimmed and unchanged on the CommitHandler build path. It is the
// handler half of the split of
// TestNonSnapshotFreshnessHintPreservedVerbatim: the Source half lives in
// the parent package, which owns the Source test helpers, so each path
// keeps its verbatim coverage without an import cycle between the test
// packages.
func TestNonSnapshotFreshnessHintPreservedVerbatimOnCommitHandler(t *testing.T) {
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
			result := commitHandlerResult(item, commitFreshnessFact(item, "scorecard:repo-eshu", map[string]any{"score": 98, "state": "pass"}))
			result.Generation.FreshnessHint = tc.raw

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

// TestSnapshotFreshnessHintParityBetweenSourceAndCommitHandler proves that
// the in-tree Source.NextClaimed path and the CommitHandler HTTP commit path
// derive byte-identical freshness hints across single-fact, reordered,
// deduplicated, empty-fact, and explicit ETag inputs.
func TestSnapshotFreshnessHintParityBetweenSourceAndCommitHandler(t *testing.T) {
	t.Parallel()

	// Built once: commitHandlerPlanned derives the identical deterministic
	// item every call, so shared fact fixtures stay valid across subtests
	// while each subtest still gets a fresh bundle and committer.
	seedItem := commitTestWorkItem()
	factA := commitFreshnessFact(seedItem, "key-a", map[string]any{"score": 98, "state": "pass"})
	factB := commitFreshnessFact(seedItem, "key-b", map[string]any{"score": 77, "state": "warn"})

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

			sourceResult := commitHandlerResult(workItem, tc.sourceFacts...)
			sourceResult.Generation.FreshnessHint = tc.rawHint
			source, err := extensionhost.NewSource(extensionhost.Config{
				Manifest:            bundle.manifest,
				CollectorInstanceID: "scorecard-instance",
				ScopeKind:           scope.KindRepository,
				ConfigHandle:        "cfg-scorecard",
				Runner:              &commitReplayRunner{result: sourceResult},
				Clock:               func() time.Time { return bundle.now },
			})
			if err != nil {
				t.Fatalf("NewSource() error = %v, want nil", err)
			}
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
				t.Fatalf("freshness hint parity mismatch: Source=%q CommitHandler=%q", gotSource, gotCommit)
			}
		})
	}
}
