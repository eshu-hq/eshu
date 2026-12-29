// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestWorkflowControlStoreFailClaimTerminalUsesDensePostgresParameters(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := NewWorkflowControlStore(db)
	now := time.Date(2026, time.May, 25, 14, 0, 0, 0, time.UTC)

	err := store.FailClaimTerminal(context.Background(), workflow.ClaimMutation{
		WorkItemID:     "security-alert-item-1",
		ClaimID:        "security-alert-claim-1",
		FencingToken:   2,
		OwnerID:        "collector-security-alerts-1",
		ObservedAt:     now,
		FailureClass:   "provider_config_invalid",
		FailureMessage: "configured source cannot be collected",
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
		"status = 'failed_terminal'",
		"item.current_fencing_token = $2",
		"item.current_owner_id = $3",
		"item.current_claim_id = $4",
		"item.work_item_id = $5",
		"failure_class = NULLIF($6, '')",
		"failure_message = NULLIF($7, '')",
		"failure_operation = NULLIF($8, '')",
		"failure_status_code = NULLIF($9, 0)",
		"failure_terminal = $10",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("terminal claim query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "$11") {
		t.Fatalf("terminal claim query leaves an unused parameter hole:\n%s", query)
	}
}

func TestWorkflowControlStoreIntegrationFailClaimTerminalRecordsFailureWithoutParameterHole(t *testing.T) {
	db, store := openWorkflowControlIntegrationStore(t)

	ctx := context.Background()
	now := time.Date(2026, time.May, 25, 14, 10, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:       "integration-run-terminal-security-alert",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	mustCreateRun(t, store, ctx, run)
	mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
		WorkItemID:          "integration-item-terminal-security-alert",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorSecurityAlert,
		CollectorInstanceID: "collector-security-alerts-default",
		ScopeID:             "security-alert:repository:fixture",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	})

	item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
		CollectorKind:       scope.CollectorSecurityAlert,
		CollectorInstanceID: "collector-security-alerts-default",
		OwnerID:             "collector-security-alerts-pod",
		ClaimID:             "claim-terminal-security-alert",
	}, now, time.Minute)
	if err != nil {
		t.Fatalf("ClaimNextEligible() error = %v, want nil", err)
	}
	if !found {
		t.Fatal("ClaimNextEligible() found = false, want true")
	}

	failureClass := "provider_config_invalid"
	failureMessage := "configured source cannot be collected"
	if err := store.FailClaimTerminal(ctx, workflow.ClaimMutation{
		WorkItemID:        item.WorkItemID,
		ClaimID:           claim.ClaimID,
		FencingToken:      claim.FencingToken,
		OwnerID:           claim.OwnerID,
		ObservedAt:        now.Add(30 * time.Second),
		FailureClass:      failureClass,
		FailureMessage:    failureMessage,
		FailureOperation:  "search_issues",
		FailureStatusCode: 400,
		FailureTerminal:   true,
	}); err != nil {
		t.Fatalf("FailClaimTerminal() error = %v, want nil", err)
	}

	mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedTerminal, claim.FencingToken)
	mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusFailedTerminal, "", claim.FencingToken)
	mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID, failureClass, failureMessage)
	mustWorkflowStructuredFailure(t, db, item.WorkItemID, claim.ClaimID, "search_issues", 400, true)
}

