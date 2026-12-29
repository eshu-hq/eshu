// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func awsDeltaTrigger(id string, resourceID string, action DeltaAction, observedAt time.Time) Trigger {
	return Trigger{
		EventID:      id,
		Kind:         EventKindConfigChange,
		AccountID:    "123456789012",
		Region:       "us-east-1",
		ServiceKind:  "lambda",
		ResourceType: "AWS::Lambda::Function",
		ResourceID:   resourceID,
		ResourceARN:  "arn:aws:lambda:us-east-1:123456789012:function:" + resourceID,
		DeltaAction:  action,
		ChangeMarker: "marker-" + id,
		ObservedAt:   observedAt,
	}
}

func TestCoalesceResourceDeltasDedupesAndPicksNewestObservedAt(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Second)
	t3 := t2.Add(30 * time.Second)

	triggers := []Trigger{
		awsDeltaTrigger("evt-1", "fn-b", DeltaActionUpsert, t1),
		awsDeltaTrigger("evt-2", "fn-a", DeltaActionUpsert, t2),
		awsDeltaTrigger("evt-3", "fn-b", DeltaActionDelete, t3),
		// Out-of-order older event for fn-a must not overwrite t2.
		awsDeltaTrigger("evt-4", "fn-a", DeltaActionDelete, t1),
		// Idempotent duplicate at identical timestamp and same action is allowed.
		awsDeltaTrigger("evt-5", "fn-a", DeltaActionUpsert, t2),
	}

	batch, err := CoalesceResourceDeltas(triggers)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas() error = %v, want nil", err)
	}
	if batch.RequiresFullSliceScan {
		t.Fatalf("RequiresFullSliceScan = true (reason=%q), want false", batch.FullScanReason)
	}
	if batch.Mode != ReconciliationModeResourceDelta {
		t.Fatalf("Mode = %q, want %q", batch.Mode, ReconciliationModeResourceDelta)
	}
	if batch.FreshnessKey != "123456789012:us-east-1:lambda" {
		t.Fatalf("FreshnessKey = %q, want 123456789012:us-east-1:lambda", batch.FreshnessKey)
	}
	if batch.TriggerCount != len(triggers) {
		t.Fatalf("TriggerCount = %d, want %d", batch.TriggerCount, len(triggers))
	}
	if !batch.LatestObservedAt.Equal(t3) {
		t.Fatalf("LatestObservedAt = %s, want %s", batch.LatestObservedAt, t3)
	}
	if len(batch.Hints) != 2 {
		t.Fatalf("len(Hints) = %d, want 2", len(batch.Hints))
	}
	if batch.Hints[0].ResourceID != "fn-a" || batch.Hints[0].Action != DeltaActionUpsert || !batch.Hints[0].ObservedAt.Equal(t2) {
		t.Fatalf("Hints[0] = %+v, want fn-a upsert at %s", batch.Hints[0], t2)
	}
	if batch.Hints[1].ResourceID != "fn-b" || batch.Hints[1].Action != DeltaActionDelete || !batch.Hints[1].ObservedAt.Equal(t3) {
		t.Fatalf("Hints[1] = %+v, want fn-b delete at %s", batch.Hints[1], t3)
	}
}

func TestCoalesceResourceDeltasRejectsEmptyInvalidAndMixedFreshnessKeys(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)

	if _, err := CoalesceResourceDeltas(nil); err == nil {
		t.Fatal("CoalesceResourceDeltas(nil) error = nil, want error")
	}

	otherSlice := awsDeltaTrigger("evt-2", "fn-2", DeltaActionUpsert, t1)
	otherSlice.Region = "us-west-2"

	// Even when trigger 0 would otherwise fail safe (missing ResourceID), mixed keys MUST error.
	missingID := awsDeltaTrigger("evt-1", "", DeltaActionUpsert, t1)
	if _, err := CoalesceResourceDeltas([]Trigger{missingID, otherSlice}); err == nil || !strings.Contains(err.Error(), "mixed freshness keys") {
		t.Fatalf("CoalesceResourceDeltas(mixed keys) error = %v, want mixed freshness keys error", err)
	}

	invalid := awsDeltaTrigger("evt-bad", "fn-1", DeltaAction("bogus"), t1)
	if _, err := CoalesceResourceDeltas([]Trigger{invalid}); err == nil {
		t.Fatal("CoalesceResourceDeltas(invalid trigger) error = nil, want validation error")
	}
}

