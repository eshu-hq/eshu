// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestRepoDependencyDeadLetterRecoveryByReplayAndNewerGeneration(t *testing.T) {
	t.Parallel()

	t.Run("replaying dead letter back to pending converges repo A", func(t *testing.T) {
		t.Parallel()

		store, writer, now := deadLetterTwoRepoFixture("DEPENDS_ON")
		replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
		freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
		runner := RepoDependencyProjectionRunner{
			IntentReader:                    store,
			LeaseManager:                    store,
			AcceptanceUnitGate:              store,
			EdgeWriter:                      writer,
			WorkloadMaterializationReplayer: replayer,
			WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
			GenerationFreshness:             freshness.check,
			AcceptedGen:                     acceptByRunSuffix,
			Config: RepoDependencyProjectionRunnerConfig{
				PollInterval:       10 * time.Millisecond,
				DeadLetterCooldown: 50 * time.Millisecond,
			},
		}

		if _, err := runner.processOnce(context.Background(), now); err != nil {
			t.Fatalf("cycle 1 error = %v", err)
		}
		if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
			t.Fatalf("after cycle 1 marked = %v, want [intent-b]", store.marked)
		}

		// Operator replays repo A's dead-lettered item back to pending.
		replayer.mu.Lock()
		replayer.deadLettered["gen-a"] = false
		replayer.mu.Unlock()

		// Once cooldown expires, repo A converges without manual lease intervention.
		res, err := runner.processOnce(context.Background(), now.Add(60*time.Millisecond))
		if err != nil {
			t.Fatalf("recovery cycle error = %v", err)
		}
		if got, want := res.ProcessedIntents, 1; got != want {
			t.Fatalf("recovery ProcessedIntents = %d, want %d", got, want)
		}
		if got := len(store.marked); got != 2 || store.marked[1] != "intent-a" {
			t.Fatalf("marked after recovery = %v, want [intent-b intent-a]", store.marked)
		}
	})

	t.Run("activating a newer generation clears blocked state immediately", func(t *testing.T) {
		t.Parallel()

		store, writer, now := deadLetterTwoRepoFixture("DEPENDS_ON")
		replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
		freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-a2": true, "gen-b": true}}
		acceptedGenA := "gen-a"
		runner := RepoDependencyProjectionRunner{
			IntentReader:                    store,
			LeaseManager:                    store,
			AcceptanceUnitGate:              store,
			EdgeWriter:                      writer,
			WorkloadMaterializationReplayer: replayer,
			WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
			GenerationFreshness:             freshness.check,
			AcceptedGen: func(key sharedintent.AcceptanceKey) (string, bool) {
				if key.AcceptanceUnitID == "repository:r_repo_a" {
					return acceptedGenA, true
				}
				return acceptByRunSuffix(key)
			},
			Config: RepoDependencyProjectionRunnerConfig{
				PollInterval:       10 * time.Millisecond,
				DeadLetterCooldown: time.Minute,
			},
		}

		if _, err := runner.processOnce(context.Background(), now); err != nil {
			t.Fatalf("cycle 1 error = %v", err)
		}

		// Activate gen-a2 for repo A before cooldown expires.
		const repoA = "repository:r_repo_a"
		acceptedGenA = "gen-a2"
		rowA2 := repoDependencyIntentRow("intent-a2", "scope-a", repoA, repoA, "run-gen-a", "gen-a2", now.Add(2*time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		store.mu.Lock()
		store.pendingByDomain = append(store.pendingByDomain, rowA2)
		store.pendingByAcceptanceUnit[repoA] = append(store.pendingByAcceptanceUnit[repoA], rowA2)
		store.mu.Unlock()

		// Generation signature changed, so repo A unblocks immediately without waiting for cooldown.
		res, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
		if err != nil {
			t.Fatalf("newer generation cycle error = %v", err)
		}
		if got := res.ProcessedIntents; got != 2 {
			t.Fatalf("ProcessedIntents = %d, want 2 (stale intent-a + active intent-a2)", got)
		}
	})
}

func TestRepoDependencyDeadLetterAllBlockedBackoffAndSelectionWiden(t *testing.T) {
	t.Parallel()

	t.Run("all blocked partition releases lease and backs off without quarantine then converges on replay", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
		const repoA = "repository:r_repo_a"
		rowA := repoDependencyIntentRow("intent-a", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now, deadLetterRowPayload(repoA, "DEPENDS_ON"))
		store := &deadLetterTestIntentStore{
			fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
				pendingByDomain:         []sharedintent.Row{rowA},
				pendingByAcceptanceUnit: map[string][]sharedintent.Row{repoA: {rowA}},
				leaseGranted:            true,
			},
		}
		replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
		freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true}}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var waits []time.Duration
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
				PollInterval:       50 * time.Millisecond,
				DeadLetterCooldown: 5 * time.Millisecond,
			},
			Wait: func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				if len(waits) == 3 {
					replayer.mu.Lock()
					replayer.deadLettered["gen-a"] = false
					replayer.mu.Unlock()
					time.Sleep(10 * time.Millisecond)
				}
				if len(waits) >= 5 {
					cancel()
					return context.Canceled
				}
				return nil
			},
		}

		if err := runner.Run(ctx); err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
		if len(waits) < 3 {
			t.Fatalf("waits = %v, want at least 3 backoff waits", waits)
		}
		if waits[0] != 50*time.Millisecond || waits[1] != 100*time.Millisecond || waits[2] != 200*time.Millisecond {
			t.Fatalf("backoff waits = %v, want [50ms 100ms 200ms ...] (bounded poll backoff, no quarantine)", waits)
		}
		if got := len(store.marked); got != 1 || store.marked[0] != "intent-a" {
			t.Fatalf("marked intents = %v, want [intent-a] after replay", store.marked)
		}
	})

	t.Run("selection widens scan limit past blocked rows without double counting anomaly", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
		const (
			repoA = "repository:r_repo_a"
			repoB = "repository:r_repo_b"
		)
		rowA1 := repoDependencyIntentRow("intent-a1", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now, deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowA2 := repoDependencyIntentRow("intent-a2", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now.Add(time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowA3 := repoDependencyIntentRow("intent-a3", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now.Add(2*time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowB := repoDependencyIntentRow("intent-b", "scope-b", repoB, repoB, "run-gen-b", "gen-b", now.Add(3*time.Second), deadLetterRowPayload(repoB, "DEPENDS_ON"))
		store := &deadLetterTestIntentStore{
			fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
				pendingByDomain: []sharedintent.Row{rowA1, rowA2, rowA3, rowB},
				pendingByAcceptanceUnit: map[string][]sharedintent.Row{
					repoA: {rowA1, rowA2, rowA3},
					repoB: {rowB},
				},
				leaseGranted: true,
			},
		}
		replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
		freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
		instruments, metricReader := newReplaySkipInstruments(t)
		runner := RepoDependencyProjectionRunner{
			IntentReader:                    store,
			LeaseManager:                    store,
			AcceptanceUnitGate:              store,
			EdgeWriter:                      &recordingCodeCallProjectionEdgeWriter{},
			WorkloadMaterializationReplayer: replayer,
			WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
			GenerationFreshness:             freshness.check,
			AcceptedGen:                     acceptByRunSuffix,
			Instruments:                     instruments,
			Config:                          RepoDependencyProjectionRunnerConfig{BatchLimit: 2, PollInterval: 10 * time.Millisecond},
		}

		res, err := runner.processOnce(context.Background(), now)
		if err != nil {
			t.Fatalf("processOnce() error = %v", err)
		}
		if got, want := res.ProcessedIntents, 1; got != want {
			t.Fatalf("ProcessedIntents = %d, want %d", got, want)
		}
		if got := store.domainLimitRequests; len(got) != 2 || got[0] != 2 || got[1] != 4 {
			t.Fatalf("domainLimitRequests = %v, want [2 4] (widened past blocked unit)", got)
		}
		if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
			t.Fatalf("dead_lettered_item_on_active_generation counter = %d, want 1 (no double count on widen)", got)
		}
	})
}

func TestRepoDependencyDeadLetterMultiWorkerRaceIsolation(t *testing.T) {
	t.Parallel()

	store, writer, _ := deadLetterTwoRepoFixture("DEPENDS_ON")
	replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
	freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: replayer,
		WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
		GenerationFreshness:             freshness.check,
		AcceptedGen:                     acceptByRunSuffix,
		Config: RepoDependencyProjectionRunnerConfig{
			Workers:            2,
			PollInterval:       5 * time.Millisecond,
			DeadLetterCooldown: 50 * time.Millisecond,
		},
		Wait: func(_ context.Context, _ time.Duration) error {
			store.mu.Lock()
			done := len(store.marked) > 0
			store.mu.Unlock()
			if done {
				cancel()
				return context.Canceled
			}
			time.Sleep(time.Millisecond)
			return nil
		},
	}

	if err := runner.Run(ctx); err != nil {
		t.Fatalf("Run(Workers=2) error = %v", err)
	}
	store.mu.Lock()
	marked := append([]string(nil), store.marked...)
	store.mu.Unlock()
	if len(marked) != 1 || marked[0] != "intent-b" {
		t.Fatalf("marked = %v, want [intent-b]", marked)
	}
}

