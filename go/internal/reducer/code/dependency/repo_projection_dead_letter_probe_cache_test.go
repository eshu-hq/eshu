// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestRepoDependencyDeadLetterHealthyUnitProbesOncePerCycle(t *testing.T) {
	t.Parallel()

	for _, relType := range []string{"DEPENDS_ON", "RUNS_ON"} {
		t.Run(relType, func(t *testing.T) {
			t.Parallel()

			now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
			const repoA = "repository:r_repo_a"
			rowA := repoDependencyIntentRow("intent-a", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now, deadLetterRowPayload(repoA, relType))
			store := &deadLetterTestIntentStore{
				fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
					pendingByDomain:         []sharedintent.Row{rowA},
					pendingByAcceptanceUnit: map[string][]sharedintent.Row{repoA: {rowA}},
					leaseGranted:            true,
				},
			}
			writer := &recordingCodeCallProjectionEdgeWriter{}
			replayer := &deadLetterAwareWorkloadReplayer{}
			freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true}}
			runner := RepoDependencyProjectionRunner{
				IntentReader:                    store,
				LeaseManager:                    store,
				AcceptanceUnitGate:              store,
				EdgeWriter:                      writer,
				WorkloadMaterializationReplayer: replayer,
				WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
				GenerationFreshness:             freshness.check,
				AcceptedGen:                     acceptByRunSuffix,
				Config:                          RepoDependencyProjectionRunnerConfig{PollInterval: 10 * time.Millisecond},
			}

			res, err := runner.processOnce(context.Background(), now)
			if err != nil {
				t.Fatalf("processOnce() error = %v", err)
			}
			if got, want := res.ProcessedIntents, 1; got != want {
				t.Fatalf("ProcessedIntents = %d, want %d", got, want)
			}
			if got := replayer.probeCountFor("gen-a"); got != 1 {
				t.Fatalf("dead-letter probe count for healthy gen-a = %d, want 1 (selection + pre-write must share per-cycle cache)", got)
			}
			if got := freshness.lookups["gen-a"]; got != 1 {
				t.Fatalf("generation freshness lookup count for healthy gen-a = %d, want 1 (selection + pre-write must share per-cycle cache)", got)
			}

			// A later cycle for the same key gets a fresh per-cycle cache.
			rowA2 := repoDependencyIntentRow("intent-a2", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now.Add(time.Second), deadLetterRowPayload(repoA, relType))
			store.pendingByDomain = []sharedintent.Row{rowA2}
			store.pendingByAcceptanceUnit = map[string][]sharedintent.Row{repoA: {rowA2}}
			if _, err := runner.processOnce(context.Background(), now.Add(time.Second)); err != nil {
				t.Fatalf("cycle 2 processOnce() error = %v", err)
			}
			if got := replayer.probeCountFor("gen-a"); got != 2 {
				t.Fatalf("after cycle 2 dead-letter probe count = %d, want 2 (cache must not leak across cycles)", got)
			}
			if got := freshness.lookups["gen-a"]; got != 2 {
				t.Fatalf("after cycle 2 freshness lookup count = %d, want 2 (cache must not leak across cycles)", got)
			}
		})
	}
}

