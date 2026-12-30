// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestWaitingDeferralMapCoversEveryNonCountingClass fails when a readiness
// class exempt from the retry budget has no waiting-wake map row (#10876,
// acceptance criterion 1). Every parked wait needs a named waits-for and a
// providing save, or the set-aside cannot wake it.
func TestWaitingDeferralMapCoversEveryNonCountingClass(t *testing.T) {
	t.Parallel()

	seen := map[string]int{}
	for _, entry := range WaitingDeferralMap() {
		seen[entry.FailureClass]++
	}
	for _, class := range NonCountingReducerRetryFailureClasses() {
		if seen[class] != 1 {
			t.Errorf("non-counting class %q has %d deferral map rows, want exactly 1", class, seen[class])
		}
	}
}

// TestWaitingDeferralMapCoversOwnGateCountingClasses pins the counting side
// of the map: own-gate counting classes are never parked, and the map must
// say so explicitly so a later enrollment cannot silently park a loud dead
// letter (#10876 decision 2).
func TestWaitingDeferralMapCoversOwnGateCountingClasses(t *testing.T) {
	t.Parallel()

	byClass := map[string]WaitingDeferral{}
	for _, entry := range WaitingDeferralMap() {
		byClass[entry.FailureClass] = entry
	}
	for _, class := range pgshared.OwnGateCountingClasses() {
		entry, ok := byClass[class]
		if !ok {
			t.Errorf("own-gate counting class %q has no deferral map row", class)
			continue
		}
		if entry.WakeSite != WaitingWakeSiteCounting {
			t.Errorf("own-gate counting class %q wake site = %q, want %q (never parked)",
				class, entry.WakeSite, WaitingWakeSiteCounting)
		}
	}
}

// TestWaitingWakeKindIsClosed pins the waits_for_kind enum (#10876 decision
// 5a): every map row names one of the seven kinds, so #10877 can narrow the
// corpus fence to per-item read sets without a schema change.
func TestWaitingWakeKindIsClosed(t *testing.T) {
	t.Parallel()

	for _, entry := range WaitingDeferralMap() {
		if !entry.WaitsForKind.Valid() {
			t.Errorf("class %q names invalid waits_for_kind %q", entry.FailureClass, string(entry.WaitsForKind))
		}
		if entry.WaitsForKind == "" {
			t.Errorf("class %q has an empty waits_for_kind", entry.FailureClass)
		}
	}
}

// TestWaitingWriteSupersededClassesAreNotWaits pins that fresher-admission
// losses are not waits: no providing save will ever arrive for that
// generation, so parking them would wait forever (#10876 decision 1vii).
func TestWaitingWriteSupersededClassesAreNotWaits(t *testing.T) {
	t.Parallel()

	byClass := map[string]WaitingDeferral{}
	for _, entry := range WaitingDeferralMap() {
		byClass[entry.FailureClass] = entry
	}
	for _, class := range []string{
		"aws_cloud_runtime_drift_write_superseded",
		"aws_cloud_runtime_drift_state_pending",
		"supply_chain_impact_write_superseded",
	} {
		entry, ok := byClass[class]
		if !ok {
			t.Errorf("write-superseded class %q has no deferral map row", class)
			continue
		}
		if entry.WakeSite != WaitingWakeSiteNotAWait {
			t.Errorf("write-superseded class %q wake site = %q, want %q",
				class, entry.WakeSite, WaitingWakeSiteNotAWait)
		}
	}
}

