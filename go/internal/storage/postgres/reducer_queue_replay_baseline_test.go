// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// replayBaselineCountingError is a counting retryable reducer failure: it
// spends the retry budget, unlike the non-counting readiness classes.
type replayBaselineCountingError struct{}

func (replayBaselineCountingError) Error() string   { return "transient reducer failure" }
func (replayBaselineCountingError) Retryable() bool { return true }

// replayBaselineIntent builds the intent a replayed reducer dead letter
// claims with: the claim fence keeps counting (attempt 4) while the baseline
// records the attempt the replay saw (3).
func replayBaselineIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:              "replayed-reducer-1",
		AttemptCount:          4,
		ReplayAttemptBaseline: 3,
	}
}

// TestReducerQueueFailRetriesFirstCountingFailureAfterReplay is the #11184
// regression: a reducer row dead-lettered at attempt 3 and replayed keeps
// attempt_count 3 with replay_attempt_baseline 3; its first claim counts 4.
// That first counting failure must retry as a new row's does. Before the fix
// 4 < 3 was false and the row dead-lettered at once.
func TestReducerQueueFailRetriesFirstCountingFailureAfterReplay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    2 * time.Minute,
		MaxAttempts:   3,
		Now:           func() time.Time { return now },
	}

	if err := queue.Fail(context.Background(), replayBaselineIntent(), replayBaselineCountingError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("first counting failure after replay should retry, query:\n%s", db.queries[0].query)
	}
}

// TestReducerQueueFailReplayBackoffMatchesNewRow proves the first counting
// failure after a replay backs off as a new row's first failure does (attempt
// input 1), not as the claim fence's attempt 4 would.
func TestReducerQueueFailReplayBackoffMatchesNewRow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	nextAttempt := func(intent reducercontract.Intent) time.Time {
		t.Helper()
		db := &fakeExecQueryer{}
		queue := ReducerQueue{
			database:      db,
			LeaseOwner:    "reducer-1",
			LeaseDuration: time.Minute,
			RetryDelay:    2 * time.Minute,
			MaxAttempts:   10,
			Now:           func() time.Time { return now },
		}
		if err := queue.Fail(context.Background(), intent, replayBaselineCountingError{}); err != nil {
			t.Fatalf("Fail() error = %v, want nil", err)
		}
		if got, want := len(db.queries), 1; got != want {
			t.Fatalf("query count = %d, want %d", got, want)
		}
		if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
			t.Fatalf("Fail() should retry, query:\n%s", db.queries[0].query)
		}
		at, ok := db.queries[0].args[4].(time.Time)
		if !ok {
			t.Fatalf("retry arg $5 = %T, want next_attempt_at time", db.queries[0].args[4])
		}
		return at
	}
	fresh := nextAttempt(reducercontract.Intent{IntentID: "fresh", AttemptCount: 1})
	replayed := nextAttempt(replayBaselineIntent())
	unreplayed := nextAttempt(reducercontract.Intent{IntentID: "unreplayed", AttemptCount: 4})
	if !replayed.Equal(fresh) {
		t.Fatalf("replayed first failure retries at %v, want the new-row delay %v", replayed.Sub(now), fresh.Sub(now))
	}
	if !unreplayed.After(fresh) {
		t.Fatalf("attempt 4 without a baseline retries at %v, want a longer delay than %v", unreplayed.Sub(now), fresh.Sub(now))
	}
}

// TestReducerQueueRetryBaselineDifferential pins the #11184 retry budget
// against the rule it extends: with baseline 0 every attempt decides exactly
// as before (attempt < MaxAttempts), and with baseline b a cell decides as
// the baseline-0 cell b attempts earlier, because the claims before the
// replay no longer count. The non-counting readiness branch never reads the
// baseline.
func TestReducerQueueRetryBaselineDifferential(t *testing.T) {
	t.Parallel()

	queue := ReducerQueue{MaxAttempts: 3}
	decide := func(attempts, baseline int) bool {
		return queue.retryable(replayBaselineCountingError{}, "", reducercontract.Intent{
			AttemptCount:          attempts,
			ReplayAttemptBaseline: baseline,
		})
	}
	cells := 0
	for attempts := 1; attempts <= 10; attempts++ {
		if got := decide(attempts, 0); got != (attempts < 3) {
			t.Fatalf("baseline 0, attempt %d: retryable = %v, want %v as before the fix",
				attempts, got, attempts < 3)
		}
		for baseline := 1; baseline <= attempts; baseline++ {
			if got, want := decide(attempts, baseline), decide(attempts-baseline, 0); got != want {
				t.Fatalf("baseline %d, attempt %d: retryable = %v, want %v (the baseline-0 cell at attempt %d)",
					baseline, attempts, got, want, attempts-baseline)
			}
			cells++
		}
	}
	if cells == 0 {
		t.Fatal("differential covered no baseline cells")
	}
}

