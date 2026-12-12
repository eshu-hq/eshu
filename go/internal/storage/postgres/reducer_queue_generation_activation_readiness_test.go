// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestReducerQueueFailDefersGenerationActivationPastAttemptBudget pins the
// #6686 not-yet-active generation deferral as a non-counting readiness miss:
// the exact error Runtime.execute returns (the freshness check's
// GenerationNotYetActiveError wrapped with %w) drives Fail far past
// MaxAttempts, and the row stays 'retrying' in the
// generation_activation_not_ready class instead of dead-lettering.
func TestReducerQueueFailDefersGenerationActivationPastAttemptBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.September, 25, 5, 0, 0, 0, time.UTC)
	database := &atomicParkRecordingDB{}
	queue := ReducerQueue{
		database:      database,
		LeaseOwner:    "reducer-1",
		LeaseDuration: time.Minute,
		RetryDelay:    2 * time.Minute,
		MaxAttempts:   3,
		Now:           func() time.Time { return now },
	}
	intent := reducercontract.Intent{IntentID: "intent-6686", ScopeID: "scope-1", GenerationID: "gen-2", AttemptCount: 42}
	cause := fmt.Errorf("generation freshness check: %w", reducercontract.GenerationNotYetActiveError{
		ScopeID: "scope-1", GenerationID: "gen-2", ActiveGenerationID: "gen-1",
	})

	if err := queue.Fail(context.Background(), intent, cause); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	// #12617: retry UPDATE and wait-row INSERT commit in one transaction
	// (UPDATE first, so the failer takes the fact_work_items lock before
	// the wait row, matching lockAndWake), followed by the separate
	// post-commit satisfaction re-check on the pool (#11228).
	if got, want := len(database.steps), 5; got != want {
		t.Fatalf("statement sequence count = %d (%+v), want %d (begin, tx retry update, tx insert, commit, pool recheck)", got, database.steps, want)
	}
	if database.steps[0].op != "begin" {
		t.Fatalf("step 0 = %+v, want begin", database.steps[0])
	}
	if got := database.steps[1]; got.scope != "tx" || got.op != "query" {
		t.Fatalf("step 1 is not the transactional retry UPDATE: %+v", got)
	}
	// #10876: the deferral parks one wait row naming the generation the
	// projector Ack will activate.
	if got := database.steps[2]; got.scope != "tx" || got.op != "exec" || !strings.Contains(got.query, "INSERT INTO reducer_waiting_items") {
		t.Fatalf("step 2 is not the transactional wait-row park: %+v", got)
	}
	query := database.steps[1].query
	for _, want := range []string{"UPDATE fact_work_items", "status = 'retrying'", "failure_class = $2"} {
		if !strings.Contains(query, want) {
			t.Fatalf("deferred retry query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "dead_letter") {
		t.Fatalf("not-yet-active deferral past the budget must not dead-letter:\n%s", query)
	}
	if got, want := database.steps[1].args[1], reducercontract.GenerationActivationNotReadyFailureClass; got != want {
		t.Fatalf("failure class = %v, want %v", got, want)
	}
	if got := database.steps[3]; got.scope != "tx" || got.op != "commit" {
		t.Fatalf("step 3 is not commit: %+v", got)
	}
	if got := database.steps[4]; got.scope != "pool" || got.op != "query" || got.query != waitingSatisfiedQuery {
		t.Fatalf("step 4 is not the post-commit pool satisfaction re-check: %+v", got)
	}
}

// TestReducerClaimAttemptCountFreezesGenerationActivationClass pins the SQL
// half of the non-counting contract: both claim paths render the
// attempt-count CASE from nonCountingReducerRetryFailureClasses, so a
// retrying generation_activation_not_ready row keeps its attempt_count.
func TestReducerClaimAttemptCountFreezesGenerationActivationClass(t *testing.T) {
	t.Parallel()

	want := "work.failure_class = '" + reducercontract.GenerationActivationNotReadyFailureClass + "'"
	if !strings.Contains(reducerClaimAttemptCountCaseSQL(), want) {
		t.Fatalf("claim attempt-count CASE missing %q:\n%s", want, reducerClaimAttemptCountCaseSQL())
	}
	if !IsNonCountingReducerRetryFailureClass(reducercontract.GenerationActivationNotReadyFailureClass) {
		t.Fatal("generation_activation_not_ready is not enrolled as non-counting")
	}
}