// TestWinnersWakeQueryAlignsCycleStartToCoveringStamp pins the #10876 bound
// alignment: the winners range wake sets reopened_at to the covering
// watermark ($2), never to the wake wall time ($1). A woken row whose cycle
// start is the wake time sits epsilon past the stamp that woke it and
// re-parks on its next claim; with the bound aligned to the stamp the
// handler recheck passes at once.
func TestWinnersWakeQueryAlignsCycleStartToCoveringStamp(t *testing.T) {
	t.Parallel()

	if !strings.Contains(WakeWinnersWatermarkQuery, "reopened_at = $2::timestamptz") {
		t.Errorf("winners wake query does not align reopened_at to the covering watermark:\n%s", WakeWinnersWatermarkQuery)
	}
	if strings.Contains(WakeWinnersWatermarkQuery, waitingWakeReopenSetClause) {
		t.Errorf("winners wake query embeds the shared set clause, whose reopened_at = $1 reintroduces the re-park ratchet")
	}
}

// winnersWakeContentionTestError wraps err the way the pgx driver surfaces
// statement failures, so the classifier proof exercises errors.As.
type winnersWakeContentionTestError struct{ err error }

func (e winnersWakeContentionTestError) Error() string { return e.err.Error() }

func (e winnersWakeContentionTestError) Unwrap() error { return e.err }

// TestClassifyWinnersWakeError pins the #7597 contention contract for the
// winners in-tx wake: lock_timeout (55P03) and deadlock (40P01) roll back
// retryably with no failure class, and every other error passes through
// unchanged.
func TestClassifyWinnersWakeError(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"55P03", "40P01"} {
		pgErr := &pgconn.PgError{Code: code, Message: "contention"}
		got := pgshared.ClassifyWinnersWakeError(winnersWakeContentionTestError{err: pgErr})
		var contention WinnersWakeContentionError
		if !errors.As(got, &contention) {
			t.Errorf("code %s classified as %T (%v), want WinnersWakeContentionError", code, got, got)
			continue
		}
		if !contention.Retryable() {
			t.Errorf("code %s contention error is not Retryable", code)
		}
		if _, ok := any(contention).(interface{ FailureClass() string }); ok {
			t.Errorf("code %s contention error carries a FailureClass: the tick must never burn a queue budget", code)
		}
		if !errors.Is(got, pgErr) {
			t.Errorf("code %s contention error does not unwrap to the driver error", code)
		}
	}

	other := errors.New("connection reset")
	if got := pgshared.ClassifyWinnersWakeError(winnersWakeContentionTestError{err: other}); !errors.Is(got, other) {
		t.Errorf("non-contention error = %v, want it passed through unchanged", got)
	}
	if got := pgshared.ClassifyWinnersWakeError(other); got != other {
		t.Errorf("plain error = %v, want the identical value", got)
	}
}

func validateWaitingDeferralMap(entries []WaitingDeferral) []string {
	var violations []string
	seen := make(map[string]int, len(entries))
	sawWinnersStale := false
	for _, entry := range entries {
		if strings.TrimSpace(entry.FailureClass) == "" {
			violations = append(violations, "entry has empty FailureClass")
			continue
		}
		seen[entry.FailureClass]++
		if seen[entry.FailureClass] == 2 {
			violations = append(violations, fmt.Sprintf("duplicate FailureClass %q", entry.FailureClass))
		}
		if entry.WakeSite == WaitingWakeSiteCounting && !entry.Counting {
			violations = append(violations, fmt.Sprintf("WaitingWakeSiteCounting class %q has Counting=false", entry.FailureClass))
		}
		if entry.FailureClass == advisorygroup.WinnersWatermarkStaleFailureClass {
			sawWinnersStale = true
			if !entry.Counting {
				violations = append(violations, fmt.Sprintf("%q must have Counting=true", entry.FailureClass))
			}
		}
	}
	if !sawWinnersStale {
		violations = append(violations, fmt.Sprintf("missing %q row", advisorygroup.WinnersWatermarkStaleFailureClass))
	}
	return violations
}

