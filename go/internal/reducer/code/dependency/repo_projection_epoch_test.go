// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

type capturingEpochLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *capturingEpochLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *capturingEpochLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}
func (h *capturingEpochLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *capturingEpochLogHandler) WithGroup(string) slog.Handler      { return h }
func (h *capturingEpochLogHandler) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.records)
}

type fakeEpochIntentStore struct {
	*fakeRepoDependencyIntentStore
	mu             sync.Mutex
	completedEpoch map[string]int
	reopenCalls    int
	reopenErr      error
	reopenFn       func(domain string, targetEpoch, limit int, now time.Time) (int, int, error)
}

func newFakeEpochIntentStore() *fakeEpochIntentStore {
	return &fakeEpochIntentStore{
		fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{
			leaseGranted:            true,
			pendingByAcceptanceUnit: make(map[string][]model.Row),
		},
		completedEpoch: make(map[string]int),
	}
}

func (f *fakeEpochIntentStore) WithAcceptanceUnit(
	ctx context.Context,
	_ RepoDependencyAcceptanceUnitGateKey,
	fn func(context.Context, RepoDependencyProjectionIntentReader) error,
) (bool, error) {
	if err := fn(ctx, f); err != nil {
		return true, err
	}
	return true, nil
}

func (f *fakeEpochIntentStore) MarkIntentsCompletedWithEpoch(
	ctx context.Context,
	intentIDs []string,
	completedAt time.Time,
	projectionEpoch int,
) (int64, error) {
	affected, err := f.MarkIntentsCompleted(ctx, intentIDs, completedAt)
	if err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range intentIDs {
		if projectionEpoch > f.completedEpoch[id] {
			f.completedEpoch[id] = projectionEpoch
		}
	}
	// Clear drained rows from pendingByDomain so the next cycle sees an empty queue.
	done := make(map[string]struct{}, len(intentIDs))
	for _, id := range intentIDs {
		done[id] = struct{}{}
	}
	f.fakeRepoDependencyIntentStore.mu.Lock()
	kept := f.pendingByDomain[:0]
	for _, row := range f.pendingByDomain {
		if _, ok := done[row.IntentID]; !ok {
			kept = append(kept, row)
		}
	}
	f.pendingByDomain = kept
	f.fakeRepoDependencyIntentStore.mu.Unlock()
	return affected, nil
}

func (f *fakeEpochIntentStore) ReopenStaleEpochIntents(
	_ context.Context,
	domain string,
	targetEpoch int,
	limit int,
	now time.Time,
) (int, int, error) {
	f.mu.Lock()
	f.reopenCalls++
	reopenErr := f.reopenErr
	fn := f.reopenFn
	f.mu.Unlock()
	if reopenErr != nil {
		return 0, 0, reopenErr
	}
	if fn != nil {
		return fn(domain, targetEpoch, limit, now)
	}
	return 0, 0, nil
}

func TestRepoDependencyProjectionEpochAtLeastOne(t *testing.T) {
	t.Parallel()

	if RepoDependencyProjectionEpoch < 1 {
		t.Fatalf("RepoDependencyProjectionEpoch = %d, want >= 1 (#13670 reason backfill)", RepoDependencyProjectionEpoch)
	}
}

