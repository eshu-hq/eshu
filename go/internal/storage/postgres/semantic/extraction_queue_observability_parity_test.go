// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semanticstore

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/status/semantic"
)

// TestInlinedSemanticQueueStatusConstantsMatchSource keeps the inlined status
// strings in ReadSemanticExtractionObservability pinned to the stored
// semantic-extraction job status vocabulary. The literals are the durable
// values persisted in semantic_extraction_jobs; the dormant semanticqueue
// package that once declared them in Go was removed.
func TestInlinedSemanticQueueStatusConstantsMatchSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"pending", semanticExtractionStatusPending, "pending"},
		{"claimed", semanticExtractionStatusClaimed, "claimed"},
		{"retrying", semanticExtractionStatusRetrying, "retrying"},
		{"succeeded", semanticExtractionStatusSucceeded, "succeeded"},
		{"dead_letter", semanticExtractionStatusDeadLetter, "dead_letter"},
		{"skipped_unchanged", semanticExtractionStatusSkippedUnchanged, "skipped_unchanged"},
		{"skipped_no_provider", semanticExtractionStatusSkippedNoProvider, "skipped_no_provider"},
		{"skipped_policy", semanticExtractionStatusSkippedPolicy, "skipped_policy"},
		{"skipped_budget", semanticExtractionStatusSkippedBudget, "skipped_budget"},
		{"unsafe_payload", semanticExtractionStatusUnsafePayload, "unsafe_payload"},
		{"provider_unavailable", semanticExtractionStatusProviderUnavailable, "provider_unavailable"},
		{"stale", semanticExtractionStatusStale, "stale"},
		{"budget_exhausted", semanticExtractionBudgetStateExhausted, "exhausted"},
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
