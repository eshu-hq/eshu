// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

func TestSemanticExtractionStatusCapsUnboundedLists(t *testing.T) {
	t.Parallel()

	over := semanticExtractionListLimit + 25
	var (
		profiles []semantic.ProviderProfileStatus
		named    []shared.NamedCount
		profCnts []semantic.ExtractionProviderProfileQueueCount
		budget   []semantic.ExtractionBudgetDecisionCount
	)
	for i := 0; i < over; i++ {
		profiles = append(profiles, semantic.ProviderProfileStatus{
			ProfileID:    fmt.Sprintf("profile-%04d", i),
			ProviderKind: "deepseek",
			State:        semantic.ProviderProfileConfigured,
		})
		// Counts rise with i so the highest-count rows sort last by name.
		named = append(named, shared.NamedCount{Name: fmt.Sprintf("name-%04d", i), Count: i + 1})
		profCnts = append(profCnts, semantic.ExtractionProviderProfileQueueCount{
			ProviderKind:      "deepseek",
			ProviderProfileID: fmt.Sprintf("profile-%04d", i),
			Count:             i + 1,
		})
		budget = append(budget, semantic.ExtractionBudgetDecisionCount{
			State: "ok", Reason: fmt.Sprintf("reason-%04d", i), BudgetUnit: "tokens", Count: i + 1,
		})
	}
	got := semanticExtractionStatusToMap(semantic.ExtractionStatus{
		ProviderProfiles: profiles,
		Queue: semantic.ExtractionQueueSnapshot{
			Total:                 over,
			SourceClassCounts:     named,
			FailureClassCounts:    named,
			ProviderProfileCounts: profCnts,
		},
		Budget: semantic.ExtractionBudgetSnapshot{DecisionCounts: budget},
		Audit:  semantic.ExtractionAuditSnapshot{ActorClassCounts: named},
	})

	assertLen := func(label string, value any) {
		t.Helper()
		rows, ok := value.([]map[string]any)
		if !ok {
			t.Fatalf("%s type = %T, want []map[string]any", label, value)
		}
		if len(rows) != semanticExtractionListLimit {
			t.Fatalf("len(%s) = %d, want %d", label, len(rows), semanticExtractionListLimit)
		}
	}
	queue := got["queue"].(map[string]any)
	budgetOut := got["budget"].(map[string]any)
	audit := got["audit"].(map[string]any)

	assertLen("provider_profiles", got["provider_profiles"])
	assertLen("queue.source_class_counts", queue["source_class_counts"])
	assertLen("queue.failure_class_counts", queue["failure_class_counts"])
	assertLen("queue.provider_profile_counts", queue["provider_profile_counts"])
	assertLen("budget.decision_counts", budgetOut["decision_counts"])
	assertLen("audit.actor_class_counts", audit["actor_class_counts"])

	for label, flag := range map[string]any{
		"provider_profiles_truncated":             got["provider_profiles_truncated"],
		"queue.source_class_counts_truncated":     queue["source_class_counts_truncated"],
		"queue.failure_class_counts_truncated":    queue["failure_class_counts_truncated"],
		"queue.provider_profile_counts_truncated": queue["provider_profile_counts_truncated"],
		"budget.decision_counts_truncated":        budgetOut["decision_counts_truncated"],
		"audit.actor_class_counts_truncated":      audit["actor_class_counts_truncated"],
	} {
		if flag != true {
			t.Fatalf("%s = %#v, want true", label, flag)
		}
	}

	// Highest counts survive, still in name order.
	rows := queue["source_class_counts"].([]map[string]any)
	if first := rows[0]["name"]; first != "name-0025" {
		t.Fatalf("first kept source_class = %v, want name-0025 (top-%d by count)", first, semanticExtractionListLimit)
	}
	if last := rows[len(rows)-1]["name"]; last != fmt.Sprintf("name-%04d", over-1) {
		t.Fatalf("last kept source_class = %v", last)
	}
}

func TestSemanticExtractionStatusBelowCapHasNoTruncationFlags(t *testing.T) {
	t.Parallel()

	got := semanticExtractionStatusToMap(semantic.ExtractionStatus{
		Queue: semantic.ExtractionQueueSnapshot{
			Total:             2,
			SourceClassCounts: []shared.NamedCount{{Name: "documentation", Count: 2}},
		},
	})
	queue := got["queue"].(map[string]any)
	if _, ok := queue["source_class_counts_truncated"]; ok {
		t.Fatalf("source_class_counts_truncated present below cap: %#v", queue)
	}
	if _, ok := got["provider_profiles_truncated"]; ok {
		t.Fatalf("provider_profiles_truncated present below cap")
	}
}