func TestRepoDependencyProjectionRunnerIdleReopensStaleEpochAndDrainsWithoutLoop(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 0, 0, 0, time.UTC)
	store := newFakeEpochIntentStore()
	row := model.Row{
		IntentID:         "intent-repo-a-1",
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     "repository:repo-a",
		ScopeID:          "git-repository-scope:repository:repo-a",
		AcceptanceUnitID: "repository:repo-a",
		RepositoryID:     "repository:repo-a",
		SourceRunID:      "repo_dependency:git-repository-scope:repository:repo-a",
		GenerationID:     "gen-a-1",
		CreatedAt:        now.Add(-time.Hour),
		Payload: map[string]any{
			"action":            "upsert",
			"evidence_source":   "resolver/cross-repo",
			"repo_id":           "repository:repo-a",
			"target_repo_id":    "repository:repo-b",
			"relationship_type": "DEPLOYS_FROM",
			"evidence_type":     "argocd_applicationset_template_source",
			"rationale":         "ArgoCD ApplicationSet template source",
		},
	}
	store.pendingByAcceptanceUnit["repository:repo-a"] = []model.Row{row}

	reopenedOnce := false
	store.reopenFn = func(domain string, targetEpoch, limit int, _ time.Time) (int, int, error) {
		if domain != reducercontract.DomainRepoDependency {
			t.Errorf("domain = %q, want %q", domain, reducercontract.DomainRepoDependency)
		}
		if targetEpoch != RepoDependencyProjectionEpoch {
			t.Errorf("targetEpoch = %d, want %d", targetEpoch, RepoDependencyProjectionEpoch)
		}
		if limit != defaultRepoDependencyStaleEpochReopenBatch {
			t.Errorf("limit = %d, want %d", limit, defaultRepoDependencyStaleEpochReopenBatch)
		}
		if reopenedOnce {
			return 0, 0, nil
		}
		reopenedOnce = true
		store.fakeRepoDependencyIntentStore.mu.Lock()
		store.pendingByDomain = []model.Row{row}
		store.fakeRepoDependencyIntentStore.mu.Unlock()
		return 1, 0, nil
	}

	writer := &recordingCodeCallProjectionEdgeWriter{}
	runner := RepoDependencyProjectionRunner{
		IntentReader:       store,
		LeaseManager:       store,
		AcceptanceUnitGate: store,
		EdgeWriter:         writer,
		AcceptedGen:        acceptedGenerationFixed("gen-a-1", true),
		ProjectionEpoch:    RepoDependencyProjectionEpoch,
		StaleEpochReopener: store,
		Config: RepoDependencyProjectionRunnerConfig{
			LeaseOwner:     "epoch-test-worker",
			PartitionID:    0,
			PartitionCount: 1,
		},
	}

	// Cycle 1: queue is empty -> stale-epoch reopener reopens 1 acceptance unit.
	res1, err := runner.processOnce(t.Context(), now)
	if err != nil {
		t.Fatalf("cycle 1 processOnce() error = %v", err)
	}
	if res1.ReopenedStaleEpochIntents != 1 {
		t.Fatalf("cycle 1 ReopenedStaleEpochIntents = %d, want 1", res1.ReopenedStaleEpochIntents)
	}

	// Cycle 2: runner drains the reopened acceptance unit, writes edges, and stamps epoch.
	res2, err := runner.processOnce(t.Context(), now.Add(time.Second))
	if err != nil {
		t.Fatalf("cycle 2 processOnce() error = %v", err)
	}
	if res2.ProcessedIntents != 1 {
		t.Fatalf("cycle 2 ProcessedIntents = %d, want 1", res2.ProcessedIntents)
	}
	if store.completedEpoch["intent-repo-a-1"] != RepoDependencyProjectionEpoch {
		t.Fatalf("stamped epoch = %d, want %d", store.completedEpoch["intent-repo-a-1"], RepoDependencyProjectionEpoch)
	}
	if len(writer.writeCalls) != 1 {
		t.Fatalf("written edge batches = %d, want 1", len(writer.writeCalls))
	}

	// Cycle 3: queue empty again -> stale-epoch reopener returns 0 (anti-loop).
	res3, err := runner.processOnce(t.Context(), now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("cycle 3 processOnce() error = %v", err)
	}
	if res3.ProcessedIntents != 0 || res3.ReopenedStaleEpochIntents != 0 {
		t.Fatalf("cycle 3 = %+v, want zero work after convergence", res3)
	}
}

