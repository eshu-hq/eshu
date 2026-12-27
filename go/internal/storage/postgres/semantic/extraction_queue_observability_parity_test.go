// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semanticstore

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/semanticqueue"
	"github.com/eshu-hq/eshu/go/internal/status/semantic"
)

// TestInlinedSemanticQueueStatusConstantsMatchSource keeps the inlined status
// strings in ReadSemanticExtractionObservability pinned to internal/semanticqueue
// (test-only import; production binaries never import semanticqueue).
func TestInlinedSemanticQueueStatusConstantsMatchSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"pending", semanticExtractionStatusPending, string(semanticqueue.StatusPending)},
		{"claimed", semanticExtractionStatusClaimed, string(semanticqueue.StatusClaimed)},
		{"retrying", semanticExtractionStatusRetrying, string(semanticqueue.StatusRetrying)},
		{"succeeded", semanticExtractionStatusSucceeded, string(semanticqueue.StatusSucceeded)},
		{"dead_letter", semanticExtractionStatusDeadLetter, string(semanticqueue.StatusDeadLetter)},
		{"skipped_unchanged", semanticExtractionStatusSkippedUnchanged, string(semanticqueue.StatusSkippedUnchanged)},
		{"skipped_no_provider", semanticExtractionStatusSkippedNoProvider, string(semanticqueue.StatusSkippedNoProvider)},
		{"skipped_policy", semanticExtractionStatusSkippedPolicy, string(semanticqueue.StatusSkippedPolicy)},
		{"skipped_budget", semanticExtractionStatusSkippedBudget, string(semanticqueue.StatusSkippedBudget)},
		{"unsafe_payload", semanticExtractionStatusUnsafePayload, string(semanticqueue.StatusUnsafePayload)},
		{"provider_unavailable", semanticExtractionStatusProviderUnavailable, string(semanticqueue.StatusProviderUnavailable)},
		{"stale", semanticExtractionStatusStale, string(semanticqueue.StatusStale)},
		{"budget_exhausted", semanticExtractionBudgetStateExhausted, semanticqueue.BudgetStateExhausted},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestApplySemanticExtractionBudgetExhaustedTruthTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		budgetState string
		status      string
		count       int
		want        int
	}{
		{
			name:        "exhausted_state_only",
			budgetState: semanticExtractionBudgetStateExhausted,
			status:      semanticExtractionStatusSucceeded,
			count:       3,
			want:        3,
		},
		{
			name:        "skipped_budget_status_only",
			budgetState: "within_budget",
			status:      semanticExtractionStatusSkippedBudget,
			count:       4,
			want:        4,
		},
		{
			name:        "both_exhausted_and_skipped_budget",
			budgetState: semanticExtractionBudgetStateExhausted,
			status:      semanticExtractionStatusSkippedBudget,
			count:       2,
			want:        2,
		},
		{
			name:        "neither_exhausted_nor_skipped_budget",
			budgetState: "within_budget",
			status:      semanticExtractionStatusSucceeded,
			count:       5,
			want:        0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var snapshot semantic.ExtractionStatus
			applySemanticExtractionBudget(&snapshot, semanticExtractionObservabilityRow{
				budgetState:  tc.budgetState,
				status:       tc.status,
				budgetReason: "daily_limit",
				budgetUnit:   "tokens",
			}, tc.count)
			if snapshot.Budget.Exhausted != tc.want {
				t.Fatalf("Budget.Exhausted = %d, want %d", snapshot.Budget.Exhausted, tc.want)
			}
			if len(snapshot.Budget.DecisionCounts) != 1 || snapshot.Budget.DecisionCounts[0].Count != tc.count {
				t.Fatalf("DecisionCounts = %+v, want 1 entry with count %d", snapshot.Budget.DecisionCounts, tc.count)
			}
		})
	}
}