// TestWaitingDeferralMapSingleSourceInvariants pins that WaitingDeferralMap is
// the single source of truth for nonCountingReducerRetryFailureClasses: no
// duplicate classes, every counting wake-site class and WinnersWatermarkStale
// has Counting=true, and nonCountingReducerRetryFailureClasses matches the
// !Counting entries in exact declaration order.
func TestWaitingDeferralMapSingleSourceInvariants(t *testing.T) {
	t.Parallel()

	entries := WaitingDeferralMap()
	if violations := validateWaitingDeferralMap(entries); len(violations) != 0 {
		t.Fatalf("WaitingDeferralMap invariant violations:\n  %s", strings.Join(violations, "\n  "))
	}

	if IsNonCountingReducerRetryFailureClass(advisorygroup.WinnersWatermarkStaleFailureClass) {
		t.Fatalf("%q must remain counting (!IsNonCountingReducerRetryFailureClass)", advisorygroup.WinnersWatermarkStaleFailureClass)
	}
	for _, class := range pgshared.OwnGateCountingClasses() {
		if IsNonCountingReducerRetryFailureClass(class) {
			t.Fatalf("own-gate counting class %q must not be non-counting", class)
		}
	}

	var want, gotCounting []string
	wantSet := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.Counting {
			gotCounting = append(gotCounting, entry.FailureClass)
			continue
		}
		if wantSet[entry.FailureClass] {
			t.Fatalf("duplicate non-counting class %q in WaitingDeferralMap", entry.FailureClass)
		}
		wantSet[entry.FailureClass] = true
		want = append(want, entry.FailureClass)
	}
	wantCounting := append([]string{advisorygroup.WinnersWatermarkStaleFailureClass}, pgshared.OwnGateCountingClasses()...)
	slices.Sort(gotCounting)
	slices.Sort(wantCounting)
	if !slices.Equal(gotCounting, wantCounting) {
		t.Fatalf("WaitingDeferralMap Counting=true classes = %v, want %v", gotCounting, wantCounting)
	}
	if got := NonCountingReducerRetryFailureClasses(); !slices.Equal(got, want) {
		t.Fatalf("NonCountingReducerRetryFailureClasses() mismatch:\n got (%d): %v\nwant (%d): %v", len(got), got, len(want), want)
	}
	if got := nonCountingReducerRetryFailureClassesFrom(entries); !slices.Equal(got, want) {
		t.Fatalf("nonCountingReducerRetryFailureClassesFrom() mismatch:\n got: %v\nwant: %v", got, want)
	}

	// Negative mutation checks prove validateWaitingDeferralMap catches every rule.
	t.Run("rejects_duplicate_class", func(t *testing.T) {
		mutated := append(slices.Clone(entries), entries[0])
		if v := validateWaitingDeferralMap(mutated); len(v) == 0 {
			t.Fatal("duplicate FailureClass mutation passed validator")
		}
	})
	t.Run("rejects_empty_class", func(t *testing.T) {
		mutated := append(slices.Clone(entries), WaitingDeferral{WaitsForKind: WaitingKindTargetCommitted, WakeSite: WaitingWakeSiteAudit})
		if v := validateWaitingDeferralMap(mutated); len(v) == 0 {
			t.Fatal("empty FailureClass mutation passed validator")
		}
	})
	t.Run("rejects_counting_site_without_flag", func(t *testing.T) {
		mutated := slices.Clone(entries)
		flipped := false
		for i := range mutated {
			if mutated[i].WakeSite == WaitingWakeSiteCounting {
				mutated[i].Counting = false
				flipped = true
				break
			}
		}
		if !flipped {
			t.Fatal("no WaitingWakeSiteCounting row found to mutate")
		}
		if v := validateWaitingDeferralMap(mutated); len(v) == 0 {
			t.Fatal("WaitingWakeSiteCounting with Counting=false passed validator")
		}
	})
	t.Run("rejects_winners_stale_without_counting", func(t *testing.T) {
		mutated := slices.Clone(entries)
		flipped := false
		for i := range mutated {
			if mutated[i].FailureClass == advisorygroup.WinnersWatermarkStaleFailureClass {
				mutated[i].Counting = false
				flipped = true
				break
			}
		}
		if !flipped {
			t.Fatal("WinnersWatermarkStaleFailureClass row not found to mutate")
		}
		if v := validateWaitingDeferralMap(mutated); len(v) == 0 {
			t.Fatal("WinnersWatermarkStaleFailureClass with Counting=false passed validator")
		}
	})
	t.Run("helper_filters_counting_in_order", func(t *testing.T) {
		sample := []WaitingDeferral{
			{FailureClass: "first_non_counting", Counting: false},
			{FailureClass: "skipped_counting", Counting: true},
			{FailureClass: "second_non_counting", Counting: false},
		}
		got := nonCountingReducerRetryFailureClassesFrom(sample)
		if !slices.Equal(got, []string{"first_non_counting", "second_non_counting"}) {
			t.Fatalf("nonCountingReducerRetryFailureClassesFrom(sample) = %v, want [first_non_counting second_non_counting]", got)
		}
	})
}