// TestWorkflowControlStoreIntegrationFailClaimRetryableStampsFallbackTelemetry
// proves the #10472 hot-claim fix: a retryable failure that carries no
// caller telemetry (blank class/message, zero VisibleAt, as the
// sbom-attestation satellite sent) still persists bounded non-empty
// failure telemetry on both rows and parks the item behind a 1s backoff
// floor instead of requeueing it immediately visible. RED on today's code,
// which stores NULL telemetry and visible_at = observed_at (0 ms backoff).
func TestWorkflowControlStoreIntegrationFailClaimRetryableStampsFallbackTelemetry(t *testing.T) {
	db, store := openWorkflowControlIntegrationStore(t)

	ctx := context.Background()
	now := time.Date(2026, time.December, 22, 12, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:       "integration-run-retryable-fallback",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	mustCreateRun(t, store, ctx, run)
	mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
		WorkItemID:          "integration-item-retryable-fallback",
		RunID:               run.RunID,
		CollectorKind:       scope.CollectorSBOMAttestation,
		CollectorInstanceID: "collector-sbom-default",
		ScopeID:             "sbom:repository:fixture",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	})

	item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
		CollectorKind:       scope.CollectorSBOMAttestation,
		CollectorInstanceID: "collector-sbom-default",
		OwnerID:             "collector-sbom-pod",
		ClaimID:             "claim-retryable-fallback",
	}, now, time.Minute)
	if err != nil {
		t.Fatalf("ClaimNextEligible() error = %v, want nil", err)
	}
	if !found {
		t.Fatal("ClaimNextEligible() found = false, want true")
	}

	observedAt := now.Add(30 * time.Second)
	if err := store.FailClaimRetryable(ctx, workflow.ClaimMutation{
		WorkItemID:   item.WorkItemID,
		ClaimID:      claim.ClaimID,
		FencingToken: claim.FencingToken,
		OwnerID:      claim.OwnerID,
		ObservedAt:   observedAt,
	}); err != nil {
		t.Fatalf("FailClaimRetryable() error = %v, want nil", err)
	}

	mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedRetryable, claim.FencingToken)
	mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusPending, "", claim.FencingToken)
	mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID,
		"retryable", "retryable claim failure recorded without caller telemetry")
	mustWorkflowVisibleAt(t, db, item.WorkItemID, observedAt.Add(time.Second))
	mustWorkflowNullStructuredFailure(t, db, item.WorkItemID, claim.ClaimID)
}

// TestWorkflowControlStoreIntegrationFailClaimRetryableRoundTripsCallerTelemetry
// is the positive control for the fallback above: fully populated caller
// telemetry (class, message, operation, status code) and a strictly future
// caller VisibleAt round-trip byte-identical, including a sub-second
// +500ms horizon. GREEN on today's code; it must stay green.
func TestWorkflowControlStoreIntegrationFailClaimRetryableRoundTripsCallerTelemetry(t *testing.T) {
	db, store := openWorkflowControlIntegrationStore(t)

	ctx := context.Background()
	now := time.Date(2026, time.December, 22, 13, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:       "integration-run-retryable-roundtrip",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	mustCreateRun(t, store, ctx, run)
	for _, tc := range []struct {
		name        string
		workItemID  string
		claimID     string
		visibleLead time.Duration
	}{
		{name: "thirty seconds", workItemID: "integration-item-retryable-roundtrip-30s", claimID: "claim-retryable-roundtrip-30s", visibleLead: 30 * time.Second},
		{name: "five hundred milliseconds", workItemID: "integration-item-retryable-roundtrip-500ms", claimID: "claim-retryable-roundtrip-500ms", visibleLead: 500 * time.Millisecond},
	} {
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          tc.workItemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-default",
			ScopeID:             "sbom:repository:" + tc.workItemID,
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-default",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             tc.claimID,
		}, now, time.Minute)
		if err != nil {
			t.Fatalf("%s: ClaimNextEligible() error = %v, want nil", tc.name, err)
		}
		if !found {
			t.Fatalf("%s: ClaimNextEligible() found = false, want true", tc.name)
		}
		observedAt := now.Add(30 * time.Second)
		visibleAt := observedAt.Add(tc.visibleLead)
		if err := store.FailClaimRetryable(ctx, workflow.ClaimMutation{
			WorkItemID:        item.WorkItemID,
			ClaimID:           claim.ClaimID,
			FencingToken:      claim.FencingToken,
			OwnerID:           claim.OwnerID,
			ObservedAt:        observedAt,
			VisibleAt:         visibleAt,
			FailureClass:      "registry_retryable_failure",
			FailureMessage:    "registry throttled the attestation fetch",
			FailureOperation:  "collect_failure",
			FailureStatusCode: 429,
			FailureTerminal:   false,
		}); err != nil {
			t.Fatalf("%s: FailClaimRetryable() error = %v, want nil", tc.name, err)
		}
		mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedRetryable, claim.FencingToken)
		mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusPending, "", claim.FencingToken)
		mustWorkflowFailure(t, db, item.WorkItemID, claim.ClaimID,
			"registry_retryable_failure", "registry throttled the attestation fetch")
		mustWorkflowStructuredFailure(t, db, item.WorkItemID, claim.ClaimID, "collect_failure", 429, false)
		mustWorkflowVisibleAt(t, db, item.WorkItemID, visibleAt)
	}
}