type coveredSuccessorDeadLetterStore struct {
	*deadLetterTestIntentStore
	covered map[string]struct{}
}

func (s *coveredSuccessorDeadLetterStore) WithAcceptanceUnit(
	ctx context.Context,
	key RepoDependencyAcceptanceUnitGateKey,
	fn func(context.Context, RepoDependencyProjectionIntentReader) error,
) (bool, error) {
	return s.deadLetterTestIntentStore.WithAcceptanceUnit(ctx, key, func(gateCtx context.Context, _ RepoDependencyProjectionIntentReader) error {
		return fn(gateCtx, s)
	})
}

func (s *coveredSuccessorDeadLetterStore) CoveredByEmittedFullSuccessorIDs(
	_ context.Context,
	_ string,
	generationIDs []string,
) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	for _, id := range generationIDs {
		if _, ok := s.covered[id]; ok {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

func TestRepoDependencyDeadLetterCooldownSurvivesTruncationAndSuccessorSplit(t *testing.T) {
	t.Parallel()

	t.Run("multi-scope unit exceeding BatchLimit keeps cooldown and rotates to repo B", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
		const (
			repoA = "repository:r_repo_a"
			repoB = "repository:r_repo_b"
		)
		rowA1 := repoDependencyIntentRow("intent-a1", "scope-a-ok", repoA, repoA, "run-gen-a-ok", "gen-a-ok", now, deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowA2 := repoDependencyIntentRow("intent-a2", "scope-a-ok", repoA, repoA, "run-gen-a-ok", "gen-a-ok", now.Add(time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowA3 := repoDependencyIntentRow("intent-a3", "scope-a-ok", repoA, repoA, "run-gen-a-ok", "gen-a-ok", now.Add(2*time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowADead := repoDependencyIntentRow("intent-a-dead", "scope-a-dead", repoA, repoA, "run-gen-a-dead", "gen-a-dead", now.Add(3*time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowB := repoDependencyIntentRow("intent-b", "scope-b", repoB, repoB, "run-gen-b", "gen-b", now.Add(4*time.Second), deadLetterRowPayload(repoB, "DEPENDS_ON"))

		store := &deadLetterTestIntentStore{
			fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
				pendingByDomain: []sharedintent.Row{rowA1, rowA2, rowA3, rowADead, rowB},
				pendingByAcceptanceUnit: map[string][]sharedintent.Row{
					repoA: {rowA1, rowA2, rowA3, rowADead},
					repoB: {rowB},
				},
				leaseGranted: true,
			},
		}
		replayer := &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a-dead": true}}
		freshness := &freshnessByGeneration{current: map[string]bool{
			"gen-a-ok": true, "gen-a-dead": true, "gen-b": true,
		}}
		instruments, metricReader := newReplaySkipInstruments(t)
		runner := RepoDependencyProjectionRunner{
			IntentReader:                    store,
			LeaseManager:                    store,
			AcceptanceUnitGate:              store,
			EdgeWriter:                      &recordingCodeCallProjectionEdgeWriter{},
			WorkloadMaterializationReplayer: replayer,
			WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
			GenerationFreshness:             freshness.check,
			AcceptedGen:                     acceptByRunSuffix,
			Instruments:                     instruments,
			Config: RepoDependencyProjectionRunnerConfig{
				BatchLimit:         2,
				PollInterval:       10 * time.Millisecond,
				DeadLetterCooldown: time.Minute,
			},
		}

		// Cycle 1 selects repo A from the truncated 2-row slice (only scope-a-ok
		// visible), loads all 4 rows inside processAcceptanceUnit, and defers
		// repo A on (scope-a-dead, gen-a-dead).
		res1, err := runner.processOnce(context.Background(), now)
		if err != nil {
			t.Fatalf("cycle 1 processOnce() error = %v", err)
		}
		if res1.ProcessedIntents != 0 {
			t.Fatalf("cycle 1 ProcessedIntents = %d, want 0", res1.ProcessedIntents)
		}
		if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
			t.Fatalf("after cycle 1 anomaly counter = %d, want 1", got)
		}

		// Cycle 2 sees the same truncated 2-row slice for repo A; cooldown must
		// NOT clear, so selection widens past repo A and projects healthy repo B.
		res2, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
		if err != nil {
			t.Fatalf("cycle 2 processOnce() error = %v", err)
		}
		if res2.ProcessedIntents != 1 {
			t.Fatalf("cycle 2 ProcessedIntents = %d, want 1 (repo B projected)", res2.ProcessedIntents)
		}
		if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
			t.Fatalf("marked = %v, want [intent-b]", store.marked)
		}
		if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
			t.Fatalf("after cycle 2 anomaly counter = %d, want 1 (cooldown must hold without re-deferring repo A)", got)
		}
	})

	t.Run("unit drained by SplitCoveredByFullSuccessorRows keeps cooldown and rotates to repo B", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
		const (
			repoA = "repository:r_repo_a"
			repoB = "repository:r_repo_b"
		)
		rowAOld := repoDependencyIntentRow("intent-a-old", "scope-a-old", repoA, repoA, "run-gen-a-old", "gen-a-old", now, deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowADead := repoDependencyIntentRow("intent-a-dead", "scope-a-dead", repoA, repoA, "run-gen-a-dead", "gen-a-dead", now.Add(time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
		rowB := repoDependencyIntentRow("intent-b", "scope-b", repoB, repoB, "run-gen-b", "gen-b", now.Add(2*time.Second), deadLetterRowPayload(repoB, "DEPENDS_ON"))

		store := &coveredSuccessorDeadLetterStore{
			deadLetterTestIntentStore: &deadLetterTestIntentStore{
				fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
					pendingByDomain: []sharedintent.Row{rowAOld, rowADead, rowB},
					pendingByAcceptanceUnit: map[string][]sharedintent.Row{
						repoA: {rowAOld, rowADead},
						repoB: {rowB},
					},
					leaseGranted: true,
				},
			},
			covered: map[string]struct{}{"gen-a-old": {}},
		}
		// Outcome-only replayer defers post-split inside projectActiveAcceptanceRows
		// so active has only (scope-a-dead, gen-a-dead) while selection sees both
		// (scope-a-old, gen-a-old) and (scope-a-dead, gen-a-dead).
		replayer := &outcomeFenceWorkloadReplayer{outcomes: map[string]WorkloadMaterializationReplayOutcome{
			"gen-a-dead": WorkloadMaterializationReplayDeadLettered,
			"gen-b":      WorkloadMaterializationReplayScheduled,
		}}
		freshness := &freshnessByGeneration{current: map[string]bool{
			"gen-a-old": true, "gen-a-dead": true, "gen-b": true,
		}}
		instruments, metricReader := newReplaySkipInstruments(t)
		runner := RepoDependencyProjectionRunner{
			IntentReader:                    store,
			LeaseManager:                    store,
			AcceptanceUnitGate:              store,
			EdgeWriter:                      &recordingCodeCallProjectionEdgeWriter{},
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
		if res1.CoveredByFullSuccessorIntents != 1 {
			t.Fatalf("cycle 1 CoveredByFullSuccessorIntents = %d, want 1", res1.CoveredByFullSuccessorIntents)
		}
		if res1.ProcessedIntents != 0 {
			t.Fatalf("cycle 1 ProcessedIntents = %d, want 0", res1.ProcessedIntents)
		}
		if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
			t.Fatalf("after cycle 1 anomaly counter = %d, want 1", got)
		}

		// Cycle 2 sees both gen-a-old and gen-a-dead pre-split; cooldown must
		// NOT clear, so selection skips repo A and projects healthy repo B.
		res2, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
		if err != nil {
			t.Fatalf("cycle 2 processOnce() error = %v", err)
		}
		if res2.ProcessedIntents != 1 {
			t.Fatalf("cycle 2 ProcessedIntents = %d, want 1 (repo B projected)", res2.ProcessedIntents)
		}
		if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
			t.Fatalf("marked = %v, want [intent-b]", store.marked)
		}
		if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
			t.Fatalf("after cycle 2 anomaly counter = %d, want 1 (cooldown must hold without re-deferring repo A)", got)
		}
	})
}