// TestScanReducerIntentReadsReplayBaseline pins the claim scan: the replay
// baseline the claim query selects rides the intent so Fail can subtract it.
func TestScanReducerIntentReadsReplayBaseline(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	rawPayload := []byte(`{"entity_key":"repo-1","reason":"replay proof","fact_id":"fact-1","source_system":"git"}`)
	rows := &fake.Rows{Data: [][]any{{
		"intent-baseline",
		"scope-1",
		"gen-1",
		"code_call_materialization",
		4,
		// #11184: the baseline rides between the attempt count and the
		// claim epoch.
		int64(3),
		int64(0),
		now,
		now,
		now,
		now,
		"",
		"",
		"",
		sql.NullString{},
		rawPayload,
	}}}
	if !rows.Next() {
		t.Fatal("staged row: want Next true")
	}
	intent, err := scanReducerIntent(rows)
	if err != nil {
		t.Fatalf("scanReducerIntent: %v", err)
	}
	if intent.AttemptCount != 4 {
		t.Fatalf("intent.AttemptCount = %d, want 4", intent.AttemptCount)
	}
	if intent.ReplayAttemptBaseline != 3 {
		t.Fatalf("intent.ReplayAttemptBaseline = %d, want 3", intent.ReplayAttemptBaseline)
	}
}

// TestClaimBatchQuerySelectsReplayBaseline pins the claim shape: the batch
// claim query must select work.replay_attempt_baseline so the scanner above
// has a column to read.
func TestClaimBatchQuerySelectsReplayBaseline(t *testing.T) {
	t.Parallel()

	if !strings.Contains(claimReducerWorkBatchQuery, "work.replay_attempt_baseline") {
		t.Fatalf("batch claim query must select work.replay_attempt_baseline")
	}
}

// TestEveryReducerAttemptResetAlsoResetsReplayBaseline is the census guard
// against future drift: every reducer writer that resets attempt_count to 0
// in the same statement must also reset replay_attempt_baseline to 0 there,
// so a reopened row never inherits a stale baseline that would grant it
// retries it did not earn.
func TestEveryReducerAttemptResetAlsoResetsReplayBaseline(t *testing.T) {
	t.Parallel()

	resets := map[string]string{
		"ReopenSucceededReducerSetClause":                  ReopenSucceededReducerSetClause(telemetry.RequeueReasonMaintenanceReopen),
		"scheduleCrossScopeMaterializationReplayQuery":     scheduleCrossScopeMaterializationReplayQuery,
		"scheduleWorkloadMaterializationDigestReplayQuery": scheduleWorkloadMaterializationDigestReplayQuery,
		"retouchReducerWorkItemQuery":                      retouchReducerWorkItemQuery,
		"scheduleWorkloadMaterializationFencedReplayQuery": scheduleWorkloadMaterializationFencedReplayQuery,
		"reopenSupplyChainImpactHolderQuery":               reopenSupplyChainImpactHolderQuery,
		"serviceCatalogRuntimeRetriggerCTEs":               serviceCatalogRuntimeRetriggerCTEs,
		// activationWakeQuery (activation package) and
		// FanoutCrossScopeCompletionQuery (completionstore package) carry
		// the same reset; each package pins it in its own census test
		// because the statements are unexported there.
	}
	for name, statement := range resets {
		if !strings.Contains(statement, "attempt_count") {
			t.Fatalf("%s does not touch attempt_count, census is stale", name)
		}
		if !strings.Contains(statement, "replay_attempt_baseline") {
			t.Fatalf("%s resets attempt_count without resetting replay_attempt_baseline", name)
		}
	}
}
