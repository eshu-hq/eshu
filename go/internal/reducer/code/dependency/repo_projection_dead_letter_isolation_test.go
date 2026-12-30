// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type deadLetterTestIntentStore struct {
	*fakeRepoDependencyIntentStore
	releaseMu     sync.Mutex
	leaseReleases int
}

func (s *deadLetterTestIntentStore) ReleasePartitionLease(
	ctx context.Context,
	domain string,
	partitionID, partitionCount int,
	leaseOwner string,
) error {
	s.releaseMu.Lock()
	s.leaseReleases++
	s.releaseMu.Unlock()
	return s.fakeRepoDependencyIntentStore.ReleasePartitionLease(ctx, domain, partitionID, partitionCount, leaseOwner)
}

func (s *deadLetterTestIntentStore) releaseCount() int {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	return s.leaseReleases
}

// deadLetterAwareWorkloadReplayer implements WorkloadMaterializationFenceOutcomeReplayer
// and WorkloadMaterializationDeadLetterChecker so tests cover both the read-only
// pre-write/selection probe and the fenced replay outcome contract.
type deadLetterAwareWorkloadReplayer struct {
	mu              sync.Mutex
	calls           []workloadMaterializationReplayCall
	probeCalls      int
	probeCallsByGen map[string]int
	deadLettered    map[string]bool
	outcomes        map[string]WorkloadMaterializationReplayOutcome
}

func (r *deadLetterAwareWorkloadReplayer) IsWorkloadMaterializationDeadLettered(
	_ context.Context,
	_, generationID, _ string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probeCalls++
	if r.probeCallsByGen == nil {
		r.probeCallsByGen = make(map[string]int)
	}
	r.probeCallsByGen[generationID]++
	return r.deadLettered[generationID], nil
}

func (r *deadLetterAwareWorkloadReplayer) probeCountFor(generationID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probeCallsByGen[generationID]
}

func (r *deadLetterAwareWorkloadReplayer) ReplayWorkloadMaterialization(
	_ context.Context,
	scopeID, generationID, entityKey string,
) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, workloadMaterializationReplayCall{
		scopeID: scopeID, generationID: generationID, entityKey: entityKey,
	})
	return !r.deadLettered[generationID], nil
}

func (r *deadLetterAwareWorkloadReplayer) ReplayWorkloadMaterializationForFence(
	ctx context.Context,
	scopeID, generationID, entityKey, repoID, fence string,
) (bool, error) {
	outcome, err := r.ReplayWorkloadMaterializationForFenceOutcome(ctx, scopeID, generationID, entityKey, repoID, fence)
	return outcome == WorkloadMaterializationReplayScheduled, err
}

func (r *deadLetterAwareWorkloadReplayer) ReplayWorkloadMaterializationForFenceOutcome(
	_ context.Context,
	scopeID, generationID, entityKey, repoID, fence string,
) (WorkloadMaterializationReplayOutcome, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, workloadMaterializationReplayCall{
		scopeID: scopeID, generationID: generationID, entityKey: entityKey,
		repoID: repoID, fence: fence, fenced: true,
	})
	if r.deadLettered[generationID] {
		return WorkloadMaterializationReplayDeadLettered, nil
	}
	if outcome, ok := r.outcomes[generationID]; ok {
		return outcome, nil
	}
	return WorkloadMaterializationReplayScheduled, nil
}

func deadLetterRowPayload(repoID, relType string) map[string]any {
	if relType == "RUNS_ON" {
		return map[string]any{
			"repo_id":           repoID,
			"platform_id":       "platform:kubernetes:none:cluster/prod:none:none",
			"relationship_type": "RUNS_ON",
			"evidence_source":   repo.CrossRepoEvidenceSource,
		}
	}
	return map[string]any{
		"repo_id":           repoID,
		"target_repo_id":    "repository:r_target",
		"relationship_type": "DEPENDS_ON",
		"evidence_source":   repo.CrossRepoEvidenceSource,
	}
}

