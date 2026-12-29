// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestWorkflowControlStoreFailClaimTerminalPersistsStructuredClassification
// proves the #7926 persistence round-trip: a terminal claim mutation carrying
// bounded operation, status code, failure class, and terminal flag must bind
// every field to the terminal-fail statement, so a later 400 stays
// distinguishable from any other terminal failure in the database.
func TestWorkflowControlStoreFailClaimTerminalPersistsStructuredClassification(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.October, 16, 12, 0, 0, 0, time.UTC)

	err := store.FailClaimTerminal(context.Background(), workflow.ClaimMutation{
		WorkItemID:        "jira-item-1",
		ClaimID:           "jira-claim-1",
		FencingToken:      2,
		OwnerID:           "collector-jira-1",
		ObservedAt:        now,
		FailureClass:      "terminal",
		FailureMessage:    "jira provider failure: terminal",
		FailureOperation:  "collect_failure",
		FailureStatusCode: 400,
		FailureTerminal:   true,
	})
	if err != nil {
		t.Fatalf("FailClaimTerminal() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if got, want := len(db.Execs[0].Args), 10; got != want {
		t.Fatalf("terminal mutation arg count = %d, want %d", got, want)
	}
	query := db.Execs[0].Query
	for _, want := range []string{
		"failure_operation = NULLIF($8, '')",
		"failure_status_code = NULLIF($9, 0)",
		"failure_terminal = $10",
		"last_failure_operation = NULLIF($8, '')",
		"last_failure_status_code = NULLIF($9, 0)",
		"last_failure_terminal = $10",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("terminal claim query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "$11") {
		t.Fatalf("terminal claim query leaves an unused parameter hole:\n%s", query)
	}
	args := db.Execs[0].Args
	if got, want := args[7], "collect_failure"; got != want {
		t.Fatalf("failure_operation arg = %v, want %q", got, want)
	}
	if got, want := args[8], 400; got != want {
		t.Fatalf("failure_status_code arg = %v, want %d", got, want)
	}
	if got, want := args[9], true; got != want {
		t.Fatalf("failure_terminal arg = %v, want %v", got, want)
	}
}

// TestWorkflowControlStoreFailClaimRetryablePersistsStructuredClassification
// pins the retryable side: the same structured fields bind without a
// parameter hole and the terminal flag stays false.
func TestWorkflowControlStoreFailClaimRetryablePersistsStructuredClassification(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.October, 16, 12, 10, 0, 0, time.UTC)

	err := store.FailClaimRetryable(context.Background(), workflow.ClaimMutation{
		WorkItemID:        "jira-item-1",
		ClaimID:           "jira-claim-1",
		FencingToken:      2,
		OwnerID:           "collector-jira-1",
		ObservedAt:        now,
		VisibleAt:         now.Add(time.Minute),
		FailureClass:      "rate_limited",
		FailureMessage:    "jira provider failure: rate_limited",
		FailureOperation:  "collect_failure",
		FailureStatusCode: 429,
		FailureTerminal:   false,
	})
	if err != nil {
		t.Fatalf("FailClaimRetryable() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	// $1 observed, $2 visible, $3 fencing, $4 owner, $5 claim, $6 item,
	// $7 class, $8 message, $9 operation, $10 status code, $11 terminal,
	// $12 attempt budget, $13 escalation class, $14 fallback class,
	// $15 fallback message (#10472).
	if got, want := len(db.Execs[0].Args), 15; got != want {
		t.Fatalf("retryable mutation arg count = %d, want %d", got, want)
	}
	query := db.Execs[0].Query
	for _, want := range []string{
		"failure_operation = NULLIF($9, '')",
		"failure_status_code = NULLIF($10, 0)",
		"failure_terminal = $11",
		"last_failure_operation = NULLIF($9, '')",
		"last_failure_status_code = NULLIF($10, 0)",
		"last_failure_terminal = CASE WHEN candidate.work_attempt_count >= $12 THEN TRUE ELSE $11 END",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("retryable claim query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "$16") {
		t.Fatalf("retryable claim query leaves an unused parameter hole:\n%s", query)
	}
}

// TestWorkflowControlStoreFailClaimRetryableCarriesAttemptBudgetGuard proves
// the #10472 statement shape: the candidate exposes the work attempt count,
// the requeue/dead-letter split keys on the bound budget parameter, blank
// caller telemetry falls back to bounded $14/$15 values on the requeue leg,
// and the dead-letter leg stamps the terminal class with failure_terminal.
// RED on today's code, which requeues with no cap and persists blanks NULL.
func TestWorkflowControlStoreFailClaimRetryableCarriesAttemptBudgetGuard(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)

	err := store.FailClaimRetryable(context.Background(), workflow.ClaimMutation{
		WorkItemID:     "sbom-item-1",
		ClaimID:        "sbom-claim-1",
		FencingToken:   2,
		OwnerID:        "collector-sbom-1",
		ObservedAt:     now,
		FailureClass:   "registry_retryable_failure",
		FailureMessage: "registry throttled the attestation fetch",
	})
	if err != nil {
		t.Fatalf("FailClaimRetryable() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	query := db.Execs[0].Query
	for _, want := range []string{
		"item.attempt_count AS work_attempt_count",
		"requeue_candidate",
		"deadletter_candidate",
		"work_attempt_count < $12",
		"work_attempt_count >= $12",
		"COALESCE(NULLIF(BTRIM($7), ''), $14)",
		"COALESCE(NULLIF(BTRIM($8), ''), $15)",
		"failure_class = $13",
		"failure_terminal = TRUE",
		"last_failure_terminal = CASE WHEN candidate.work_attempt_count >= $12 THEN TRUE ELSE $11 END",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("retryable claim query missing %q (attempt-budget guard):\n%s", want, query)
		}
	}
	args := db.Execs[0].Args
	if got, want := len(args), 15; got != want {
		t.Fatalf("retryable mutation arg count = %d, want %d", got, want)
	}
	if got, want := args[11], workflow.DefaultClaimMaxAttempts(); got != want {
		t.Fatalf("attempt budget arg = %v, want DefaultClaimMaxAttempts() = %d", got, want)
	}
	if got, want := args[12], workflow.FailureClassAttemptBudgetExhausted; got != want {
		t.Fatalf("escalation class arg = %v, want %q", got, want)
	}
	if got, want := args[13], "retryable"; got != want {
		t.Fatalf("fallback class arg = %v, want %q", got, want)
	}
	fallbackMessage, ok := args[14].(string)
	if !ok || fallbackMessage == "" {
		t.Fatalf("fallback message arg = %v, want a non-empty bounded diagnostic", args[14])
	}
}

// TestWorkflowControlStoreFailClaimRetryableHonorsClaimMaxAttemptsOverride
// pins the store-level budget override: a positive ClaimMaxAttempts binds
// $12, while a non-positive value keeps the shared default.
func TestWorkflowControlStoreFailClaimRetryableHonorsClaimMaxAttemptsOverride(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 22, 12, 30, 0, 0, time.UTC)
	mutation := workflow.ClaimMutation{
		WorkItemID:     "sbom-item-1",
		ClaimID:        "sbom-claim-1",
		FencingToken:   2,
		OwnerID:        "collector-sbom-1",
		ObservedAt:     now,
		FailureClass:   "registry_retryable_failure",
		FailureMessage: "registry throttled the attestation fetch",
	}
	for _, tc := range []struct {
		name      string
		override  int
		wantBound int
	}{
		{name: "override binds", override: 3, wantBound: 3},
		{name: "zero keeps default", override: 0, wantBound: workflow.DefaultClaimMaxAttempts()},
		{name: "negative keeps default", override: -2, wantBound: workflow.DefaultClaimMaxAttempts()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fake.ExecQueryer{}
			store := NewWorkflowControlStore(db)
			store.ClaimMaxAttempts = tc.override
			if err := store.FailClaimRetryable(context.Background(), mutation); err != nil {
				t.Fatalf("FailClaimRetryable() error = %v, want nil", err)
			}
			if got, want := len(db.Execs), 1; got != want {
				t.Fatalf("exec count = %d, want %d", got, want)
			}
			if got := db.Execs[0].Args[11]; got != tc.wantBound {
				t.Fatalf("attempt budget arg = %v, want %d", got, tc.wantBound)
			}
		})
	}
}

// TestWorkflowControlStoreFailClaimRetryableFloorsStaleVisibleAt proves the
// #10472 backoff floor shape: a caller VisibleAt at or before ObservedAt
// yields to an attempt-driven exponential delay capped at an hour, while a
// strictly future caller VisibleAt passes through untouched. RED on today's
// code, which persists $2 verbatim (zero VisibleAt defaults to ObservedAt
// for a 0 ms hot loop).
func TestWorkflowControlStoreFailClaimRetryableFloorsStaleVisibleAt(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.December, 22, 13, 0, 0, 0, time.UTC)

	err := store.FailClaimRetryable(context.Background(), workflow.ClaimMutation{
		WorkItemID:     "sbom-item-1",
		ClaimID:        "sbom-claim-1",
		FencingToken:   2,
		OwnerID:        "collector-sbom-1",
		ObservedAt:     now,
		FailureClass:   "registry_retryable_failure",
		FailureMessage: "registry throttled the attestation fetch",
	})
	if err != nil {
		t.Fatalf("FailClaimRetryable() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	query := db.Execs[0].Query
	for _, want := range []string{
		"WHEN $2 > $1 THEN $2",
		"make_interval(secs => LEAST(3600, 1 << LEAST(GREATEST(candidate.work_attempt_count, 1) - 1, 30)))",
		"WHEN candidate.work_attempt_count >= $12 THEN item.visible_at",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("retryable claim query missing %q (backoff floor):\n%s", want, query)
		}
	}
	if strings.Contains(query, "visible_at = $2") {
		t.Fatalf("retryable claim query still persists the caller VisibleAt verbatim:\n%s", query)
	}
}