func TestRepoDependencyDeadLetterPreWriteProbesUnseenActiveRow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	const (
		repoA = "repository:r_repo_a"
		repoB = "repository:r_repo_b"
	)
	rowAHealthy := repoDependencyIntentRow("intent-a-ok", "scope-a-ok", repoA, repoA, "run-gen-a-ok", "gen-a-ok", now, deadLetterRowPayload(repoA, "DEPENDS_ON"))
	rowADead := repoDependencyIntentRow("intent-a-dead", "scope-a-dead", repoA, repoA, "run-gen-a-dead", "gen-a-dead", now.Add(time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
	rowB := repoDependencyIntentRow("intent-b", "scope-b", repoB, repoB, "run-gen-b", "gen-b", now.Add(2*time.Second), deadLetterRowPayload(repoB, "DEPENDS_ON"))

	// Selection window sees only rowAHealthy for repoA (e.g. BatchLimit truncation
	// or concurrent arrival before loadAllAcceptanceUnitIntents); the full unit
	// load reveals unseen rowADead.
	store := &deadLetterTestIntentStore{
		fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
			pendingByDomain: []sharedintent.Row{rowAHealthy, rowB},
			pendingByAcceptanceUnit: map[string][]sharedintent.Row{
				repoA: {rowAHealthy, rowADead},
				repoB: {rowB},
			},
			leaseGranted: true,
		},
	}
	writer := &recordingCodeCallProjectionEdgeWriter{}
	replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a-dead": true}}
	freshness := &freshnessByGeneration{current: map[string]bool{
		"gen-a-ok": true, "gen-a-dead": true, "gen-b": true,
	}}
	instruments, metricReader := newReplaySkipInstruments(t)
	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: replayer,
		WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
		GenerationFreshness:             freshness.check,
		AcceptedGen:                     acceptByRunSuffix,
		Instruments:                     instruments,
		Config: RepoDependencyProjectionRunnerConfig{
			PollInterval:       10 * time.Millisecond,
			DeadLetterCooldown: time.Minute,
		},
	}

	res1, err := runner.processOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("cycle 1 processOnce() error = %v", err)
	}
	if res1.ProcessedIntents != 0 {
		t.Fatalf("cycle 1 ProcessedIntents = %d, want 0", res1.ProcessedIntents)
	}
	if got := len(writer.writeCalls); got != 0 {
		t.Fatalf("write calls = %d, want 0 (unseen dead-lettered row must defer pre-write)", got)
	}
	if got := len(replayer.calls); got != 0 {
		t.Fatalf("replay calls = %d, want 0", got)
	}
	if got := store.releaseCount(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
	if got := replayer.probeCountFor("gen-a-ok"); got != 1 {
		t.Fatalf("gen-a-ok probe count = %d, want 1 (selection answer reused pre-write)", got)
	}
	if got := freshness.lookups["gen-a-ok"]; got != 1 {
		t.Fatalf("gen-a-ok freshness count = %d, want 1 (selection answer reused pre-write)", got)
	}
	if got := replayer.probeCountFor("gen-a-dead"); got != 1 {
		t.Fatalf("gen-a-dead probe count = %d, want 1 (unseen active row probed pre-write)", got)
	}
	if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
		t.Fatalf("dead_lettered_item_on_active_generation = %d, want 1", got)
	}

	// Cycle 2 skips cooled-down repoA and projects healthy repoB with 1 probe.
	res2, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
	if err != nil {
		t.Fatalf("cycle 2 processOnce() error = %v", err)
	}
	if res2.ProcessedIntents != 1 {
		t.Fatalf("cycle 2 ProcessedIntents = %d, want 1", res2.ProcessedIntents)
	}
	if got := replayer.probeCountFor("gen-b"); got != 1 {
		t.Fatalf("gen-b probe count = %d, want 1", got)
	}
	if got := freshness.lookups["gen-b"]; got != 1 {
		t.Fatalf("gen-b freshness count = %d, want 1", got)
	}
}