func TestRepoDependencyProjectionRunnerSkipsStaleEpochReopenWhenPendingOrNonLeaderShard(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 0, 0, 0, time.UTC)

	t.Run("pending work takes priority over stale epoch reopen", func(t *testing.T) {
		t.Parallel()

		store := newFakeEpochIntentStore()
		row := model.Row{
			IntentID:         "intent-live-1",
			ProjectionDomain: reducercontract.DomainRepoDependency,
			PartitionKey:     "repository:repo-live",
			ScopeID:          "git-repository-scope:repository:repo-live",
			AcceptanceUnitID: "repository:repo-live",
			RepositoryID:     "repository:repo-live",
			SourceRunID:      "repo_dependency:git-repository-scope:repository:repo-live",
			GenerationID:     "gen-live-1",
			CreatedAt:        now,
			Payload: map[string]any{
				"action":            "upsert",
				"evidence_source":   "resolver/cross-repo",
				"repo_id":           "repository:repo-live",
				"target_repo_id":    "repository:repo-target",
				"relationship_type": "DEPENDS_ON",
			},
		}
		store.pendingByDomain = []model.Row{row}
		store.pendingByAcceptanceUnit["repository:repo-live"] = []model.Row{row}

		runner := RepoDependencyProjectionRunner{
			IntentReader:       store,
			LeaseManager:       store,
			AcceptanceUnitGate: store,
			EdgeWriter:         &recordingCodeCallProjectionEdgeWriter{},
			AcceptedGen:        acceptedGenerationFixed("gen-live-1", true),
			ProjectionEpoch:    RepoDependencyProjectionEpoch,
			StaleEpochReopener: store,
		}
		if _, err := runner.processOnce(t.Context(), now); err != nil {
			t.Fatalf("processOnce() error = %v", err)
		}
		if store.reopenCalls != 0 {
			t.Fatalf("reopenCalls = %d, want 0 while pending work exists", store.reopenCalls)
		}
	})

	t.Run("non-leader shard does not invoke stale epoch reopen", func(t *testing.T) {
		t.Parallel()

		store := newFakeEpochIntentStore()
		runner := RepoDependencyProjectionRunner{
			IntentReader:       store,
			LeaseManager:       store,
			AcceptanceUnitGate: store,
			EdgeWriter:         &recordingCodeCallProjectionEdgeWriter{},
			AcceptedGen:        acceptedGenerationFixed("", false),
			ProjectionEpoch:    RepoDependencyProjectionEpoch,
			StaleEpochReopener: store,
			Config: RepoDependencyProjectionRunnerConfig{
				PartitionID:    1,
				PartitionCount: 2,
			},
		}
		if _, err := runner.processOnce(t.Context(), now); err != nil {
			t.Fatalf("processOnce() error = %v", err)
		}
		if store.reopenCalls != 0 {
			t.Fatalf("non-leader shard reopenCalls = %d, want 0", store.reopenCalls)
		}
	})

	t.Run("zero projection epoch disables stale epoch reopen", func(t *testing.T) {
		t.Parallel()

		store := newFakeEpochIntentStore()
		runner := RepoDependencyProjectionRunner{
			IntentReader:       store,
			LeaseManager:       store,
			AcceptanceUnitGate: store,
			EdgeWriter:         &recordingCodeCallProjectionEdgeWriter{},
			AcceptedGen:        acceptedGenerationFixed("", false),
			ProjectionEpoch:    0,
			StaleEpochReopener: store,
		}
		if _, err := runner.processOnce(t.Context(), now); err != nil {
			t.Fatalf("processOnce() error = %v", err)
		}
		if store.reopenCalls != 0 {
			t.Fatalf("zero-epoch reopenCalls = %d, want 0", store.reopenCalls)
		}
	})

	t.Run("stale epoch reopen error fails cycle closed", func(t *testing.T) {
		t.Parallel()

		store := newFakeEpochIntentStore()
		wantErr := errors.New("reopen boom")
		store.reopenErr = wantErr
		runner := RepoDependencyProjectionRunner{
			IntentReader:       store,
			LeaseManager:       store,
			AcceptanceUnitGate: store,
			EdgeWriter:         &recordingCodeCallProjectionEdgeWriter{},
			AcceptedGen:        acceptedGenerationFixed("", false),
			ProjectionEpoch:    RepoDependencyProjectionEpoch,
			StaleEpochReopener: store,
		}
		_, err := runner.processOnce(t.Context(), now)
		if !errors.Is(err, wantErr) {
			t.Fatalf("processOnce() error = %v, want %v", err, wantErr)
		}
	})
}

type failingEpochCompleterReader struct {
	*fakeRepoDependencyIntentStore
	epochErr  error
	legacyErr error
}

func (f *failingEpochCompleterReader) MarkIntentsCompleted(ctx context.Context, intentIDs []string, completedAt time.Time) (int64, error) {
	if f.legacyErr != nil {
		return 0, f.legacyErr
	}
	return f.fakeRepoDependencyIntentStore.MarkIntentsCompleted(ctx, intentIDs, completedAt)
}

func (f *failingEpochCompleterReader) MarkIntentsCompletedWithEpoch(
	_ context.Context,
	_ []string,
	_ time.Time,
	_ int,
) (int64, error) {
	return 0, f.epochErr
}

