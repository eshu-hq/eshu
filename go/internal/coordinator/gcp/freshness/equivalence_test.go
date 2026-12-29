// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"reflect"
	"testing"
)

var (
	_ = CoalesceResourceDeltas
	_ = NormalizePubSubPush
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
		EventKindAssetChange,
		EventKindAssetDeleted,
		TriggerStatusQueued,
		TriggerStatusClaimed,
		TriggerStatusHandedOff,
		TriggerStatusFailed,
		MaxAssetNameBytes,
		MaxChangeMarkerBytes,
		DeltaActionUpsert,
		DeltaActionDelete,
		DeltaActionUnknown,
		ReconciliationModeResourceDelta,
		ReconciliationModeFullBackstop,
		ErrWelcomeMessage,
		NewStoredTrigger,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
