// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/runtime/freshness/gcp"
)

func gcpDeltaTrigger(id string, assetName string, action DeltaAction, observedAt time.Time) Trigger {
	return Trigger{
		EventID:         id,
		Kind:            EventKindAssetChange,
		ParentScopeKind: gcp.ParentScopeProject,
		ParentScopeID:   "123456789012",
		AssetType:       "compute.googleapis.com/Instance",
		Location:        "us-central1-a",
		ObservedAt:      observedAt,
		AssetName:       assetName,
		DeltaAction:     action,
		ChangeMarker:    "marker-" + id,
	}
}

func TestCoalesceResourceDeltasDedupesAndPicksNewestObservedAt(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Second)
	t3 := t2.Add(30 * time.Second)

	assetA := "//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-a"
	assetB := "//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-b"

	triggers := []Trigger{
		gcpDeltaTrigger("evt-1", assetB, DeltaActionUpsert, t1),
		gcpDeltaTrigger("evt-2", assetA, DeltaActionUpsert, t2),
		gcpDeltaTrigger("evt-3", assetB, DeltaActionDelete, t3),
		// Out-of-order older event for assetA must not overwrite t2.
		gcpDeltaTrigger("evt-4", assetA, DeltaActionDelete, t1),
		// Idempotent duplicate at identical timestamp and same action is allowed.
		gcpDeltaTrigger("evt-5", assetA, DeltaActionUpsert, t2),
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
	if batch.FreshnessKey != "project:123456789012:compute.googleapis.com/Instance:us-central1-a" {
		t.Fatalf("FreshnessKey = %q, unexpected value", batch.FreshnessKey)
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
	if batch.Hints[0].AssetName != assetA || batch.Hints[0].Action != DeltaActionUpsert || !batch.Hints[0].ObservedAt.Equal(t2) {
		t.Fatalf("Hints[0] = %+v, want %s upsert at %s", batch.Hints[0], assetA, t2)
	}
	if batch.Hints[1].AssetName != assetB || batch.Hints[1].Action != DeltaActionDelete || !batch.Hints[1].ObservedAt.Equal(t3) {
		t.Fatalf("Hints[1] = %+v, want %s delete at %s", batch.Hints[1], assetB, t3)
	}
}

func TestCoalesceResourceDeltasRejectsEmptyInvalidAndMixedFreshnessKeys(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

	if _, err := CoalesceResourceDeltas(nil); err == nil {
		t.Fatal("CoalesceResourceDeltas(nil) error = nil, want error")
	}

	otherSlice := gcpDeltaTrigger("evt-2", "//compute.googleapis.com/projects/123456789012/zones/us-east1-b/instances/vm-2", DeltaActionUpsert, t1)
	otherSlice.Location = "us-east1-b"

	missingName := gcpDeltaTrigger("evt-1", "", DeltaActionUpsert, t1)
	if _, err := CoalesceResourceDeltas([]Trigger{missingName, otherSlice}); err == nil || !strings.Contains(err.Error(), "mixed freshness keys") {
		t.Fatalf("CoalesceResourceDeltas(mixed keys) error = %v, want mixed freshness keys error", err)
	}

	invalid := gcpDeltaTrigger("evt-bad", "//compute.googleapis.com/projects/1/zones/z/instances/vm", DeltaAction("bogus"), t1)
	if _, err := CoalesceResourceDeltas([]Trigger{invalid}); err == nil {
		t.Fatal("CoalesceResourceDeltas(invalid trigger) error = nil, want validation error")
	}
}

func TestCoalesceResourceDeltasFailSafeConditionsClearHints(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	asset1 := "//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-1"
	asset2 := "//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-2"

	tests := []struct {
		name     string
		triggers []Trigger
	}{
		{
			name: "missing asset name",
			triggers: []Trigger{
				gcpDeltaTrigger("evt-1", asset1, DeltaActionUpsert, t1),
				gcpDeltaTrigger("evt-2", "", DeltaActionUpsert, t1.Add(time.Second)),
			},
		},
		{
			name: "unknown delta action",
			triggers: []Trigger{
				gcpDeltaTrigger("evt-1", asset1, DeltaActionUpsert, t1),
				gcpDeltaTrigger("evt-2", asset2, DeltaActionUnknown, t1.Add(time.Second)),
			},
		},
		{
			name: "empty delta action",
			triggers: []Trigger{
				gcpDeltaTrigger("evt-1", asset1, "", t1),
			},
		},
		{
			name: "conflicting actions at identical timestamp",
			triggers: []Trigger{
				gcpDeltaTrigger("evt-1", asset1, DeltaActionUpsert, t1),
				gcpDeltaTrigger("evt-2", asset1, DeltaActionDelete, t1),
			},
		},
		{
			name: "conflicting actions at identical timestamp even with later event",
			triggers: []Trigger{
				gcpDeltaTrigger("evt-3", asset1, DeltaActionUpsert, t1.Add(time.Minute)),
				gcpDeltaTrigger("evt-1", asset1, DeltaActionUpsert, t1),
				gcpDeltaTrigger("evt-2", asset1, DeltaActionDelete, t1),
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

	t1 := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

	exact := make([]Trigger, 0, MaxCoalescedResourceDeltas)
	for i := range MaxCoalescedResourceDeltas {
		name := fmt.Sprintf("//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-%03d", i)
		exact = append(exact, gcpDeltaTrigger(fmt.Sprintf("evt-%d", i), name, DeltaActionUpsert, t1))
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

	// Duplicate updates to an existing asset keep distinct count at 64.
	withDup := append(append([]Trigger(nil), exact...), gcpDeltaTrigger("evt-dup", exact[0].AssetName, DeltaActionDelete, t1.Add(time.Second)))
	dupBatch, err := CoalesceResourceDeltas(withDup)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas(64 distinct + dup) error = %v, want nil", err)
	}
	if dupBatch.RequiresFullSliceScan || len(dupBatch.Hints) != MaxCoalescedResourceDeltas {
		t.Fatalf("dupBatch = {RequiresFullSliceScan:%v, len(Hints):%d}, want false and %d", dupBatch.RequiresFullSliceScan, len(dupBatch.Hints), MaxCoalescedResourceDeltas)
	}

	// 65 distinct assets MUST fail safe to full slice scan with Hints == nil.
	overflow := append(append([]Trigger(nil), exact...), gcpDeltaTrigger("evt-overflow", "//compute.googleapis.com/projects/123456789012/zones/us-central1-a/instances/vm-overflow", DeltaActionUpsert, t1))
	overflowBatch, err := CoalesceResourceDeltas(overflow)
	if err != nil {
		t.Fatalf("CoalesceResourceDeltas(65) error = %v, want nil", err)
	}
	if !overflowBatch.RequiresFullSliceScan {
		t.Fatal("RequiresFullSliceScan on 65 distinct assets = false, want true")
	}
	if overflowBatch.Mode != ReconciliationModeFullBackstop {
		t.Fatalf("Mode = %q, want %q", overflowBatch.Mode, ReconciliationModeFullBackstop)
	}
	if overflowBatch.Hints != nil {
		t.Fatalf("Hints on overflow = %d items, want nil", len(overflowBatch.Hints))
	}
}
