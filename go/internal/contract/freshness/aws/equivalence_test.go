// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package aws

import (
	"reflect"
	"testing"
	"time"
)

var (
	_ = SupportedServiceKinds
	_ = SupportsServiceKind
	_ = IsGlobalServiceKind
	_ = NewStoredTrigger
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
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
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestTargetFreshnessKeyAndServiceKinds(t *testing.T) {
	target := Target{AccountID: "123", Region: "us-east-1", ServiceKind: "ec2"}
	if got := target.FreshnessKey(); got != "123:us-east-1:ec2" {
		t.Fatalf("FreshnessKey = %q, want 123:us-east-1:ec2", got)
	}
	if got := target.ScopeID(); got != "aws:123:us-east-1:ec2" {
		t.Fatalf("ScopeID = %q, want aws:123:us-east-1:ec2", got)
	}
	kinds := SupportedServiceKinds()
	if len(kinds) == 0 {
		t.Fatal("SupportedServiceKinds must not be empty")
	}
	for i := 1; i < len(kinds); i++ {
		if kinds[i-1] > kinds[i] {
			t.Fatalf("SupportedServiceKinds not sorted at %d: %q > %q", i, kinds[i-1], kinds[i])
		}
	}
	if !SupportsServiceKind(kinds[0]) {
		t.Fatalf("SupportsServiceKind(%q) = false for a listed kind", kinds[0])
	}
	if SupportsServiceKind("__no_such_kind__") {
		t.Fatal("unknown service kind must not be supported")
	}
	if _, err := NewStoredTrigger(Trigger{}, time.Time{}); err == nil {
		t.Fatal("NewStoredTrigger with zero received_at must fail")
	}
}