type wakeErrorFakeDB struct {
	wakeErr error
}

func (f wakeErrorFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResult{}, nil
}

func (f wakeErrorFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "reducer_waiting_items") {
		return nil, f.wakeErr
	}
	return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
}

func TestAckBatchPropagatesProducerTerminalWakeError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	sentinel := errors.New("producer wake failed")
	q := ReducerQueue{
		database:      wakeErrorFakeDB{wakeErr: sentinel},
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		Now:           func() time.Time { return now },
	}
	intents := []reducercontract.Intent{{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ClaimedAt:    &now,
	}}
	if err := q.AckBatch(context.Background(), intents, nil); !errors.Is(err, sentinel) {
		t.Fatalf("AckBatch() error = %v, want %v", err, sentinel)
	}
}

func TestWakeTerminalGenerationActiveWaitsBestEffortHandlesSuccessAndError(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	okDB := &fakeExecQueryer{}
	WakeTerminalGenerationActiveWaitsBestEffort(context.Background(), okDB, nil, "claim_sweep", "scope-1", now)

	WakeTerminalGenerationActiveWaitsBestEffort(context.Background(), wakeErrorFakeDB{wakeErr: errors.New("probe failed")}, nil, "claim_sweep", "scope-1", now)
}

func TestWaitingSatisfiedRoutesExactPhaseOnlyForPhaseCommittedKind(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	exactPhase := WaitingPhaseRequirement{
		Keyspace: string(gpphase.KeyspaceCrossRepoEvidence),
		Phase:    string(gpphase.PhaseBackwardEvidenceCommitted),
	}

	phaseDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{true}}}}}
	sat, err := WaitingSatisfied(
		context.Background(), phaseDB, WaitingKindPhaseCommitted,
		"scope-1", "gen-1", "", "", "waiter-1", nil, nil, exactPhase, now,
	)
	if err != nil || !sat {
		t.Fatalf("WaitingSatisfied(phase_committed, exact) = (%v, %v), want (true, nil)", sat, err)
	}
	if len(phaseDB.queries) != 1 || !strings.Contains(phaseDB.queries[0].query, "keyspace = $3") {
		t.Fatalf("phase_committed exact wait did not query exact phase predicate: %+v", phaseDB.queries)
	}

	genDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{false}}}}}
	sat, err = WaitingSatisfied(
		context.Background(), genDB, WaitingKindGenerationActive,
		"scope-1", "gen-1", "", "", "waiter-1", nil, nil, exactPhase, now,
	)
	if err != nil || sat {
		t.Fatalf("WaitingSatisfied(generation_active, exact) = (%v, %v), want (false, nil)", sat, err)
	}
	if len(genDB.queries) != 1 || strings.Contains(genDB.queries[0].query, "keyspace = $3") {
		t.Fatalf("generation_active wait unexpectedly took exact-phase path: %+v", genDB.queries)
	}
}
