// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestWorkflowControlStoreIntegrationFailClaimRetryableEdgesAndContention
// verifies #10472 edge semantics on live PostgreSQL: whitespace-only telemetry
// falls back cleanly, attempt 13 caps backoff at 3600s, attempt-budget
// escalation overrides FailureClass to attempt_budget_exhausted while
// preserving caller message/operation/status_code, replaying a store-escalated
// FailClaimRetryable returns ErrWorkflowClaimRejected, and concurrent
// attempt-cap escalation races converge cleanly.
func TestWorkflowControlStoreIntegrationFailClaimRetryableEdgesAndContention(t *testing.T) {
	db, store := openWorkflowControlIntegrationStore(t)
	ctx := context.Background()
	now := time.Date(2026, time.December, 22, 16, 0, 0, 0, time.UTC)

	run := workflow.Run{
		RunID:       "integration-run-fail-edges",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	mustCreateRun(t, store, ctx, run)

	t.Run("whitespace telemetry falls back and 1h cap holds at attempt 13", func(t *testing.T) {
		itemID := "integration-item-ws-cap"
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          itemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-cap",
			ScopeID:             "sbom:repository:cap",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		// Seed attempt_count=12 so next ClaimNextEligible lands at attempt 13 (2^12=4096s -> 3600s cap).
		if _, err := db.ExecContext(ctx, `UPDATE workflow_work_items SET attempt_count = 12 WHERE work_item_id = $1`, itemID); err != nil {
			t.Fatalf("seed attempt_count=12: %v", err)
		}
		capStore := NewWorkflowControlStore(SQLDB{DB: db})
		capStore.ClaimMaxAttempts = 15

		item, claim, found, err := capStore.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-cap",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             "claim-ws-cap-13",
		}, now, time.Minute)
		if err != nil || !found || item.AttemptCount != 13 {
			t.Fatalf("ClaimNextEligible() = (attempt=%d, found=%v, err=%v), want attempt=13 found=true", item.AttemptCount, found, err)
		}
		observed := now.Add(time.Second)
		if err := capStore.FailClaimRetryable(ctx, workflow.ClaimMutation{
			WorkItemID:     item.WorkItemID,
			ClaimID:        claim.ClaimID,
			FencingToken:   claim.FencingToken,
			OwnerID:        claim.OwnerID,
			ObservedAt:     observed,
			FailureClass:   "   \t  ",
			FailureMessage: "   ",
		}); err != nil {
			t.Fatalf("FailClaimRetryable() error = %v", err)
		}
		mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID, "retryable", failRetryableFallbackMessage)
		mustWorkflowVisibleAt(t, db, item.WorkItemID, observed.Add(time.Hour))
	})

	t.Run("attempt 10 preserves caller message/op/status and replay rejects", func(t *testing.T) {
		itemID := "integration-item-budget-telemetry"
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          itemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-tel",
			ScopeID:             "sbom:repository:tel",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		if _, err := db.ExecContext(ctx, `UPDATE workflow_work_items SET attempt_count = $1 WHERE work_item_id = $2`,
			workflow.DefaultClaimMaxAttempts()-1, itemID); err != nil {
			t.Fatalf("seed attempt_count=9: %v", err)
		}
		item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-tel",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             "claim-budget-tel-10",
		}, now, time.Minute)
		if err != nil || !found || item.AttemptCount != workflow.DefaultClaimMaxAttempts() {
			t.Fatalf("ClaimNextEligible() = (attempt=%d, found=%v, err=%v)", item.AttemptCount, found, err)
		}
		mut := workflow.ClaimMutation{
			WorkItemID:        item.WorkItemID,
			ClaimID:           claim.ClaimID,
			FencingToken:      claim.FencingToken,
			OwnerID:           claim.OwnerID,
			ObservedAt:        now.Add(2 * time.Second),
			FailureClass:      "registry_retryable_failure",
			FailureMessage:    "upstream 503 during attestation fetch",
			FailureOperation:  "fetch_attestation",
			FailureStatusCode: 503,
			FailureTerminal:   false,
		}
		if err := store.FailClaimRetryable(ctx, mut); err != nil {
			t.Fatalf("FailClaimRetryable() error = %v", err)
		}
		mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedTerminal, claim.FencingToken)
		mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusFailedTerminal, "", claim.FencingToken)
		mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID,
			workflow.FailureClassAttemptBudgetExhausted, "upstream 503 during attestation fetch")
		mustWorkflowStructuredFailure(t, db, item.WorkItemID, claim.ClaimID, "fetch_attestation", 503, true)

		// Replaying FailClaimRetryable after store-side escalation rejects because the epoch is failed_terminal.
		if replayErr := store.FailClaimRetryable(ctx, mut); !errors.Is(replayErr, ErrWorkflowClaimRejected) {
			t.Fatalf("replay after escalation error = %v, want ErrWorkflowClaimRejected", replayErr)
		}
	})

	t.Run("concurrent attempt 10 escalation races converge cleanly", func(t *testing.T) {
		itemID := "integration-item-budget-race"
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          itemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-race",
			ScopeID:             "sbom:repository:race",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		if _, err := db.ExecContext(ctx, `UPDATE workflow_work_items SET attempt_count = $1 WHERE work_item_id = $2`,
			workflow.DefaultClaimMaxAttempts()-1, itemID); err != nil {
			t.Fatalf("seed attempt_count=9: %v", err)
		}
		item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-race",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             "claim-budget-race-10",
		}, now, time.Minute)
		if err != nil || !found {
			t.Fatalf("ClaimNextEligible() = (found=%v, err=%v)", found, err)
		}

		const racers = 4
		errs := make([]error, racers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range racers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				errs[idx] = store.FailClaimRetryable(ctx, workflow.ClaimMutation{
					WorkItemID:   item.WorkItemID,
					ClaimID:      claim.ClaimID,
					FencingToken: claim.FencingToken,
					OwnerID:      claim.OwnerID,
					ObservedAt:   now.Add(3 * time.Second),
				})
			}(i)
		}
		close(start)
		wg.Wait()

		var okCount, rejectedCount int
		for i, e := range errs {
			switch {
			case e == nil:
				okCount++
			case errors.Is(e, ErrWorkflowClaimRejected):
				rejectedCount++
			default:
				t.Fatalf("racer %d unexpected error: %v", i, e)
			}
		}
		if okCount != 1 || rejectedCount != racers-1 {
			t.Fatalf("race outcomes: ok=%d rejected=%d, want 1 and %d", okCount, rejectedCount, racers-1)
		}
		mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedTerminal, claim.FencingToken)
		mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusFailedTerminal, "", claim.FencingToken)
	})

	t.Run("explain analyze buffers on active claim updates row cleanly", func(t *testing.T) {
		itemID := "integration-item-explain"
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          itemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-explain",
			ScopeID:             "sbom:repository:explain",
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-explain",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             "claim-explain-1",
		}, now, time.Minute)
		if err != nil || !found {
			t.Fatalf("ClaimNextEligible() = (found=%v, err=%v), want true nil", found, err)
		}
		observed := now.Add(4 * time.Second)
		planRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+failWorkflowClaimRetryableQuery,
			observed, observed, claim.FencingToken, claim.OwnerID,
			claim.ClaimID, item.WorkItemID, "", "", "", 0, false,
			workflow.DefaultClaimMaxAttempts(), workflow.FailureClassAttemptBudgetExhausted,
			failRetryableFallbackClass, failRetryableFallbackMessage)
		if err != nil {
			t.Fatalf("EXPLAIN failWorkflowClaimRetryableQuery: %v", err)
		}
		defer func() { _ = planRows.Close() }()
		var lines []string
		for planRows.Next() {
			var line string
			if err := planRows.Scan(&line); err != nil {
				t.Fatalf("scan explain line: %v", err)
			}
			lines = append(lines, line)
		}
		if err := planRows.Err(); err != nil {
			t.Fatalf("explain rows err: %v", err)
		}
		plan := strings.Join(lines, "\n")
		if len(lines) == 0 || !strings.Contains(plan, "rows=1") {
			t.Fatalf("unexpected EXPLAIN output (want matching row update):\n%s", plan)
		}
		mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedRetryable, claim.FencingToken)
		mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusPending, "", claim.FencingToken)
		mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID, "retryable", failRetryableFallbackMessage)
		mustWorkflowVisibleAt(t, db, item.WorkItemID, observed.Add(time.Second))
		t.Logf("EXPLAIN failWorkflowClaimRetryableQuery (%d lines):\n%s", len(lines), plan)
	})
}