func deadLetterTwoRepoFixture(
	relType string,
) (*deadLetterTestIntentStore, *recordingCodeCallProjectionEdgeWriter, time.Time) {
	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	const (
		repoA = "repository:r_repo_a"
		repoB = "repository:r_repo_b"
	)
	rowA := repoDependencyIntentRow("intent-a", "scope-a", repoA, repoA, "run-gen-a", "gen-a", now, deadLetterRowPayload(repoA, relType))
	rowB := repoDependencyIntentRow("intent-b", "scope-b", repoB, repoB, "run-gen-b", "gen-b", now.Add(time.Second), deadLetterRowPayload(repoB, relType))
	base := &fakeRepoDependencyIntentStore{
		pendingByDomain: []model.Row{rowA, rowB},
		pendingByAcceptanceUnit: map[string][]model.Row{
			repoA: {rowA},
			repoB: {rowB},
		},
		leaseGranted: true,
	}
	return &deadLetterTestIntentStore{fakeRepoDependencyIntentStore: base}, &recordingCodeCallProjectionEdgeWriter{}, now
}

func TestRepoDependencyDeadLetterIsolationTwoReposPreAndPostWrite(t *testing.T) {
	t.Parallel()

	for _, relType := range []string{"RUNS_ON", "DEPENDS_ON"} {
		for _, withChecker := range []bool{true, false} {
			name := relType + "/outcome_only"
			if withChecker {
				name = relType + "/with_read_only_checker"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				store, writer, now := deadLetterTwoRepoFixture(relType)
				freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
				instruments, metricReader := newReplaySkipInstruments(t)
				var logs bytes.Buffer

				var replayer WorkloadMaterializationFenceReplayer
				var aware *deadLetterAwareWorkloadReplayer
				if withChecker {
					aware = &deadLetterAwareWorkloadReplayer{deadLettered: map[string]bool{"gen-a": true}}
					replayer = aware
				} else {
					replayer = &outcomeFenceWorkloadReplayer{outcomes: map[string]WorkloadMaterializationReplayOutcome{
						"gen-a": WorkloadMaterializationReplayDeadLettered,
						"gen-b": WorkloadMaterializationReplayScheduled,
					}}
				}

				runner := RepoDependencyProjectionRunner{
					IntentReader:       store,
					LeaseManager:       store,
					AcceptanceUnitGate: store,
					EdgeWriter:         writer,
					WorkloadMaterializationReplayer: replayer.(interface {
						ReplayWorkloadMaterialization(context.Context, string, string, string) (bool, error)
					}),
					WorkloadReadinessPrefetch: func(
						_ context.Context, _ []readiness.PhaseKey, _ readiness.Phase,
					) (readiness.ReadinessLookup, error) {
						return func(key readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
							return key.GenerationID == "gen-b", key.GenerationID == "gen-b"
						}, nil
					},
					GenerationFreshness: freshness.check,
					AcceptedGen:         acceptByRunSuffix,
					Instruments:         instruments,
					Logger:              slog.New(slog.NewJSONHandler(&logs, nil)),
					Config:              RepoDependencyProjectionRunnerConfig{PollInterval: 10 * time.Millisecond},
				}

				cycles := 2
				if withChecker {
					cycles = 1
				}
				for i := range cycles {
					if _, err := runner.processOnce(context.Background(), now.Add(time.Duration(i)*time.Millisecond)); err != nil {
						t.Fatalf("cycle %d processOnce() error = %v, want nil (no quarantine)", i+1, err)
					}
				}
				if got := store.releaseCount(); got != cycles {
					t.Fatalf("lease releases = %d, want %d (clean release on every cycle)", got, cycles)
				}
				if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
					t.Fatalf("marked intents = %v, want [intent-b]", store.marked)
				}
				if withChecker && aware != nil {
					for _, call := range aware.calls {
						if call.generationID == "gen-a" {
							t.Fatalf("read-only checker path must not schedule replay for dead-lettered gen-a: %+v", call)
						}
					}
					for _, write := range writer.writeCalls {
						for _, row := range write.rows {
							if row.RepositoryID == "repository:r_repo_a" {
								t.Fatalf("read-only checker path must not write Neo4j rows for dead-lettered repo A")
							}
						}
					}
				}
				if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
					t.Fatalf("dead_lettered_item_on_active_generation counter = %d, want 1", got)
				}
				if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyUnscheduledFencedReplayOnActiveGeneration); got != 0 {
					t.Fatalf("unscheduled_fenced_replay_on_active_generation counter = %d, want 0", got)
				}
				logText := logs.String()
				for _, want := range []string{
					`"` + telemetry.LogKeyAcceptanceUnitID + `":"repository:r_repo_a"`,
					`"scope_id":"scope-a"`,
					`"generation_id":"gen-a"`,
					`"entity_key":"repo:r_repo_a"`,
					`"reason":"dead_lettered_item_on_active_generation"`,
				} {
					if !strings.Contains(logText, want) {
						t.Fatalf("structured WARN log missing %s:\n%s", want, logText)
					}
				}
				if strings.Contains(logText, "repo_dependency_projection_lease_quarantined") {
					t.Fatalf("unexpected lease quarantine in logs:\n%s", logText)
				}
			})
		}
	}
}