// TestWorkflowControlStoreIntegrationFailClaimRetryableFloorsStaleVisibleAt
// proves a caller VisibleAt at or before ObservedAt yields to the
// attempt-driven backoff floor (#10472): attempt 1 parks the item exactly
// 1s past ObservedAt rather than requeueing it immediately visible. RED on
// today's code, which persists the stale VisibleAt verbatim.
func TestWorkflowControlStoreIntegrationFailClaimRetryableFloorsStaleVisibleAt(t *testing.T) {
	db, store := openWorkflowControlIntegrationStore(t)

	ctx := context.Background()
	now := time.Date(2026, time.December, 22, 14, 0, 0, 0, time.UTC)
	run := workflow.Run{
		RunID:       "integration-run-retryable-stale-visible",
		TriggerKind: workflow.TriggerKindBootstrap,
		Status:      workflow.RunStatusCollectionPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	mustCreateRun(t, store, ctx, run)
	for _, tc := range []struct {
		name       string
		workItemID string
		claimID    string
		visibleAt  func(observed time.Time) time.Time
	}{
		{name: "equal", workItemID: "integration-item-retryable-stale-eq", claimID: "claim-retryable-stale-eq", visibleAt: func(observed time.Time) time.Time {
			return observed
		}},
		{name: "past", workItemID: "integration-item-retryable-stale-past", claimID: "claim-retryable-stale-past", visibleAt: func(observed time.Time) time.Time {
			return observed.Add(-time.Minute)
		}},
	} {
		mustEnqueueWorkItem(t, store, ctx, workflow.WorkItem{
			WorkItemID:          tc.workItemID,
			RunID:               run.RunID,
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-default",
			ScopeID:             "sbom:repository:" + tc.workItemID,
			Status:              workflow.WorkItemStatusPending,
			CreatedAt:           now,
			UpdatedAt:           now,
		})
		item, claim, found, err := store.ClaimNextEligible(ctx, workflow.ClaimSelector{
			CollectorKind:       scope.CollectorSBOMAttestation,
			CollectorInstanceID: "collector-sbom-default",
			OwnerID:             "collector-sbom-pod",
			ClaimID:             tc.claimID,
		}, now, time.Minute)
		if err != nil {
			t.Fatalf("%s: ClaimNextEligible() error = %v, want nil", tc.name, err)
		}
		if !found {
			t.Fatalf("%s: ClaimNextEligible() found = false, want true", tc.name)
		}
		observedAt := now.Add(30 * time.Second)
		if err := store.FailClaimRetryable(ctx, workflow.ClaimMutation{
			WorkItemID:     item.WorkItemID,
			ClaimID:        claim.ClaimID,
			FencingToken:   claim.FencingToken,
			OwnerID:        claim.OwnerID,
			ObservedAt:     observedAt,
			VisibleAt:      tc.visibleAt(observedAt),
			FailureClass:   "registry_retryable_failure",
			FailureMessage: "registry throttled the attestation fetch",
		}); err != nil {
			t.Fatalf("%s: FailClaimRetryable() error = %v, want nil", tc.name, err)
		}
		mustClaimState(t, db, claim.ClaimID, workflow.ClaimStatusFailedRetryable, claim.FencingToken)
		mustWorkItemState(t, db, item.WorkItemID, workflow.WorkItemStatusPending, "", claim.FencingToken)
		mustWorkflowVisibleAt(t, db, item.WorkItemID, observedAt.Add(time.Second))
	}
}

func mustWorkflowFailure(t *testing.T, db *sql.DB, workItemID string, claimID string, wantClass string, wantMessage string) {
	t.Helper()

	var itemClass sql.NullString
	var itemMessage sql.NullString
	if err := db.QueryRowContext(context.Background(), `
SELECT last_failure_class, last_failure_message
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&itemClass, &itemMessage); err != nil {
		t.Fatalf("query workflow work item %q failure metadata error = %v, want nil", workItemID, err)
	}
	if !itemClass.Valid || itemClass.String != wantClass {
		t.Fatalf("work item %q failure_class = %q valid=%v, want %q", workItemID, itemClass.String, itemClass.Valid, wantClass)
	}
	if !itemMessage.Valid || itemMessage.String != wantMessage {
		t.Fatalf("work item %q failure_message = %q valid=%v, want %q", workItemID, itemMessage.String, itemMessage.Valid, wantMessage)
	}

	var claimClass sql.NullString
	var claimMessage sql.NullString
	if err := db.QueryRowContext(context.Background(), `
SELECT failure_class, failure_message
FROM workflow_claims
WHERE claim_id = $1
`, claimID).Scan(&claimClass, &claimMessage); err != nil {
		t.Fatalf("query workflow claim %q failure metadata error = %v, want nil", claimID, err)
	}
	if !claimClass.Valid || claimClass.String != wantClass {
		t.Fatalf("claim %q failure_class = %q valid=%v, want %q", claimID, claimClass.String, claimClass.Valid, wantClass)
	}
	if !claimMessage.Valid || claimMessage.String != wantMessage {
		t.Fatalf("claim %q failure_message = %q valid=%v, want %q", claimID, claimMessage.String, claimMessage.Valid, wantMessage)
	}
}

// mustWorkflowStructuredFailure asserts the #7926 bounded classification
// round-trip: the operation token, HTTP status, and terminal flag written by
// FailClaimTerminal must read back from both the work item and the claim row.
func mustWorkflowStructuredFailure(
	t *testing.T,
	db *sql.DB,
	workItemID string,
	claimID string,
	wantOperation string,
	wantStatus int,
	wantTerminal bool,
) {
	t.Helper()

	var itemOperation sql.NullString
	var itemStatus sql.NullInt64
	var itemTerminal sql.NullBool
	if err := db.QueryRowContext(context.Background(), `
SELECT last_failure_operation, last_failure_status_code, last_failure_terminal
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&itemOperation, &itemStatus, &itemTerminal); err != nil {
		t.Fatalf("query work item %q structured failure error = %v, want nil", workItemID, err)
	}
	if !itemOperation.Valid || itemOperation.String != wantOperation {
		t.Fatalf("work item %q failure_operation = %q valid=%v, want %q", workItemID, itemOperation.String, itemOperation.Valid, wantOperation)
	}
	if !itemStatus.Valid || itemStatus.Int64 != int64(wantStatus) {
		t.Fatalf("work item %q failure_status = %d valid=%v, want %d", workItemID, itemStatus.Int64, itemStatus.Valid, wantStatus)
	}
	if !itemTerminal.Valid || itemTerminal.Bool != wantTerminal {
		t.Fatalf("work item %q failure_terminal = %v valid=%v, want %v", workItemID, itemTerminal.Bool, itemTerminal.Valid, wantTerminal)
	}

	var claimOperation sql.NullString
	var claimStatus sql.NullInt64
	var claimTerminal sql.NullBool
	if err := db.QueryRowContext(context.Background(), `
SELECT failure_operation, failure_status_code, failure_terminal
FROM workflow_claims
WHERE claim_id = $1
`, claimID).Scan(&claimOperation, &claimStatus, &claimTerminal); err != nil {
		t.Fatalf("query claim %q structured failure error = %v, want nil", claimID, err)
	}
	if !claimOperation.Valid || claimOperation.String != wantOperation {
		t.Fatalf("claim %q failure_operation = %q valid=%v, want %q", claimID, claimOperation.String, claimOperation.Valid, wantOperation)
	}
	if !claimStatus.Valid || claimStatus.Int64 != int64(wantStatus) {
		t.Fatalf("claim %q failure_status = %d valid=%v, want %d", claimID, claimStatus.Int64, claimStatus.Valid, wantStatus)
	}
	if !claimTerminal.Valid || claimTerminal.Bool != wantTerminal {
		t.Fatalf("claim %q failure_terminal = %v valid=%v, want %v", claimID, claimTerminal.Bool, claimTerminal.Valid, wantTerminal)
	}
}

// mustWorkflowVisibleAt asserts the exact requeue horizon a retryable
// failure persisted on the work item.
func mustWorkflowVisibleAt(t *testing.T, db *sql.DB, workItemID string, want time.Time) {
	t.Helper()

	var got time.Time
	if err := db.QueryRowContext(context.Background(), `
SELECT visible_at
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&got); err != nil {
		t.Fatalf("query work item %q visible_at error = %v, want nil", workItemID, err)
	}
	if !got.Equal(want) {
		t.Fatalf("work item %q visible_at = %v, want %v", workItemID, got, want)
	}
}

// mustWorkflowNullStructuredFailure asserts the #10472 fallback scope: the
// store stamps only the class and message fallbacks, while a blank caller
// operation and status code keep the legacy NULL round-trip and the terminal
// flag round-trips false on both rows.
func mustWorkflowNullStructuredFailure(t *testing.T, db *sql.DB, workItemID string, claimID string) {
	t.Helper()

	var itemOperation sql.NullString
	var itemStatus sql.NullInt64
	var itemTerminal sql.NullBool
	if err := db.QueryRowContext(context.Background(), `
SELECT last_failure_operation, last_failure_status_code, last_failure_terminal
FROM workflow_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&itemOperation, &itemStatus, &itemTerminal); err != nil {
		t.Fatalf("query work item %q structured failure error = %v, want nil", workItemID, err)
	}
	if itemOperation.Valid || itemStatus.Valid || !itemTerminal.Valid || itemTerminal.Bool {
		t.Fatalf("work item %q structured failure = (%q valid=%v, %d valid=%v, %v valid=%v), want (NULL, NULL, false)",
			workItemID, itemOperation.String, itemOperation.Valid, itemStatus.Int64, itemStatus.Valid, itemTerminal.Bool, itemTerminal.Valid)
	}

	var claimOperation sql.NullString
	var claimStatus sql.NullInt64
	var claimTerminal sql.NullBool
	if err := db.QueryRowContext(context.Background(), `
SELECT failure_operation, failure_status_code, failure_terminal
FROM workflow_claims
WHERE claim_id = $1
`, claimID).Scan(&claimOperation, &claimStatus, &claimTerminal); err != nil {
		t.Fatalf("query claim %q structured failure error = %v, want nil", claimID, err)
	}
	if claimOperation.Valid || claimStatus.Valid || !claimTerminal.Valid || claimTerminal.Bool {
		t.Fatalf("claim %q structured failure = (%q valid=%v, %d valid=%v, %v valid=%v), want (NULL, NULL, false)",
			claimID, claimOperation.String, claimOperation.Valid, claimStatus.Int64, claimStatus.Valid, claimTerminal.Bool, claimTerminal.Valid)
	}
}