func TestRepoDependencyDeadLetterSelectionWidenReusesCycleProbeCache(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	const (
		repoA        = "repository:r_repo_a"
		repoB        = "repository:r_repo_b"
		repoC        = "repository:r_repo_c"
		sharedTarget = "repository:r_shared_target"
	)
	provisionsPayload := func(sourceRepo string) map[string]any {
		return map[string]any{
			"repo_id":           sourceRepo,
			"target_repo_id":    sharedTarget,
			"relationship_type": "PROVISIONS_DEPENDENCY_FOR",
			"evidence_source":   crossrepo.CrossRepoEvidenceSource,
		}
	}
	// Round 1 (limit=2) sees repoA (2 rows targeting sharedTarget, dead-lettered).
	// Round 2 (limit=4) widens to see repoB (same sharedTarget in same scope/gen)
	// and healthy repoC. The shared key must be probed only once across both widen
	// rounds, and healthy repoC must be probed once across selection + pre-write.
	rowA1 := repoDependencyIntentRow("intent-a1", "scope-shared", repoA, repoA, "run-gen-shared", "gen-shared", now, provisionsPayload(repoA))
	rowA2 := repoDependencyIntentRow("intent-a2", "scope-shared", repoA, repoA, "run-gen-shared", "gen-shared", now.Add(time.Second), provisionsPayload(repoA))
	rowB := repoDependencyIntentRow("intent-b", "scope-shared", repoB, repoB, "run-gen-shared", "gen-shared", now.Add(2*time.Second), provisionsPayload(repoB))
	rowC := repoDependencyIntentRow("intent-c", "scope-c", repoC, repoC, "run-gen-c", "gen-c", now.Add(3*time.Second), deadLetterRowPayload(repoC, "DEPENDS_ON"))

	store := &deadLetterTestIntentStore{
		fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
			pendingByDomain: []sharedintent.Row{rowA1, rowA2, rowB, rowC},
			pendingByAcceptanceUnit: map[string][]sharedintent.Row{
				repoA: {rowA1, rowA2},
				repoB: {rowB},
				repoC: {rowC},
			},
			leaseGranted: true,
		},
	}
	replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-shared": true}}
	freshness := &freshnessByGeneration{current: map[string]bool{"gen-shared": true, "gen-c": true}}
	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      &recordingCodeCallProjectionEdgeWriter{},
		WorkloadMaterializationReplayer: replayer,
		WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
		GenerationFreshness:             freshness.check,
		AcceptedGen:                     acceptByRunSuffix,
		Config: RepoDependencyProjectionRunnerConfig{
			BatchLimit:   2,
			PollInterval: 10 * time.Millisecond,
		},
	}

	res, err := runner.processOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("processOnce() error = %v", err)
	}
	if got, want := res.ProcessedIntents, 1; got != want {
		t.Fatalf("ProcessedIntents = %d, want %d", got, want)
	}
	if got := store.domainLimitRequests; len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("domainLimitRequests = %v, want [2 4]", got)
	}
	if got := len(store.marked); got != 1 || store.marked[0] != "intent-c" {
		t.Fatalf("marked = %v, want [intent-c]", store.marked)
	}
	if got := replayer.probeCountFor("gen-shared"); got != 1 {
		t.Fatalf("gen-shared dead-letter probe count across widen rounds = %d, want 1", got)
	}
	if got := replayer.probeCountFor("gen-c"); got != 1 {
		t.Fatalf("gen-c dead-letter probe count = %d, want 1", got)
	}
	if got := freshness.lookups["gen-c"]; got != 1 {
		t.Fatalf("gen-c freshness lookup count = %d, want 1", got)
	}
}

func TestRepoDependencyDeadLetterMidCycleTransitionCaughtPostWrite(t *testing.T) {
	t.Parallel()

	store, writer, now := deadLetterTwoRepoFixture("DEPENDS_ON")
	// Selection probe sees gen-a healthy (cached for the cycle), then gen-a
	// enters dead_letter before post-write fenced replay runs.
	replayer := &deadLetterAwareWorkloadReplayer{
		outcomes: map[string]WorkloadMaterializationReplayOutcome{
			"gen-a": WorkloadMaterializationReplayDeadLettered,
			"gen-b": WorkloadMaterializationReplayScheduled,
		},
	}
	freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
	instruments, metricReader := newReplaySkipInstruments(t)
	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: replayer,
		WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
		GenerationFreshness:             freshness.check,
		AcceptedGen:                     acceptByRunSuffix,
		Instruments:                     instruments,
		Config:                          RepoDependencyProjectionRunnerConfig{PollInterval: 10 * time.Millisecond},
	}

	res1, err := runner.processOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("cycle 1 processOnce() error = %v, want nil (post-write deferral, no quarantine)", err)
	}
	if res1.ProcessedIntents != 0 {
		t.Fatalf("cycle 1 ProcessedIntents = %d, want 0", res1.ProcessedIntents)
	}
	if got := store.releaseCount(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
	if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
		t.Fatalf("dead_lettered_item_on_active_generation = %d, want 1", got)
	}

	res2, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
	if err != nil {
		t.Fatalf("cycle 2 processOnce() error = %v", err)
	}
	if res2.ProcessedIntents != 1 {
		t.Fatalf("cycle 2 ProcessedIntents = %d, want 1", res2.ProcessedIntents)
	}
	if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
		t.Fatalf("marked = %v, want [intent-b]", store.marked)
	}
}
