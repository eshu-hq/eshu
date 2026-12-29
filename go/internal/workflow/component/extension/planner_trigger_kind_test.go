// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extension

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestPlanComponentExtensionWorkWebhookTriggerKind proves a freshness-routed
// request (#12470) plans a webhook run whose run ID names the trigger kind, so
// it can never share a run with the scheduled claim for the same activation.
func TestPlanComponentExtensionWorkWebhookTriggerKind(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.June, 20, 9, 0, 0, 0, time.UTC)
	instance := validComponentExtensionInstance(observedAt)
	scheduled, _, err := WorkPlanner{}.PlanComponentExtensionWork(context.Background(), PlanRequest{
		Instance:   instance,
		ObservedAt: observedAt,
		PlanKey:    "freshness-20260620T090000Z",
	})
	if err != nil {
		t.Fatalf("scheduled PlanComponentExtensionWork() error = %v, want nil", err)
	}
	triggered, items, err := WorkPlanner{}.PlanComponentExtensionWork(context.Background(), PlanRequest{
		Instance:    instance,
		ObservedAt:  observedAt,
		PlanKey:     "freshness-20260620T090000Z",
		TriggerKind: workflow.TriggerKindWebhook,
	})
	if err != nil {
		t.Fatalf("webhook PlanComponentExtensionWork() error = %v, want nil", err)
	}
	if triggered.TriggerKind != workflow.TriggerKindWebhook {
		t.Fatalf("TriggerKind = %q, want %q", triggered.TriggerKind, workflow.TriggerKindWebhook)
	}
	if !strings.Contains(triggered.RunID, ":webhook:") {
		t.Fatalf("RunID = %q, want the webhook trigger kind in it", triggered.RunID)
	}
	if triggered.RunID == scheduled.RunID {
		t.Fatalf("webhook RunID = scheduled RunID %q, want distinct runs", triggered.RunID)
	}
	if len(items) != 1 || items[0].RunID != triggered.RunID {
		t.Fatalf("items = %#v, want one item on run %q", items, triggered.RunID)
	}
}

// TestPlanComponentExtensionWorkRejectsUnsupportedTriggerKind proves only the
// schedule default and webhook are accepted: replay and bootstrap are owned by
// other paths, and an unknown value must not mint a run.
func TestPlanComponentExtensionWorkRejectsUnsupportedTriggerKind(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.June, 20, 9, 0, 0, 0, time.UTC)
	for _, kind := range []workflow.TriggerKind{
		workflow.TriggerKindReplay,
		workflow.TriggerKindBootstrap,
		workflow.TriggerKindSchedule,
		"bogus",
	} {
		_, _, err := WorkPlanner{}.PlanComponentExtensionWork(context.Background(), PlanRequest{
			Instance:    validComponentExtensionInstance(observedAt),
			ObservedAt:  observedAt,
			PlanKey:     "freshness-20260620T090000Z",
			TriggerKind: kind,
		})
		if err == nil {
			t.Fatalf("PlanComponentExtensionWork(TriggerKind=%q) error = nil, want rejection", kind)
		}
	}
}
