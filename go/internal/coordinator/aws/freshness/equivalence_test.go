// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"reflect"
	"testing"
	"time"

	factsencode "github.com/eshu-hq/eshu/go/internal/facts/encode"
)

var (
	_ = CoalesceResourceDeltas
	_ = NormalizeEventBridge
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ResourceDeltaHint", want: reflect.TypeOf((*ResourceDeltaHint)(nil)).Elem()},
		{name: "ResourceDeltaBatch", want: reflect.TypeOf((*ResourceDeltaBatch)(nil)).Elem()},
		{name: "EventKind", want: reflect.TypeOf((*EventKind)(nil)).Elem()},
		{name: "TriggerStatus", want: reflect.TypeOf((*TriggerStatus)(nil)).Elem()},
		{name: "DeltaAction", want: reflect.TypeOf((*DeltaAction)(nil)).Elem()},
		{name: "ReconciliationMode", want: reflect.TypeOf((*ReconciliationMode)(nil)).Elem()},
		{name: "Trigger", want: reflect.TypeOf((*Trigger)(nil)).Elem()},
		{name: "StoredTrigger", want: reflect.TypeOf((*StoredTrigger)(nil)).Elem()},
		{name: "Target", want: reflect.TypeOf((*Target)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		MaxCoalescedResourceDeltas,
		GlobalRegion,
		EventKindConfigChange,
		EventKindCloudTrailAPI,
		TriggerStatusQueued,
		TriggerStatusClaimed,
		TriggerStatusHandedOff,
		TriggerStatusFailed,
		MaxResourceARNBytes,
		MaxChangeMarkerBytes,
		DeltaActionUpsert,
		DeltaActionDelete,
		DeltaActionUnknown,
		ReconciliationModeResourceDelta,
		ReconciliationModeFullBackstop,
		SupportedServiceKinds,
		SupportsServiceKind,
		IsGlobalServiceKind,
		NewStoredTrigger,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestStoredTriggerIDMatchesFactsStableID(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	samples := []Trigger{
		{
			EventID:      "evt-regional",
			Kind:         EventKindConfigChange,
			AccountID:    "123456789012",
			Region:       "us-east-1",
			ServiceKind:  "lambda",
			ResourceType: "AWS::Lambda::Function",
			ResourceID:   "fn-1",
			ObservedAt:   observedAt,
		},
		{
			EventID:      "evt-global",
			Kind:         EventKindCloudTrailAPI,
			AccountID:    "210987654321",
			Region:       GlobalRegion,
			ServiceKind:  "iam",
			ResourceType: "AWS::IAM::Role",
			ResourceID:   "role-1",
			ObservedAt:   observedAt,
		},
	}
	for _, sample := range samples {
		stored, err := NewStoredTrigger(sample, observedAt)
		if err != nil {
			t.Fatalf("NewStoredTrigger(%q) error = %v, want nil", sample.EventID, err)
		}
		want := factsencode.StableID("AWSFreshnessTrigger", map[string]any{"freshness_key": stored.FreshnessKey})
		if stored.TriggerID != want {
			t.Errorf("TriggerID(%q) = %q, want facts/encode.StableID %q", sample.EventID, stored.TriggerID, want)
		}
	}
}