func TestRepoDependencyDeadLetterPreWriteInsideAcceptanceUnitSkipsGraphWrite(t *testing.T) {
	t.Parallel()

	store, writer, now := deadLetterTwoRepoFixture("DEPENDS_ON")
	// Selection sees only gen-a (healthy); loadAllAcceptanceUnitIntents inside
	// processAcceptanceUnit loads an additional active row (gen-a-dead) that was
	// not in the selection window, so pre-write probes it and defers before
	// any Neo4j writes.
	const repoA = "repository:r_repo_a"
	rowADead := repoDependencyIntentRow("intent-a-dead", "scope-a-dead", repoA, repoA, "run-gen-a-dead", "gen-a-dead", now.Add(2*time.Second), deadLetterRowPayload(repoA, "DEPENDS_ON"))
	store.pendingByAcceptanceUnit[repoA] = append(store.pendingByAcceptanceUnit[repoA], rowADead)

	replayer := &deadLetterAwareWorkloadReplayer{
		deadLettered: map[string]bool{"gen-a-dead": true},
	}
	freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-a-dead": true, "gen-b": true}}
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

	res, err := runner.processOnce(context.Background(), now)
	if err != nil {
		t.Fatalf("cycle 1 processOnce() error = %v, want nil", err)
	}
	if res.ProcessedIntents != 0 {
		t.Fatalf("cycle 1 ProcessedIntents = %d, want 0", res.ProcessedIntents)
	}
	if got := len(writer.writeCalls); got != 0 {
		t.Fatalf("write calls = %d, want 0 (pre-write check must defer before Neo4j writes)", got)
	}
	if got := len(replayer.calls); got != 0 {
		t.Fatalf("replay calls = %d, want 0 (must not schedule replay prematurely)", got)
	}
	if got := store.releaseCount(); got != 1 {
		t.Fatalf("lease releases = %d, want 1", got)
	}
	if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 1 {
		t.Fatalf("dead_lettered_item_on_active_generation = %d, want 1", got)
	}

	// Cycle 2 skips cooled-down repo A and projects repo B.
	res2, err := runner.processOnce(context.Background(), now.Add(time.Millisecond))
	if err != nil {
		t.Fatalf("cycle 2 processOnce() error = %v, want nil", err)
	}
	if res2.ProcessedIntents != 1 {
		t.Fatalf("cycle 2 ProcessedIntents = %d, want 1", res2.ProcessedIntents)
	}
	if got := len(store.marked); got != 1 || store.marked[0] != "intent-b" {
		t.Fatalf("marked = %v, want [intent-b]", store.marked)
	}
}