func TestCoalesceResourceDeltasFailSafeConditionsClearHints(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		triggers []Trigger
	}{
		{
			name: "missing resource id",
			triggers: []Trigger{
				awsDeltaTrigger("evt-1", "fn-1", DeltaActionUpsert, t1),
				awsDeltaTrigger("evt-2", "", DeltaActionUpsert, t1.Add(time.Second)),
			},
		},
		{
			name: "unknown delta action",
			triggers: []Trigger{
				awsDeltaTrigger("evt-1", "fn-1", DeltaActionUpsert, t1),
				awsDeltaTrigger("evt-2", "fn-2", DeltaActionUnknown, t1.Add(time.Second)),
			},
		},
		{
			name: "empty delta action",
			triggers: []Trigger{
				awsDeltaTrigger("evt-1", "fn-1", "", t1),
			},
		},
		{
			name: "conflicting actions at identical timestamp",
			triggers: []Trigger{
				awsDeltaTrigger("evt-1", "fn-1", DeltaActionUpsert, t1),
				awsDeltaTrigger("evt-2", "fn-1", DeltaActionDelete, t1),
			},
		},
		{
			name: "conflicting actions at identical timestamp even with later event",
			triggers: []Trigger{
				awsDeltaTrigger("evt-3", "fn-1", DeltaActionUpsert, t1.Add(time.Minute)),
				awsDeltaTrigger("evt-1", "fn-1", DeltaActionUpsert, t1),
				awsDeltaTrigger("evt-2", "fn-1", DeltaActionDelete, t1),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			batch, err := CoalesceResourceDeltas(tt.triggers)
			if err != nil {
				t.Fatalf("CoalesceResourceDeltas() error = %v, want nil", err)
			}
			if !batch.RequiresFullSliceScan {
				t.Fatal("RequiresFullSliceScan = false, want true")
			}
			if batch.Mode != ReconciliationModeFullBackstop {
				t.Fatalf("Mode = %q, want %q", batch.Mode, ReconciliationModeFullBackstop)
			}
			if batch.Hints != nil {
				t.Fatalf("Hints = %+v, want nil on full slice scan fallback", batch.Hints)
			}
			if batch.FullScanReason == "" {
				t.Fatal("FullScanReason is empty, want non-empty reason")
			}
		})
	}
}

func TestCoalesceResourceDeltasCapBoundary(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)

	exact := make([]Trigger, 0, MaxCoalescedResourceDeltas)
	for i := range MaxCoalescedResourceDeltas {
		exact = append(exact, awsDeltaTrigger(fmt.Sprintf("evt-%d", i), fmt.Sprintf("fn-%03d", i), DeltaActionUpsert, t1))
	}
	batch, err := CoalesceResourceDeltas(exact)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas(64) error = %v, want nil", err)
	}
	if batch.RequiresFullSliceScan {
		t.Fatalf("RequiresFullSliceScan at exact cap = true (reason=%q), want false", batch.FullScanReason)
	}
	if len(batch.Hints) != MaxCoalescedResourceDeltas {
		t.Fatalf("len(Hints) = %d, want %d", len(batch.Hints), MaxCoalescedResourceDeltas)
	}

	// Duplicate updates to an existing resource keep distinct count at 64.
	withDup := append(append([]Trigger(nil), exact...), awsDeltaTrigger("evt-dup", "fn-000", DeltaActionDelete, t1.Add(time.Second)))
	dupBatch, err := CoalesceResourceDeltas(withDup)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas(64 distinct + dup) error = %v, want nil", err)
	}
	if dupBatch.RequiresFullSliceScan || len(dupBatch.Hints) != MaxCoalescedResourceDeltas {
		t.Fatalf("dupBatch = {RequiresFullSliceScan:%v, len(Hints):%d}, want false and %d", dupBatch.RequiresFullSliceScan, len(dupBatch.Hints), MaxCoalescedResourceDeltas)
	}

	// 65 distinct resources MUST fail safe to full slice scan with Hints == nil.
	overflow := append(append([]Trigger(nil), exact...), awsDeltaTrigger("evt-overflow", "fn-overflow", DeltaActionUpsert, t1))
	overflowBatch, err := CoalesceResourceDeltas(overflow)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas(65) error = %v, want nil", err)
	}
	if !overflowBatch.RequiresFullSliceScan {
		t.Fatal("RequiresFullSliceScan on 65 distinct resources = false, want true")
	}
	if overflowBatch.Mode != ReconciliationModeFullBackstop {
		t.Fatalf("Mode = %q, want %q", overflowBatch.Mode, ReconciliationModeFullBackstop)
	}
	if overflowBatch.Hints != nil {
		t.Fatalf("Hints on overflow = %d items, want nil", len(overflowBatch.Hints))
	}
}