func TestMarkAcceptanceIntentsCompletedWrapsErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 0, 0, 0, time.UTC)

	t.Run("epoch completer error preserves cause", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("epoch mark failed")
		reader := &failingEpochCompleterReader{
			fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{},
			epochErr:                      wantErr,
		}
		runner := RepoDependencyProjectionRunner{ProjectionEpoch: RepoDependencyProjectionEpoch}
		if _, err := runner.markAcceptanceIntentsCompleted(t.Context(), reader, []string{"i-1"}, now); !errors.Is(err, wantErr) {
			t.Fatalf("markAcceptanceIntentsCompleted() error = %v, want wrapping %v", err, wantErr)
		}
	})

	t.Run("legacy completer fallback error preserves cause", func(t *testing.T) {
		t.Parallel()
		wantErr := errors.New("legacy mark failed")
		reader := &failingEpochCompleterReader{
			fakeRepoDependencyIntentStore: &fakeRepoDependencyIntentStore{},
			legacyErr:                     wantErr,
		}
		runner := RepoDependencyProjectionRunner{ProjectionEpoch: 0}
		if _, err := runner.markAcceptanceIntentsCompleted(t.Context(), reader, []string{"i-1"}, now); !errors.Is(err, wantErr) {
			t.Fatalf("markAcceptanceIntentsCompleted() error = %v, want wrapping %v", err, wantErr)
		}
	})
}

func TestReopenStaleEpochWorkLoggingAndCountSum(t *testing.T) {
	t.Parallel()

	now := time.Date(2027, time.January, 1, 21, 0, 0, 0, time.UTC)
	cases := []struct {
		name            string
		reopenedUnits   int
		stampedInactive int
		wantTotal       int
		wantLogs        int
	}{
		{name: "both zero logs nothing", reopenedUnits: 0, stampedInactive: 0, wantTotal: 0, wantLogs: 0},
		{name: "only reopened units logs once", reopenedUnits: 2, stampedInactive: 0, wantTotal: 2, wantLogs: 1},
		{name: "only stamped inactive logs once", reopenedUnits: 0, stampedInactive: 3, wantTotal: 3, wantLogs: 1},
		{name: "both non-zero returns exact sum and logs once", reopenedUnits: 2, stampedInactive: 3, wantTotal: 5, wantLogs: 1},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := newFakeEpochIntentStore()
			store.reopenFn = func(string, int, int, time.Time) (int, int, error) {
				return tc.reopenedUnits, tc.stampedInactive, nil
			}
			logHandler := &capturingEpochLogHandler{}
			runner := RepoDependencyProjectionRunner{
				ProjectionEpoch:    RepoDependencyProjectionEpoch,
				StaleEpochReopener: store,
				Logger:             slog.New(logHandler),
			}
			got, err := runner.reopenStaleEpochWork(t.Context(), now)
			if err != nil {
				t.Fatalf("reopenStaleEpochWork() error = %v", err)
			}
			if got != tc.wantTotal {
				t.Fatalf("reopenStaleEpochWork() = %d, want %d", got, tc.wantTotal)
			}
			if gotLogs := logHandler.count(); gotLogs != tc.wantLogs {
				t.Fatalf("logged records = %d, want %d", gotLogs, tc.wantLogs)
			}
		})
	}
}

func TestRepoDependencyProjectionRunnerRunResetsBackoffOnStaleEpochReopen(t *testing.T) {
	t.Parallel()

	store := newFakeEpochIntentStore()
	cycle := 0
	store.reopenFn = func(string, int, int, time.Time) (int, int, error) {
		cycle++
		if cycle == 2 {
			return 1, 0, nil
		}
		return 0, 0, nil
	}

	const poll = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var delays []time.Duration
	runner := RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              store,
		EdgeWriter:                      &recordingCodeCallProjectionEdgeWriter{},
		WorkloadMaterializationReplayer: &recordingWorkloadMaterializationReplayer{},
		WorkloadReadinessPrefetch:       readyRepoDependencyWorkloadPrefetch,
		AcceptedGen:                     acceptedGenerationFixed("", false),
		ProjectionEpoch:                 RepoDependencyProjectionEpoch,
		StaleEpochReopener:              store,
		Config: RepoDependencyProjectionRunnerConfig{
			LeaseOwner:     "epoch-backoff-worker",
			PollInterval:   poll,
			LeaseTTL:       5 * time.Minute,
			CycleTimeout:   30 * time.Second,
			PartitionID:    0,
			PartitionCount: 1,
		},
		Wait: func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			if len(delays) >= 3 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}

	if err := runner.Run(ctx); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if len(delays) != 3 {
		t.Fatalf("wait delays = %v, want 3 entries", delays)
	}
	// Cycle 1: empty (consecutiveEmpty=1 -> poll).
	// Cycle 2: reopened stale epoch -> consecutiveEmpty reset to 0 -> waits base poll (not 2*poll).
	// Cycle 3: empty (consecutiveEmpty=1 -> poll, proving consecutiveEmpty was reset).
	for i, got := range delays {
		if got != poll {
			t.Fatalf("delay[%d] = %v, want %v (all delays=%v)", i, got, poll, delays)
		}
	}
}