func TestRepoDependencyDeadLetterGenericNotScheduledStillQuarantines(t *testing.T) {
	t.Parallel()

	store, writer, now := deadLetterTwoRepoFixture("RUNS_ON")
	replayer := &outcomeFenceWorkloadReplayer{outcomes: map[string]WorkloadMaterializationReplayOutcome{
		"gen-a": WorkloadMaterializationReplayNotScheduled,
	}}
	freshness := &freshnessByGeneration{current: map[string]bool{"gen-a": true, "gen-b": true}}
	instruments, metricReader := newReplaySkipInstruments(t)
	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: replayer,
		WorkloadReadinessPrefetch: func(
			_ context.Context, _ []readiness.PhaseKey, _ readiness.Phase,
		) (readiness.ReadinessLookup, error) {
			return func(readiness.PhaseKey, readiness.Phase) (bool, bool) { return false, false }, nil
		},
		GenerationFreshness: freshness.check,
		AcceptedGen:         acceptByRunSuffix,
		Instruments:         instruments,
		Config:              RepoDependencyProjectionRunnerConfig{PollInterval: 10 * time.Millisecond},
	}

	_, err := runner.processOnce(context.Background(), now)
	if err == nil || !strings.Contains(err.Error(), "quarantine repo dependency lease") {
		t.Fatalf("processOnce() error = %v, want lease quarantine for generic NotScheduled", err)
	}
	if got := store.releaseCount(); got != 0 {
		t.Fatalf("lease releases = %d, want 0 on fail-closed quarantine", got)
	}
	if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyUnscheduledFencedReplayOnActiveGeneration); got != 1 {
		t.Fatalf("unscheduled_fenced_replay_on_active_generation counter = %d, want 1", got)
	}
	if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 0 {
		t.Fatalf("dead_lettered_item_on_active_generation counter = %d, want 0", got)
	}
}

func TestRepoDependencyDeadLetterRetiredMidCycleSkipsCleanly(t *testing.T) {
	t.Parallel()

	for _, withChecker := range []bool{true, false} {
		name := "fenced_replay_retired_race"
		if withChecker {
			name = "pre_write_check_retired_race"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reader, writer, now := repoDependencyReplaySkipFixture("gen-a")
			freshness := &freshnessByGeneration{sequence: map[string][]bool{"gen-a": {true, false}}}
			instruments, metricReader := newReplaySkipInstruments(t)

			runner := RepoDependencyProjectionRunner{
				IntentReader:              reader,
				LeaseManager:              reader,
				AcceptanceUnitGate:        reader,
				EdgeWriter:                writer,
				WorkloadReadinessPrefetch: readyRepoDependencyWorkloadPrefetch,
				GenerationFreshness:       freshness.check,
				AcceptedGen:               acceptByRunSuffix,
				Instruments:               instruments,
				Config:                    RepoDependencyProjectionRunnerConfig{PollInterval: 10 * time.Millisecond},
			}
			if withChecker {
				runner.WorkloadMaterializationReplayer = &deadLetterAwareWorkloadReplayer{
					deadLettered: map[string]bool{"gen-a": true},
				}
			} else {
				runner.WorkloadMaterializationReplayer = &outcomeFenceWorkloadReplayer{
					outcomes: map[string]WorkloadMaterializationReplayOutcome{
						"gen-a": WorkloadMaterializationReplayDeadLettered,
					},
				}
			}

			result, err := runner.processOnce(context.Background(), now)
			if err != nil {
				t.Fatalf("processOnce() error = %v, want nil once retired", err)
			}
			if got, want := result.ProcessedIntents, 1; got != want {
				t.Fatalf("ProcessedIntents = %d, want %d", got, want)
			}
			if got := replaySkipCounter(t, metricReader, telemetry.RepoDependencyReplaySkipInactiveGeneration); got != 1 {
				t.Fatalf("inactive_generation skip counter = %d, want 1", got)
			}
			if got := generationAnomalyCounter(t, metricReader, telemetry.RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration); got != 0 {
				t.Fatalf("dead_lettered_item_on_active_generation counter = %d, want 0", got)
			}
		})
	}
}
